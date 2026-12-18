package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/auzzybuilds/flagforge/internal/auth"
	"github.com/auzzybuilds/flagforge/internal/eval"
	"github.com/auzzybuilds/flagforge/internal/store"
)

// --- auth handlers ---

func (s *Server) handleAuthState(w http.ResponseWriter, r *http.Request) {
	resp := map[string]any{"setupRequired": s.st.UserCount() == 0, "authenticated": false}
	if u, ok := s.currentUser(r); ok {
		resp["authenticated"] = true
		resp["user"] = u.Public()
	}
	writeJSON(w, http.StatusOK, resp)
}

type setupRequest struct {
	Email    string `json:"email"`
	Name     string `json:"name"`
	Password string `json:"password"`
}

func (s *Server) startSession(w http.ResponseWriter, user store.User) error {
	token, err := auth.RandomToken(32)
	if err != nil {
		return err
	}
	expires := s.now().UTC().Add(s.cfg.SessionTTL)
	if err := s.st.CreateSession(auth.HashToken(token), user.ID, expires); err != nil {
		return err
	}
	s.setSessionCookie(w, token, expires)
	return nil
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	if s.st.UserCount() > 0 {
		writeError(w, http.StatusConflict, "setup_complete", "An admin account already exists.")
		return
	}
	var req setupRequest
	if !s.decodeOrFail(w, r, &req) {
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	user, err := s.st.BootstrapAdmin(req.Email, req.Name, hash)
	if err != nil {
		s.mapStoreError(w, err, "user")
		return
	}
	if err := s.startSession(w, user); err != nil {
		writeError(w, http.StatusInternalServerError, "session_error", "Could not create a session.")
		return
	}
	s.audit(user.Email, "system.setup", user.ID, "created the first admin account")
	s.publish("user.created", user.ID, user.Email)
	writeJSON(w, http.StatusCreated, user.Public())
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if !s.limiter.Allow(ip) {
		secs := int(math.Ceil(s.limiter.RetryAfter(ip).Seconds()))
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeError(w, http.StatusTooManyRequests, "rate_limited", "Too many sign-in attempts. Try again shortly.")
		return
	}
	var req loginRequest
	if !s.decodeOrFail(w, r, &req) {
		return
	}
	user, ok := s.st.UserByEmail(req.Email)
	if !ok {
		auth.DummyVerify(req.Password)
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "Email or password is incorrect.")
		return
	}
	if !auth.VerifyPassword(req.Password, user.PasswordHash) {
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "Email or password is incorrect.")
		return
	}
	if err := s.startSession(w, user); err != nil {
		writeError(w, http.StatusInternalServerError, "session_error", "Could not create a session.")
		return
	}
	s.audit(user.Email, "auth.login", user.ID, "signed in")
	writeJSON(w, http.StatusOK, user.Public())
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	_, hasCookie := s.currentUser(r)
	if hasCookie && !sameOrigin(r) {
		writeError(w, http.StatusForbidden, "bad_origin", "Cross-origin request rejected.")
		return
	}
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		_ = s.st.DeleteSession(hashToken(c.Value))
	}
	s.clearSessionCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, userFrom(r).Public())
}

// --- flag handlers ---

type flagRequest struct {
	Key            string   `json:"key"`
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Enabled        bool     `json:"enabled"`
	RolloutPercent int      `json:"rolloutPercent"`
	Allow          []string `json:"allow"`
	Deny           []string `json:"deny"`
}

func (s *Server) handleListFlags(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"flags": s.st.ListFlags()})
}

func (s *Server) handleGetFlag(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	f, ok := s.st.GetFlag(key)
	if !ok {
		writeError(w, http.StatusNotFound, "flag_not_found", "Flag not found.")
		return
	}
	writeJSON(w, http.StatusOK, f)
}

func (s *Server) handleCreateFlag(w http.ResponseWriter, r *http.Request) {
	var req flagRequest
	if !s.decodeOrFail(w, r, &req) {
		return
	}
	actor := userFrom(r).Email
	f, err := s.st.CreateFlag(store.FlagInput{
		Key: req.Key, Name: req.Name, Description: req.Description,
		Enabled: req.Enabled, RolloutPercent: req.RolloutPercent,
		Allow: req.Allow, Deny: req.Deny,
	}, actor)
	if err != nil {
		s.mapStoreError(w, err, "flag")
		return
	}
	s.audit(actor, "flag.created", f.Key, fmt.Sprintf("enabled=%t rollout=%d%%", f.Enabled, f.RolloutPercent))
	s.publish("flag.created", f.Key, actor)
	writeJSON(w, http.StatusCreated, f)
}

