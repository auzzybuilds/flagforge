package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/verkstaddev/flagforge/internal/store"
)

const (
	adminEmail    = "admin@example.com"
	adminPassword = "correct-horse-battery"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type testEnv struct {
	t    *testing.T
	srv  *Server
	ts   *httptest.Server
	st   *store.Store
	logs *syncBuffer
	path string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	return newTestEnvAt(t, "")
}

func newTestEnvAt(t *testing.T, path string) *testEnv {
	t.Helper()
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	logs := &syncBuffer{}
	srv := New(st, Config{SessionTTL: time.Hour, LogWriter: logs})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return &testEnv{t: t, srv: srv, ts: ts, st: st, logs: logs, path: path}
}

func newClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, Timeout: 15 * time.Second}
}

func (e *testEnv) request(c *http.Client, method, path string, body any, headers map[string]string) (int, []byte, http.Header) {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		switch b := body.(type) {
		case string:
			rdr = strings.NewReader(b)
		case []byte:
			rdr = bytes.NewReader(b)
		default:
			raw, err := json.Marshal(b)
			if err != nil {
				e.t.Fatalf("marshal body: %v", err)
			}
			rdr = bytes.NewReader(raw)
		}
	}
	req, err := http.NewRequest(method, e.ts.URL+path, rdr)
	if err != nil {
		e.t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := c.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		e.t.Fatalf("read body: %v", err)
	}
	return res.StatusCode, raw, res.Header
}

func decodeMap(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode %q: %v", string(raw), err)
	}
	return m
}

func errorCode(t *testing.T, raw []byte) string {
	t.Helper()
	m := decodeMap(t, raw)
	errObj, _ := m["error"].(map[string]any)
	code, _ := errObj["code"].(string)
	return code
}

func (e *testEnv) setupAdmin(c *http.Client) map[string]any {
	e.t.Helper()
	code, raw, _ := e.request(c, "POST", "/api/setup", map[string]string{
		"email": adminEmail, "name": "Admin User", "password": adminPassword,
	}, nil)
	if code != http.StatusCreated {
		e.t.Fatalf("setup status = %d body=%s", code, raw)
	}
	return decodeMap(e.t, raw)
}

func (e *testEnv) login(c *http.Client, email, password string) {
	e.t.Helper()
	code, raw, _ := e.request(c, "POST", "/api/auth/login", map[string]string{"email": email, "password": password}, nil)
	if code != http.StatusOK {
		e.t.Fatalf("login %s status = %d body=%s", email, code, raw)
	}
}

func (e *testEnv) createFlag(c *http.Client, key string, extra map[string]any) map[string]any {
	e.t.Helper()
	body := map[string]any{"key": key, "name": "Flag " + key, "enabled": true, "rolloutPercent": 100}
	for k, v := range extra {
		body[k] = v
	}
	code, raw, _ := e.request(c, "POST", "/api/flags", body, nil)
	if code != http.StatusCreated {
		e.t.Fatalf("create flag %s status = %d body=%s", key, code, raw)
	}
	return decodeMap(e.t, raw)
}

func (e *testEnv) createKey(c *http.Client, name string) string {
	e.t.Helper()
	code, raw, _ := e.request(c, "POST", "/api/keys", map[string]string{"name": name}, nil)
	if code != http.StatusCreated {
		e.t.Fatalf("create key status = %d body=%s", code, raw)
	}
	m := decodeMap(e.t, raw)
	key, _ := m["key"].(string)
	if !strings.HasPrefix(key, "ff_") {
		e.t.Fatalf("key = %q", key)
	}
	return key
}

