// Package server exposes the FlagForge HTTP API, SSE stream, metrics and the
// embedded dashboard.
package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/verkstaddev/flagforge/internal/auth"
	"github.com/verkstaddev/flagforge/internal/store"
	"github.com/verkstaddev/flagforge/web"
)

const (
	sessionCookieName = "ff_session"
	maxBodyBytes      = 1 << 20
)

// Config configures a Server.
type Config struct {
	Addr          string
	DataPath      string
	SecureCookies bool
	SessionTTL    time.Duration
	LogWriter     io.Writer
	Now           func() time.Time
}

// Server is the FlagForge HTTP service.
type Server struct {
	cfg     Config
	st      *store.Store
	mux     *http.ServeMux
	metrics *Metrics
	broker  *Broker
	limiter *RateLimiter
	logMu   sync.Mutex
	now     func() time.Time
	handler http.Handler
}

// New builds a Server. If st is nil a fresh in-memory store is created.
func New(st *store.Store, cfg Config) *Server {
	if st == nil {
		st, _ = store.Open("")
	}
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = 12 * time.Hour
	}
	if cfg.LogWriter == nil {
		cfg.LogWriter = os.Stdout
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	s := &Server{
		cfg:     cfg,
		st:      st,
		mux:     http.NewServeMux(),
		metrics: newMetrics(),
		broker:  newBroker(),
		limiter: newRateLimiter(10, time.Minute, now),
		now:     now,
	}
	s.routes()
	s.handler = s.recoverer(s.securityHeaders(s.logging(s.mux)))
	return s
}

// Handler returns the fully wrapped HTTP handler.
func (s *Server) Handler() http.Handler { return s.handler }

// Store returns the backing store.
func (s *Server) Store() *store.Store { return s.st }

func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("GET /readyz", s.handleReady)
	s.mux.HandleFunc("GET /metrics", s.handleMetrics)

	s.mux.HandleFunc("GET /api/auth/state", s.handleAuthState)
	s.mux.HandleFunc("POST /api/setup", s.handleSetup)
	s.mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	s.mux.HandleFunc("GET /api/auth/me", s.requireRole(store.RoleViewer, s.handleMe))

	s.mux.HandleFunc("GET /api/flags", s.requireRole(store.RoleViewer, s.handleListFlags))
	s.mux.HandleFunc("POST /api/flags", s.requireRole(store.RoleEditor, s.handleCreateFlag))
	s.mux.HandleFunc("GET /api/flags/{key}", s.requireRole(store.RoleViewer, s.handleGetFlag))
	s.mux.HandleFunc("PUT /api/flags/{key}", s.requireRole(store.RoleEditor, s.handleUpdateFlag))
	s.mux.HandleFunc("DELETE /api/flags/{key}", s.requireRole(store.RoleEditor, s.handleDeleteFlag))

	s.mux.HandleFunc("GET /api/users", s.requireRole(store.RoleAdmin, s.handleListUsers))
	s.mux.HandleFunc("POST /api/users", s.requireRole(store.RoleAdmin, s.handleCreateUser))
	s.mux.HandleFunc("PATCH /api/users/{id}", s.requireRole(store.RoleAdmin, s.handleUpdateUser))
	s.mux.HandleFunc("DELETE /api/users/{id}", s.requireRole(store.RoleAdmin, s.handleDeleteUser))

	s.mux.HandleFunc("GET /api/keys", s.requireRole(store.RoleAdmin, s.handleListKeys))
	s.mux.HandleFunc("POST /api/keys", s.requireRole(store.RoleAdmin, s.handleCreateKey))
	s.mux.HandleFunc("DELETE /api/keys/{id}", s.requireRole(store.RoleAdmin, s.handleDeleteKey))

	s.mux.HandleFunc("GET /api/audit", s.requireRole(store.RoleViewer, s.handleAudit))
	s.mux.HandleFunc("POST /api/evaluate", s.handleEvaluate)
	s.mux.HandleFunc("GET /api/events", s.requireRole(store.RoleViewer, s.handleEvents))

	s.mux.HandleFunc("GET /", s.handleStatic)
}

// --- middleware ---

type statusRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (r *statusRecorder) WriteHeader(status int) {
	if !r.wrote {
		r.status = status
		r.wrote = true
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if !r.wrote {
		r.status = http.StatusOK
		r.wrote = true
	}
	return r.ResponseWriter.Write(b)
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func newRequestID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("req-%d", time.Now().UnixNano())
	}
	return "req-" + hex.EncodeToString(b[:])
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) logLine(fields map[string]any) {
	raw, err := json.Marshal(fields)
	if err != nil {
		raw = []byte(`{"level":"error","msg":"log marshal failed"}`)
	}
	s.logMu.Lock()
	_, _ = s.cfg.LogWriter.Write(append(raw, '\n'))
	s.logMu.Unlock()
}