type flagPatchRequest struct {
	Name           *string   `json:"name"`
	Description    *string   `json:"description"`
	Enabled        *bool     `json:"enabled"`
	RolloutPercent *int      `json:"rolloutPercent"`
	Allow          *[]string `json:"allow"`
	Deny           *[]string `json:"deny"`
}

func (s *Server) handleUpdateFlag(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	var req flagPatchRequest
	if !s.decodeOrFail(w, r, &req) {
		return
	}
	patch := store.FlagPatch{
		Name: req.Name, Description: req.Description, Enabled: req.Enabled,
		RolloutPercent: req.RolloutPercent, Allow: req.Allow, Deny: req.Deny,
	}
	changed := make([]string, 0, 6)
	if req.Name != nil {
		changed = append(changed, "name")
	}
	if req.Description != nil {
		changed = append(changed, "description")
	}
	if req.Enabled != nil {
		changed = append(changed, "enabled")
	}
	if req.RolloutPercent != nil {
		changed = append(changed, "rolloutPercent")
	}
	if req.Allow != nil {
		changed = append(changed, "allow")
	}
	if req.Deny != nil {
		changed = append(changed, "deny")
	}
	sort.Strings(changed)
	actor := userFrom(r).Email
	f, err := s.st.UpdateFlag(key, patch, actor)
	if err != nil {
		s.mapStoreError(w, err, "flag")
		return
	}
	details := "updated " + strings.Join(changed, ", ")
	if len(changed) == 0 {
		details = "no field changes"
	}
	s.audit(actor, "flag.updated", f.Key, details)
	s.publish("flag.updated", f.Key, actor)
	writeJSON(w, http.StatusOK, f)
}

func (s *Server) handleDeleteFlag(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	actor := userFrom(r).Email
	if err := s.st.DeleteFlag(key); err != nil {
		s.mapStoreError(w, err, "flag")
		return
	}
	s.audit(actor, "flag.deleted", key, "deleted flag")
	s.publish("flag.deleted", key, actor)
	w.WriteHeader(http.StatusNoContent)
}

// --- user handlers ---

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"users": s.st.ListUsers()})
}

type createUserRequest struct {
	Email    string     `json:"email"`
	Name     string     `json:"name"`
	Password string     `json:"password"`
	Role     store.Role `json:"role"`
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var req createUserRequest
	if !s.decodeOrFail(w, r, &req) {
		return
	}
	if !store.ValidRole(req.Role) {
		writeError(w, http.StatusBadRequest, "validation_error", "role must be admin, editor or viewer.")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	u, err := s.st.CreateUser(req.Email, req.Name, req.Role, hash)
	if err != nil {
		s.mapStoreError(w, err, "user")
		return
	}
	actor := userFrom(r).Email
	s.audit(actor, "user.created", u.ID, fmt.Sprintf("created %s with role %s", u.Email, u.Role))
	s.publish("user.created", u.ID, actor)
	writeJSON(w, http.StatusCreated, u.Public())
}

type updateUserRequest struct {
	Role *store.Role `json:"role"`
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req updateUserRequest
	if !s.decodeOrFail(w, r, &req) {
		return
	}
	if req.Role == nil {
		writeError(w, http.StatusBadRequest, "validation_error", "role is required.")
		return
	}
	before, ok := s.st.UserByID(id)
	if !ok {
		writeError(w, http.StatusNotFound, "user_not_found", "User not found.")
		return
	}
	u, err := s.st.UpdateUserRole(id, *req.Role)
	if err != nil {
		s.mapStoreError(w, err, "user")
		return
	}
	actor := userFrom(r).Email
	s.audit(actor, "user.updated", u.ID, fmt.Sprintf("role %s -> %s for %s", before.Role, u.Role, u.Email))
	s.publish("user.updated", u.ID, actor)
	writeJSON(w, http.StatusOK, u.Public())
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if userFrom(r).ID == id {
		writeError(w, http.StatusConflict, "self_delete", "You cannot delete your own account.")
		return
	}
	target, ok := s.st.UserByID(id)
	if !ok {
		writeError(w, http.StatusNotFound, "user_not_found", "User not found.")
		return
	}
	if err := s.st.DeleteUser(id); err != nil {
		s.mapStoreError(w, err, "user")
		return
	}
	actor := userFrom(r).Email
	s.audit(actor, "user.deleted", id, "deleted "+target.Email)
	s.publish("user.deleted", id, actor)
	w.WriteHeader(http.StatusNoContent)
}

// --- API key handlers ---

func (s *Server) handleListKeys(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"keys": s.st.ListAPIKeys()})
}

type createKeyRequest struct {
	Name string `json:"name"`
}