func TestSetupFlowAndAuthState(t *testing.T) {
	e := newTestEnv(t)
	c := newClient()

	code, raw, _ := e.request(c, "GET", "/api/auth/state", nil, nil)
	if code != 200 {
		t.Fatalf("state status = %d", code)
	}
	state := decodeMap(t, raw)
	if state["setupRequired"] != true || state["authenticated"] != false {
		t.Fatalf("unexpected initial state: %v", state)
	}

	code, raw, _ = e.request(c, "GET", "/api/auth/me", nil, nil)
	if code != 401 || errorCode(t, raw) != "unauthenticated" {
		t.Fatalf("me before setup = %d %s", code, raw)
	}

	// Invalid setup inputs.
	bad := []map[string]string{
		{"email": "nope", "name": "Admin", "password": adminPassword},
		{"email": adminEmail, "name": "  ", "password": adminPassword},
		{"email": adminEmail, "name": "Admin", "password": "short"},
	}
	for i, body := range bad {
		code, raw, _ = e.request(c, "POST", "/api/setup", body, nil)
		if code != 400 || errorCode(t, raw) != "validation_error" {
			t.Errorf("bad setup case %d: %d %s", i, code, raw)
		}
	}

	user := e.setupAdmin(c)
	if user["email"] != adminEmail || user["role"] != "admin" {
		t.Fatalf("unexpected admin: %v", user)
	}
	if _, leaked := user["passwordHash"]; leaked {
		t.Fatal("setup response leaked passwordHash")
	}

	code, raw, _ = e.request(c, "GET", "/api/auth/state", nil, nil)
	state = decodeMap(t, raw)
	if code != 200 || state["setupRequired"] != false || state["authenticated"] != true {
		t.Fatalf("unexpected authenticated state: %d %v", code, state)
	}

	code, raw, _ = e.request(newClient(), "POST", "/api/setup", map[string]string{
		"email": "second@example.com", "name": "Second", "password": adminPassword,
	}, nil)
	if code != 409 || errorCode(t, raw) != "setup_complete" {
		t.Fatalf("second setup = %d %s", code, raw)
	}
}

func TestLoginLogoutMe(t *testing.T) {
	e := newTestEnv(t)
	admin := newClient()
	e.setupAdmin(admin)

	c := newClient()
	code, raw, _ := e.request(c, "POST", "/api/auth/login", map[string]string{"email": adminEmail, "password": "wrong-password-1"}, nil)
	if code != 401 || errorCode(t, raw) != "invalid_credentials" {
		t.Fatalf("wrong password = %d %s", code, raw)
	}
	code, raw, _ = e.request(c, "POST", "/api/auth/login", map[string]string{"email": "nobody@example.com", "password": "whatever-123"}, nil)
	if code != 401 || errorCode(t, raw) != "invalid_credentials" {
		t.Fatalf("unknown email = %d %s", code, raw)
	}

	code, raw, hdr := e.request(c, "POST", "/api/auth/login", map[string]string{"email": "ADMIN@example.com", "password": adminPassword}, nil)
	if code != 200 {
		t.Fatalf("login = %d %s", code, raw)
	}
	cookies := (&http.Response{Header: hdr}).Cookies()
	var session *http.Cookie
	for _, ck := range cookies {
		if ck.Name == sessionCookieName {
			session = ck
		}
	}
	if session == nil {
		t.Fatal("login did not set a session cookie")
	}
	if !session.HttpOnly || session.SameSite != http.SameSiteLaxMode || session.Path != "/" {
		t.Fatalf("cookie flags wrong: %+v", session)
	}
	if session.Secure {
		t.Fatal("cookie should not be Secure when SecureCookies is false")
	}

	code, raw, _ = e.request(c, "GET", "/api/auth/me", nil, nil)
	if code != 200 {
		t.Fatalf("me = %d %s", code, raw)
	}
	me := decodeMap(t, raw)
	if me["email"] != adminEmail || me["role"] != "admin" {
		t.Fatalf("me = %v", me)
	}
	if _, leaked := me["passwordHash"]; leaked {
		t.Fatal("me leaked passwordHash")
	}

	// Cross-origin logout is rejected while the cookie is valid.
	code, raw, _ = e.request(c, "POST", "/api/auth/logout", nil, map[string]string{"Origin": "http://evil.example"})
	if code != 403 || errorCode(t, raw) != "bad_origin" {
		t.Fatalf("cross-origin logout = %d %s", code, raw)
	}
	code, _, _ = e.request(c, "POST", "/api/auth/logout", nil, nil)
	if code != 204 {
		t.Fatalf("logout = %d", code)
	}
	code, raw, _ = e.request(c, "GET", "/api/auth/me", nil, nil)
	if code != 401 || errorCode(t, raw) != "unauthenticated" {
		t.Fatalf("me after logout = %d %s", code, raw)
	}
}