func (s *Server) logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		reqID := newRequestID()
		w.Header().Set("X-Request-Id", reqID)
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		route := r.Pattern
		if route == "" {
			route = "unmatched"
		} else if i := strings.IndexByte(route, ' '); i > 0 {
			// ServeMux patterns include the method ("POST /api/flags"); keep
			// the route label stable and free of the method prefix.
			route = route[i+1:]
		}
		s.metrics.incHTTP(r.Method, route, rec.status)
		s.logLine(map[string]any{
			"time":        s.now().UTC().Format(time.RFC3339Nano),
			"level":       "info",
			"request_id":  reqID,
			"method":      r.Method,
			"path":        r.URL.Path,
			"route":       route,
			"status":      rec.status,
			"duration_ms": float64(time.Since(start).Microseconds()) / 1000.0,
			"remote":      clientIP(r),
		})
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.logLine(map[string]any{
					"time":  s.now().UTC().Format(time.RFC3339Nano),
					"level": "error",
					"msg":   "panic recovered",
					"error": fmt.Sprint(rec),
				})
				writeError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// --- auth helpers ---

type ctxKey int

const userKey ctxKey = iota

func roleLevel(r store.Role) int {
	switch r {
	case store.RoleAdmin:
		return 3
	case store.RoleEditor:
		return 2
	case store.RoleViewer:
		return 1
	default:
		return 0
	}
}

func hashToken(token string) string { return auth.HashToken(token) }

func (s *Server) currentUser(r *http.Request) (store.User, bool) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return store.User{}, false
	}
	return s.st.SessionUser(hashToken(c.Value))
}

func userFrom(r *http.Request) store.User {
	u, _ := r.Context().Value(userKey).(store.User)
	return u
}

func isUnsafeMethod(method string) bool {
	return method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions
}

// sameOrigin allows requests without an Origin header (curl, tests) and
// requires a present Origin to match the request host.
func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

func (s *Server) requireRole(min store.Role, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok := s.currentUser(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "Sign in is required.")
			return
		}
		if roleLevel(u.Role) < roleLevel(min) {
			writeError(w, http.StatusForbidden, "forbidden", "You do not have permission for this action.")
			return
		}
		if isUnsafeMethod(r.Method) && !sameOrigin(r) {
			writeError(w, http.StatusForbidden, "bad_origin", "Cross-origin request rejected.")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), userKey, u)))
	}
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cfg.SecureCookies,
		SameSite: http.SameSiteLaxMode,
		Expires:  expires,
		MaxAge:   int(time.Until(expires).Seconds()),
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cfg.SecureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
	})
}

// --- JSON helpers ---

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type errorBody struct {
	Error errorDetail `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorBody{Error: errorDetail{Code: code, Message: message}})
}

var (
	errBodyTooLarge = errors.New("request body is too large")
	errBadJSON      = errors.New("request body must be valid JSON")
)

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if ct := r.Header.Get("Content-Type"); ct != "" {
		mediaType, _, err := mime.ParseMediaType(ct)
		if err != nil || mediaType != "application/json" {
			return errors.New("unsupported content type")
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return errBodyTooLarge
		}
		return errBadJSON
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errBadJSON
	}
	return nil
}

func (s *Server) decodeOrFail(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := decodeJSON(w, r, dst); err != nil {
		switch {
		case errors.Is(err, errBodyTooLarge):
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "Request body must be 1 MB or smaller.")
		case strings.Contains(err.Error(), "unsupported content type"):
			writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Use Content-Type: application/json.")
		default:
			writeError(w, http.StatusBadRequest, "invalid_json", "Request body must be a single JSON object.")
		}
		return false
	}
	return true
}

// --- static files ---

var staticTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".svg":  "image/svg+xml",
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeError(w, http.StatusNotFound, "not_found", "Endpoint not found.")
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "index.html"
	}
	raw, err := fs.ReadFile(web.Files, name)
	if err != nil {
		// Single-page app fallback for client-side routes.
		raw, err = fs.ReadFile(web.Files, "index.html")
		if err != nil {
			writeError(w, http.StatusNotFound, "not_found", "Not found.")
			return
		}
		name = "index.html"
	}
	ext := strings.ToLower(name[strings.LastIndex(name, "."):])
	ct := staticTypes[ext]
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

// --- infra handlers ---

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, s.metrics.Render(s.st.FlagCount(), s.broker.Subscribers()))
}

func (s *Server) publish(evType, target, actor string) {
	s.broker.Publish(Event{Type: evType, At: s.now().UTC(), Target: target, Actor: actor})
}

func logFatal(err error) {
	log.SetFlags(0)
	log.SetPrefix("flagforge: ")
	log.Fatal(err)
}