func (s *Server) handleCreateKey(w http.ResponseWriter, r *http.Request) {
	var req createKeyRequest
	if !s.decodeOrFail(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "validation_error", "name is required.")
		return
	}
	plaintext, hash, prefix, err := auth.NewAPIKey()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "key_generation_failed", "Could not generate an API key.")
		return
	}
	key, err := s.st.CreateAPIKey(req.Name, prefix, hash)
	if err != nil {
		s.mapStoreError(w, err, "key")
		return
	}
	actor := userFrom(r).Email
	s.audit(actor, "key.created", key.ID, fmt.Sprintf("created SDK key %q (%s...)", key.Name, key.Prefix))
	s.publish("key.created", key.ID, actor)
	writeJSON(w, http.StatusCreated, map[string]any{"key": plaintext, "apiKey": key.Public()})
}

func (s *Server) handleDeleteKey(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.st.DeleteAPIKey(id); err != nil {
		s.mapStoreError(w, err, "key")
		return
	}
	actor := userFrom(r).Email
	s.audit(actor, "key.deleted", id, "revoked SDK key")
	s.publish("key.deleted", id, actor)
	w.WriteHeader(http.StatusNoContent)
}

// --- audit ---

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "validation_error", "limit must be a positive integer.")
			return
		}
		limit = n
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": s.st.ListAudit(limit)})
}

// --- evaluate ---

type evaluateRequest struct {
	FlagKey string `json:"flagKey"`
	UserKey string `json:"userKey"`
}

func apiKeyFromRequest(r *http.Request) string {
	if k := strings.TrimSpace(r.Header.Get("X-API-Key")); k != "" {
		return k
	}
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authz) > 7 && strings.EqualFold(authz[:7], "Bearer ") {
		return strings.TrimSpace(authz[7:])
	}
	return ""
}

func (s *Server) handleEvaluate(w http.ResponseWriter, r *http.Request) {
	plain := apiKeyFromRequest(r)
	if plain == "" {
		writeError(w, http.StatusUnauthorized, "api_key_required", "Provide an SDK key with Authorization: Bearer or X-API-Key.")
		return
	}
	if _, ok := s.st.APIKeyByHash(auth.HashToken(plain)); !ok {
		writeError(w, http.StatusUnauthorized, "invalid_api_key", "The SDK key is not valid.")
		return
	}
	var req evaluateRequest
	if !s.decodeOrFail(w, r, &req) {
		return
	}
	req.FlagKey = strings.TrimSpace(req.FlagKey)
	req.UserKey = strings.TrimSpace(req.UserKey)
	if req.FlagKey == "" || req.UserKey == "" {
		writeError(w, http.StatusBadRequest, "validation_error", "flagKey and userKey are required.")
		return
	}
	if len(req.FlagKey) > 128 || len(req.UserKey) > 256 {
		writeError(w, http.StatusBadRequest, "validation_error", "flagKey or userKey is too long.")
		return
	}
	var res eval.Result
	if f, ok := s.st.GetFlag(req.FlagKey); ok {
		res = eval.Evaluate(&f, req.UserKey)
	} else {
		res = eval.Result{FlagKey: req.FlagKey, UserKey: req.UserKey, Enabled: false, Reason: eval.ReasonNotFound}
	}
	s.metrics.incEval(res.Enabled)
	writeJSON(w, http.StatusOK, res)
}

// --- SSE ---

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming_unsupported", "Streaming is not supported.")
		return
	}
	ch, cancel, ok := s.broker.Subscribe()
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "too_many_subscribers", "Too many live connections.")
		return
	}
	defer cancel()
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-ch:
			raw, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", raw); err != nil {
				return
			}
			flusher.Flush()
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// --- shared helpers ---

func (s *Server) audit(actor, action, target, details string) {
	if _, err := s.st.AddAudit(actor, action, target, details); err != nil {
		s.logLine(map[string]any{
			"time":  s.now().UTC().Format(time.RFC3339Nano),
			"level": "error",
			"msg":   "audit write failed",
			"error": err.Error(),
		})
	}
}

func (s *Server) mapStoreError(w http.ResponseWriter, err error, kind string) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, kind+"_not_found", capitalize(kind)+" not found.")
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, kind+"_"+conflictReason(err), err.Error())
	case errors.Is(err, store.ErrValidation):
		writeError(w, http.StatusBadRequest, "validation_error", err.Error())
	case errors.Is(err, store.ErrLastAdmin):
		writeError(w, http.StatusConflict, "last_admin", "At least one admin account must remain.")
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not save the change.")
	}
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func conflictReason(err error) string {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "email"):
		return "email_exists"
	case strings.Contains(msg, "key") && strings.Contains(msg, "flag"):
		return "key_exists"
	case strings.Contains(msg, "setup"):
		return "setup_complete"
	default:
		return "exists"
	}
}