func TestLoginRateLimit(t *testing.T) {
	e := newTestEnv(t)
	admin := newClient()
	e.setupAdmin(admin)

	c := newClient()
	var lastCode int
	var lastRaw []byte
	var lastHdr http.Header
	for i := 0; i < 11; i++ {
		lastCode, lastRaw, lastHdr = e.request(c, "POST", "/api/auth/login", map[string]string{"email": adminEmail, "password": "bad-password-123"}, nil)
	}
	if lastCode != 429 || errorCode(t, lastRaw) != "rate_limited" {
		t.Fatalf("11th attempt = %d %s", lastCode, lastRaw)
	}
	if lastHdr.Get("Retry-After") == "" {
		t.Fatal("429 response missing Retry-After")
	}
	// A fresh limiter allows requests again.
	e.srv.limiter.Reset()
	code, raw, _ := e.request(c, "POST", "/api/auth/login", map[string]string{"email": adminEmail, "password": adminPassword}, nil)
	if code != 200 {
		t.Fatalf("login after reset = %d %s", code, raw)
	}
}

func TestFlagCRUDAndValidation(t *testing.T) {
	e := newTestEnv(t)
	admin := newClient()
	e.setupAdmin(admin)

	badCases := []struct {
		body map[string]any
		code string
	}{
		{map[string]any{"key": "Bad-Key", "name": "x", "rolloutPercent": 10}, "validation_error"},
		{map[string]any{"key": "bad key", "name": "x"}, "validation_error"},
		{map[string]any{"key": "", "name": "x"}, "validation_error"},
		{map[string]any{"key": "valid", "name": "  "}, "validation_error"},
		{map[string]any{"key": "valid", "name": "Valid", "rolloutPercent": -1}, "validation_error"},
		{map[string]any{"key": "valid", "name": "Valid", "rolloutPercent": 101}, "validation_error"},
	}
	for i, tc := range badCases {
		code, raw, _ := e.request(admin, "POST", "/api/flags", tc.body, nil)
		if code != 400 || errorCode(t, raw) != tc.code {
			t.Errorf("bad case %d: %d %s", i, code, raw)
		}
	}

	flag := e.createFlag(admin, "checkout-redesign", map[string]any{
		"name": "Checkout redesign", "description": "New flow",
		"rolloutPercent": 25, "allow": []string{"alice", "alice"}, "deny": []string{"bot"},
	})
	if flag["version"] != float64(1) || flag["updatedBy"] != adminEmail {
		t.Fatalf("unexpected flag: %v", flag)
	}
	if allow, _ := flag["allow"].([]any); len(allow) != 1 || allow[0] != "alice" {
		t.Fatalf("allow not cleaned: %v", flag["allow"])
	}

	code, raw, _ := e.request(admin, "POST", "/api/flags", map[string]any{"key": "checkout-redesign", "name": "Dup"}, nil)
	if code != 409 || errorCode(t, raw) != "flag_key_exists" {
		t.Fatalf("duplicate flag = %d %s", code, raw)
	}

	code, raw, _ = e.request(admin, "GET", "/api/flags/checkout-redesign", nil, nil)
	if code != 200 || decodeMap(t, raw)["key"] != "checkout-redesign" {
		t.Fatalf("get flag = %d %s", code, raw)
	}

	code, raw, _ = e.request(admin, "PUT", "/api/flags/checkout-redesign", map[string]any{"enabled": false, "rolloutPercent": 80}, nil)
	if code != 200 {
		t.Fatalf("update flag = %d %s", code, raw)
	}
	updated := decodeMap(t, raw)
	if updated["version"] != float64(2) || updated["enabled"] != false || updated["rolloutPercent"] != float64(80) {
		t.Fatalf("unexpected updated flag: %v", updated)
	}
	if updated["name"] != "Checkout redesign" || updated["updatedBy"] != adminEmail {
		t.Fatalf("patch lost fields: %v", updated)
	}

	code, raw, _ = e.request(admin, "PUT", "/api/flags/checkout-redesign", map[string]any{"rolloutPercent": 150}, nil)
	if code != 400 || errorCode(t, raw) != "validation_error" {
		t.Fatalf("invalid patch = %d %s", code, raw)
	}
	code, raw, _ = e.request(admin, "PUT", "/api/flags/missing", map[string]any{"enabled": true}, nil)
	if code != 404 || errorCode(t, raw) != "flag_not_found" {
		t.Fatalf("patch missing = %d %s", code, raw)
	}
	code, raw, _ = e.request(admin, "GET", "/api/flags/missing", nil, nil)
	if code != 404 || errorCode(t, raw) != "flag_not_found" {
		t.Fatalf("get missing = %d %s", code, raw)
	}

	code, raw, _ = e.request(admin, "GET", "/api/flags", nil, nil)
	list := decodeMap(t, raw)
	if code != 200 || len(list["flags"].([]any)) != 1 {
		t.Fatalf("list flags = %d %s", code, raw)
	}

	code, _, _ = e.request(admin, "DELETE", "/api/flags/checkout-redesign", nil, nil)
	if code != 204 {
		t.Fatalf("delete flag = %d", code)
	}
	code, raw, _ = e.request(admin, "DELETE", "/api/flags/checkout-redesign", nil, nil)
	if code != 404 {
		t.Fatalf("delete missing flag = %d %s", code, raw)
	}

	// Audit trail recorded the lifecycle.
	code, raw, _ = e.request(admin, "GET", "/api/audit?limit=20", nil, nil)
	if code != 200 {
		t.Fatalf("audit = %d %s", code, raw)
	}
	entries := decodeMap(t, raw)["entries"].([]any)
	actions := map[string]bool{}
	for _, rawEntry := range entries {
		actions[rawEntry.(map[string]any)["action"].(string)] = true
	}
	if !actions["flag.created"] || !actions["flag.updated"] || !actions["flag.deleted"] {
		t.Fatalf("missing audit actions: %v", actions)
	}
	code, raw, _ = e.request(admin, "GET", "/api/audit?limit=abc", nil, nil)
	if code != 400 || errorCode(t, raw) != "validation_error" {
		t.Fatalf("bad audit limit = %d %s", code, raw)
	}
}

func TestUsersAndRBAC(t *testing.T) {
	e := newTestEnv(t)
	admin := newClient()
	e.setupAdmin(admin)

	// Create editor and viewer.
	code, raw, _ := e.request(admin, "POST", "/api/users", map[string]any{
		"email": "editor@example.com", "name": "Editor One", "password": "editor-password-1", "role": "editor",
	}, nil)
	if code != 201 {
		t.Fatalf("create editor = %d %s", code, raw)
	}
	editorID := decodeMap(t, raw)["id"].(string)
	code, raw, _ = e.request(admin, "POST", "/api/users", map[string]any{
		"email": "viewer@example.com", "name": "Viewer One", "password": "viewer-password-1", "role": "viewer",
	}, nil)
	if code != 201 {
		t.Fatalf("create viewer = %d %s", code, raw)
	}
	viewerID := decodeMap(t, raw)["id"].(string)

	// Validation and conflicts.
	for i, tc := range []struct {
		body map[string]any
		code int
		err  string
	}{
		{map[string]any{"email": "editor@example.com", "name": "Dup", "password": "long-enough-1", "role": "viewer"}, 409, "user_email_exists"},
		{map[string]any{"email": "bad-email", "name": "Bad", "password": "long-enough-1", "role": "viewer"}, 400, "validation_error"},
		{map[string]any{"email": "x@example.com", "name": "X", "password": "short", "role": "viewer"}, 400, "validation_error"},
		{map[string]any{"email": "x@example.com", "name": "X", "password": "long-enough-1", "role": "superuser"}, 400, "validation_error"},
	} {
		code, raw, _ := e.request(admin, "POST", "/api/users", tc.body, nil)
		if code != tc.code || errorCode(t, raw) != tc.err {
			t.Errorf("user case %d: %d %s", i, code, raw)
		}
	}

	editor := newClient()
	e.login(editor, "editor@example.com", "editor-password-1")
	viewer := newClient()
	e.login(viewer, "viewer@example.com", "viewer-password-1")
	anon := newClient()

	e.createFlag(admin, "base-flag", nil)

	type tc struct {
		name   string
		client *http.Client
		method string
		path   string
		body   any
		want   int
		errC   string
	}
	cases := []tc{
		{"viewer list flags", viewer, "GET", "/api/flags", nil, 200, ""},
		{"viewer get flag", viewer, "GET", "/api/flags/base-flag", nil, 200, ""},
		{"viewer audit", viewer, "GET", "/api/audit", nil, 200, ""},
		{"viewer create flag", viewer, "POST", "/api/flags", map[string]any{"key": "viewer-flag", "name": "V"}, 403, "forbidden"},
		{"viewer update flag", viewer, "PUT", "/api/flags/base-flag", map[string]any{"enabled": false}, 403, "forbidden"},
		{"viewer delete flag", viewer, "DELETE", "/api/flags/base-flag", nil, 403, "forbidden"},
		{"viewer list users", viewer, "GET", "/api/users", nil, 403, "forbidden"},
		{"viewer create user", viewer, "POST", "/api/users", map[string]any{}, 403, "forbidden"},
		{"viewer list keys", viewer, "GET", "/api/keys", nil, 403, "forbidden"},
		{"viewer create key", viewer, "POST", "/api/keys", map[string]any{"name": "x"}, 403, "forbidden"},
		{"editor get flag", editor, "GET", "/api/flags/base-flag", nil, 200, ""},
		{"editor create flag", editor, "POST", "/api/flags", map[string]any{"key": "editor-flag", "name": "Editor"}, 201, ""},
		{"editor update flag", editor, "PUT", "/api/flags/base-flag", map[string]any{"rolloutPercent": 10}, 200, ""},
		{"editor delete flag", editor, "DELETE", "/api/flags/editor-flag", nil, 204, ""},
		{"editor audit", editor, "GET", "/api/audit", nil, 200, ""},
		{"editor list users", editor, "GET", "/api/users", nil, 403, "forbidden"},
		{"editor create user", editor, "POST", "/api/users", map[string]any{}, 403, "forbidden"},
		{"editor list keys", editor, "GET", "/api/keys", nil, 403, "forbidden"},
		{"admin list users", admin, "GET", "/api/users", nil, 200, ""},
		{"admin list keys", admin, "GET", "/api/keys", nil, 200, ""},
		{"admin create key", admin, "POST", "/api/keys", map[string]any{"name": "svc"}, 201, ""},
		{"admin audit", admin, "GET", "/api/audit", nil, 200, ""},
		{"anon list flags", anon, "GET", "/api/flags", nil, 401, "unauthenticated"},
		{"anon audit", anon, "GET", "/api/audit", nil, 401, "unauthenticated"},
		{"anon create flag", anon, "POST", "/api/flags", map[string]any{}, 401, "unauthenticated"},
		{"anon list keys", anon, "GET", "/api/keys", nil, 401, "unauthenticated"},
		{"anon evaluate", anon, "POST", "/api/evaluate", map[string]any{"flagKey": "base-flag", "userKey": "u"}, 401, "api_key_required"},
	}
	for _, c := range cases {
		code, raw, _ := e.request(c.client, c.method, c.path, c.body, nil)
		if code != c.want {
			t.Errorf("%s: status = %d, want %d (body=%s)", c.name, code, c.want, raw)
			continue
		}
		if c.errC != "" && errorCode(t, raw) != c.errC {
			t.Errorf("%s: error code = %q, want %q (%s)", c.name, errorCode(t, raw), c.errC, raw)
		}
	}

	// Role changes and guards.
	code, raw, _ = e.request(admin, "PATCH", "/api/users/"+editorID, map[string]any{"role": "viewer"}, nil)
	if code != 200 || decodeMap(t, raw)["role"] != "viewer" {
		t.Fatalf("patch role = %d %s", code, raw)
	}
	code, raw, _ = e.request(editor, "POST", "/api/flags", map[string]any{"key": "after-demote", "name": "No"}, nil)
	if code != 403 || errorCode(t, raw) != "forbidden" {
		t.Fatalf("demoted editor create = %d %s", code, raw)
	}
	code, raw, _ = e.request(admin, "PATCH", "/api/users/usr_missing", map[string]any{"role": "viewer"}, nil)
	if code != 404 || errorCode(t, raw) != "user_not_found" {
		t.Fatalf("patch missing user = %d %s", code, raw)
	}
	code, raw, _ = e.request(admin, "PATCH", "/api/users/"+viewerID, map[string]any{}, nil)
	if code != 400 || errorCode(t, raw) != "validation_error" {
		t.Fatalf("patch without role = %d %s", code, raw)
	}
	adminID := decodeMap(t, e.mustMe(admin))["id"].(string)
	code, raw, _ = e.request(admin, "PATCH", "/api/users/"+adminID, map[string]any{"role": "viewer"}, nil)
	if code != 409 || errorCode(t, raw) != "last_admin" {
		t.Fatalf("demote last admin = %d %s", code, raw)
	}

	// Deleting a user revokes their session.
	code, _, _ = e.request(admin, "DELETE", "/api/users/"+viewerID, nil, nil)
	if code != 204 {
		t.Fatalf("delete viewer = %d", code)
	}
	code, raw, _ = e.request(viewer, "GET", "/api/flags", nil, nil)
	if code != 401 || errorCode(t, raw) != "unauthenticated" {
		t.Fatalf("deleted user session still works: %d %s", code, raw)
	}
	code, raw, _ = e.request(admin, "DELETE", "/api/users/"+adminID, nil, nil)
	if code != 409 || errorCode(t, raw) != "self_delete" {
		t.Fatalf("self delete = %d %s", code, raw)
	}
	code, raw, _ = e.request(admin, "GET", "/api/users", nil, nil)
	users := decodeMap(t, raw)["users"].([]any)
	if len(users) != 2 {
		t.Fatalf("users after delete = %d, want 2", len(users))
	}
	for _, u := range users {
		if _, leaked := u.(map[string]any)["passwordHash"]; leaked {
			t.Fatal("user list leaked passwordHash")
		}
	}
}

func (e *testEnv) mustMe(c *http.Client) []byte {
	e.t.Helper()
	code, raw, _ := e.request(c, "GET", "/api/auth/me", nil, nil)
	if code != 200 {
		e.t.Fatalf("me = %d %s", code, raw)
	}
	return raw
}

func TestAPIKeysLifecycle(t *testing.T) {
	e := newTestEnv(t)
	admin := newClient()
	e.setupAdmin(admin)

	code, raw, _ := e.request(admin, "POST", "/api/keys", map[string]any{"name": "  "}, nil)
	if code != 400 || errorCode(t, raw) != "validation_error" {
		t.Fatalf("empty key name = %d %s", code, raw)
	}
	code, raw, _ = e.request(admin, "POST", "/api/keys", map[string]any{"name": "checkout-service"}, nil)
	if code != 201 {
		t.Fatalf("create key = %d %s", code, raw)
	}
	created := decodeMap(t, raw)
	key := created["key"].(string)
	apiKey := created["apiKey"].(map[string]any)
	if !strings.HasPrefix(key, "ff_") || apiKey["prefix"] != key[:10] {
		t.Fatalf("unexpected key payload: %v", created)
	}
	if _, leaked := apiKey["keyHash"]; leaked {
		t.Fatal("keyHash leaked")
	}

	code, raw, _ = e.request(admin, "GET", "/api/keys", nil, nil)
	if code != 200 {
		t.Fatalf("list keys = %d %s", code, raw)
	}
	if strings.Contains(string(raw), key) {
		t.Fatal("plaintext key returned by list endpoint")
	}
	keys := decodeMap(t, raw)["keys"].([]any)
	if len(keys) != 1 {
		t.Fatalf("keys len = %d", len(keys))
	}
	id := keys[0].(map[string]any)["id"].(string)

	// The key works for evaluation with both header styles.
	for _, hdr := range []map[string]string{
		{"Authorization": "Bearer " + key},
		{"X-API-Key": key},
	} {
		code, raw, _ = e.request(newClient(), "POST", "/api/evaluate", map[string]any{"flagKey": "missing", "userKey": "u1"}, hdr)
		if code != 200 {
			t.Fatalf("evaluate with key = %d %s", code, raw)
		}
	}

	code, _, _ = e.request(admin, "DELETE", "/api/keys/"+id, nil, nil)
	if code != 204 {
		t.Fatalf("delete key = %d", code)
	}
	code, raw, _ = e.request(newClient(), "POST", "/api/evaluate", map[string]any{"flagKey": "missing", "userKey": "u1"}, map[string]string{"Authorization": "Bearer " + key})
	if code != 401 || errorCode(t, raw) != "invalid_api_key" {
		t.Fatalf("revoked key = %d %s", code, raw)
	}
	code, raw, _ = e.request(admin, "DELETE", "/api/keys/"+id, nil, nil)
	if code != 404 || errorCode(t, raw) != "key_not_found" {
		t.Fatalf("delete missing key = %d %s", code, raw)
	}
}

func TestImproperRequests(t *testing.T) {
	e := newTestEnv(t)
	admin := newClient()
	e.setupAdmin(admin)

	code, raw, _ := e.request(admin, "POST", "/api/flags", "{not-json", nil)
	if code != 400 || errorCode(t, raw) != "invalid_json" {
		t.Fatalf("invalid json = %d %s", code, raw)
	}
	code, raw, _ = e.request(admin, "POST", "/api/flags", map[string]any{"key": "ct"}, map[string]string{"Content-Type": "text/plain"})
	if code != 415 || errorCode(t, raw) != "unsupported_media_type" {
		t.Fatalf("wrong content type = %d %s", code, raw)
	}
	big := `{"key":"big","name":"` + strings.Repeat("a", 1<<20+64) + `"}`
	code, raw, _ = e.request(admin, "POST", "/api/flags", big, nil)
	if code != 413 || errorCode(t, raw) != "payload_too_large" {
		t.Fatalf("oversized body = %d %s", code, raw[:min(len(raw), 200)])
	}
	// Two JSON values in one body are rejected.
	code, raw, _ = e.request(admin, "POST", "/api/flags", `{"key":"a","name":"A"}{"x":1}`, nil)
	if code != 400 || errorCode(t, raw) != "invalid_json" {
		t.Fatalf("trailing json = %d %s", code, raw)
	}
	// Cross-origin cookie-authenticated mutation is rejected.
	code, raw, _ = e.request(admin, "POST", "/api/flags", map[string]any{"key": "csrf", "name": "CSRF"}, map[string]string{"Origin": "http://evil.example"})
	if code != 403 || errorCode(t, raw) != "bad_origin" {
		t.Fatalf("cross-origin create = %d %s", code, raw)
	}
	// Same-origin Origin header is accepted.
	code, raw, _ = e.request(admin, "POST", "/api/flags", map[string]any{"key": "same-origin", "name": "Same"}, map[string]string{"Origin": e.ts.URL})
	if code != 201 {
		t.Fatalf("same-origin create = %d %s", code, raw)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
