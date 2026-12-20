package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/verkstaddev/flagforge/internal/eval"
	"github.com/verkstaddev/flagforge/internal/store"
)

func TestEvaluateEndpoint(t *testing.T) {
	e := newTestEnv(t)
	admin := newClient()
	e.setupAdmin(admin)
	key := e.createKey(admin, "svc")
	e.createFlag(admin, "checkout", map[string]any{
		"enabled": true, "rolloutPercent": 50, "allow": []string{"alice"}, "deny": []string{"bob"},
	})
	e.createFlag(admin, "disabled-flag", map[string]any{"enabled": false, "rolloutPercent": 100})
	headers := map[string]string{"Authorization": "Bearer " + key}
	anon := newClient()

	cases := []struct {
		name    string
		body    any
		headers map[string]string
		status  int
		errCode string
	}{
		{"no key", map[string]any{"flagKey": "checkout", "userKey": "u"}, nil, 401, "api_key_required"},
		{"bad key", map[string]any{"flagKey": "checkout", "userKey": "u"}, map[string]string{"Authorization": "Bearer ff_wrong"}, 401, "invalid_api_key"},
		{"missing flag key", map[string]any{"userKey": "u"}, headers, 400, "validation_error"},
		{"missing user key", map[string]any{"flagKey": "checkout"}, headers, 400, "validation_error"},
		{"too long user", map[string]any{"flagKey": "checkout", "userKey": strings.Repeat("u", 300)}, headers, 400, "validation_error"},
	}
	for _, tc := range cases {
		code, raw, _ := e.request(anon, "POST", "/api/evaluate", tc.body, tc.headers)
		if code != tc.status || errorCode(t, raw) != tc.errCode {
			t.Errorf("%s: %d %s", tc.name, code, raw)
		}
	}

	evalFor := func(flagKey, userKey string) map[string]any {
		t.Helper()
		code, raw, _ := e.request(anon, "POST", "/api/evaluate", map[string]string{"flagKey": flagKey, "userKey": userKey}, headers)
		if code != 200 {
			t.Fatalf("evaluate %s/%s = %d %s", flagKey, userKey, code, raw)
		}
		return decodeMap(t, raw)
	}

	res := evalFor("checkout", "alice")
	if res["enabled"] != true || res["reason"] != "override_allow" || res["flagKey"] != "checkout" || res["userKey"] != "alice" {
		t.Fatalf("allow override: %v", res)
	}
	res = evalFor("checkout", "bob")
	if res["enabled"] != false || res["reason"] != "override_deny" {
		t.Fatalf("deny override: %v", res)
	}
	res = evalFor("disabled-flag", "anyone")
	if res["enabled"] != false || res["reason"] != "disabled" {
		t.Fatalf("disabled flag: %v", res)
	}
	res = evalFor("unknown-flag", "anyone")
	if res["enabled"] != false || res["reason"] != "not_found" {
		t.Fatalf("unknown flag: %v", res)
	}
	if res["rolloutPercent"] != float64(0) {
		t.Fatalf("unknown flag rolloutPercent: %v", res)
	}

	// Deterministic user-level result matches the eval package.
	first := evalFor("checkout", "user-777")
	for i := 0; i < 5; i++ {
		again := evalFor("checkout", "user-777")
		if again["enabled"] != first["enabled"] || again["reason"] != first["reason"] {
			t.Fatalf("non-deterministic evaluation: %v vs %v", first, again)
		}
	}
	want := eval.Bucket("checkout", "user-777") < 50*100
	if first["enabled"] != want || first["reason"] != "rollout" {
		t.Fatalf("rollout result %v does not match bucket (want %v)", first, want)
	}

	// Metrics count evaluations.
	code, raw, _ := e.request(anon, "GET", "/metrics", nil, nil)
	if code != 200 || !strings.Contains(string(raw), "flag_evaluations_total") {
		t.Fatalf("metrics = %d %s", code, raw)
	}
}

func TestSSEStreamsMutationEvents(t *testing.T) {
	e := newTestEnv(t)
	admin := newClient()
	e.setupAdmin(admin)

	// Unauthenticated SSE gets a JSON 401, not a stream.
	code, raw, _ := e.request(newClient(), "GET", "/api/events", nil, nil)
	if code != 401 || errorCode(t, raw) != "unauthenticated" {
		t.Fatalf("anon SSE = %d %s", code, raw)
	}

	streamClient := &http.Client{Jar: admin.Jar}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", e.ts.URL+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := streamClient.Do(req)
	if err != nil {
		t.Fatalf("SSE connect: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("SSE status = %d", res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("SSE content type = %q", ct)
	}
	reader := bufio.NewReader(res.Body)
	line, err := reader.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, ": connected") {
		t.Fatalf("initial SSE line = %q, err=%v", line, err)
	}

	events := make(chan string, 4)
	go func() {
		for {
			l, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			if strings.HasPrefix(l, "data: ") {
				events <- strings.TrimSpace(strings.TrimPrefix(l, "data: "))
			}
		}
	}()

	// Wait until the broker registered the subscriber before mutating.
	deadline := time.Now().Add(2 * time.Second)
	for e.srv.broker.Subscribers() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	e.createFlag(admin, "live-flag", nil)

	select {
	case rawEvent := <-events:
		var ev Event
		if err := json.Unmarshal([]byte(rawEvent), &ev); err != nil {
			t.Fatalf("event JSON %q: %v", rawEvent, err)
		}
		if ev.Type != "flag.created" || ev.Target != "live-flag" || ev.Actor != adminEmail {
			t.Fatalf("unexpected event: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for SSE event")
	}

	// Changing a flag emits flag.updated.
	code, raw, _ = e.request(admin, "PUT", "/api/flags/live-flag", map[string]any{"enabled": false}, nil)
	if code != 200 {
		t.Fatalf("update flag = %d %s", code, raw)
	}
	select {
	case rawEvent := <-events:
		if !strings.Contains(rawEvent, `"flag.updated"`) || !strings.Contains(rawEvent, `"live-flag"`) {
			t.Fatalf("unexpected update event: %s", rawEvent)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for flag.updated event")
	}

	cancel()
	_ = res.Body.Close()
	waitFor(t, time.Second, func() bool { return e.srv.broker.Subscribers() == 0 })
}

func TestSecurityHeaders(t *testing.T) {
	e := newTestEnv(t)
	c := newClient()
	code, _, hdr := e.request(c, "GET", "/healthz", nil, nil)
	if code != 200 {
		t.Fatalf("healthz = %d", code)
	}
	csp := hdr.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", "script-src 'self'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP %q missing %q", csp, want)
		}
	}
	checks := map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
	}
	for name, want := range checks {
		if got := hdr.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if hdr.Get("X-Request-Id") == "" {
		t.Error("missing X-Request-Id header")
	}
	code, raw, _ := e.request(c, "GET", "/healthz", nil, nil)
	if code != 200 || !strings.Contains(string(raw), `"ok"`) {
		t.Fatalf("healthz body = %s", raw)
	}
	code, raw, _ = e.request(c, "GET", "/readyz", nil, nil)
	if code != 200 || !strings.Contains(string(raw), `"ready"`) {
		t.Fatalf("readyz body = %s", raw)
	}
}

func TestMetricsAndRequestLogging(t *testing.T) {
	e := newTestEnv(t)
	admin := newClient()
	e.setupAdmin(admin)
	key := e.createKey(admin, "metrics-svc")
	e.createFlag(admin, "metrics-flag", nil)
	code, raw, _ := e.request(newClient(), "POST", "/api/evaluate", map[string]string{"flagKey": "metrics-flag", "userKey": "u"}, map[string]string{"X-API-Key": key})
	if code != 200 {
		t.Fatalf("evaluate = %d %s", code, raw)
	}

	code, raw, hdr := e.request(newClient(), "GET", "/metrics", nil, nil)
	if code != 200 {
		t.Fatalf("metrics = %d", code)
	}
	if !strings.HasPrefix(hdr.Get("Content-Type"), "text/plain") {
		t.Fatalf("metrics content type = %q", hdr.Get("Content-Type"))
	}
	body := string(raw)
	for _, want := range []string{
		"# TYPE http_requests_total counter",
		`http_requests_total{method="POST",route="/api/evaluate",status="200"} 1`,
		"# TYPE flag_evaluations_total counter",
		`flag_evaluations_total{enabled="true"} 1`,
		"flags_total 1",
		"sse_subscribers 0",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics missing %q\n%s", want, body)
		}
	}

	logs := e.logs.String()
	lines := strings.Split(strings.TrimSpace(logs), "\n")
	if len(lines) < 3 {
		t.Fatalf("expected log lines, got %q", logs)
	}
	found := false
	for _, line := range lines {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line is not JSON: %q (%v)", line, err)
		}
		for _, field := range []string{"time", "level", "request_id", "method", "path", "route", "status", "duration_ms", "remote"} {
			if _, ok := entry[field]; !ok {
				t.Errorf("log line missing %q: %s", field, line)
			}
		}
		if strings.Contains(line, adminPassword) || strings.Contains(line, key) {
			t.Fatalf("log line leaked a secret: %s", line)
		}
		if entry["route"] == "/api/evaluate" && entry["method"] == "POST" {
			found = true
			if entry["status"] != float64(200) || entry["path"] != "/api/evaluate" {
				t.Errorf("unexpected evaluate log: %v", entry)
			}
		}
	}
	if !found {
		t.Fatalf("evaluate request not found in logs: %s", logs)
	}
}

func TestStaticFilesAndNotFound(t *testing.T) {
	e := newTestEnv(t)
	c := newClient()
	cases := []struct {
		path string
		ct   string
		body string
	}{
		{"/", "text/html", "FlagForge"},
		{"/index.html", "text/html", "FlagForge"},
		{"/app.js", "text/javascript", "FlagForge dashboard"},
		{"/styles.css", "text/css", "--accent"},
		{"/favicon.svg", "image/svg+xml", "<svg"},
		{"/flags/deep-link", "text/html", "FlagForge"},
	}
	for _, tc := range cases {
		code, raw, hdr := e.request(c, "GET", tc.path, nil, nil)
		if code != 200 {
			t.Errorf("GET %s = %d", tc.path, code)
			continue
		}
		if !strings.Contains(hdr.Get("Content-Type"), tc.ct) {
			t.Errorf("GET %s content-type = %q, want %s", tc.path, hdr.Get("Content-Type"), tc.ct)
		}
		if !strings.Contains(string(raw), tc.body) {
			t.Errorf("GET %s body missing %q", tc.path, tc.body)
		}
		if hdr.Get("Cache-Control") != "no-store" {
			t.Errorf("GET %s cache-control = %q", tc.path, hdr.Get("Cache-Control"))
		}
	}
	code, raw, _ := e.request(c, "GET", "/api/does-not-exist", nil, nil)
	if code != 404 || errorCode(t, raw) != "not_found" {
		t.Fatalf("unknown API route = %d %s", code, raw)
	}
}

func TestPersistenceAcrossRestart(t *testing.T) {
	path := t.TempDir() + "/flagforge.json"
	e := newTestEnvAt(t, path)
	admin := newClient()
	e.setupAdmin(admin)
	key := e.createKey(admin, "persisted-svc")
	e.createFlag(admin, "persisted-flag", map[string]any{"rolloutPercent": 60, "allow": []string{"alice"}})
	e.ts.Close()

	// Reopen from disk with a brand-new server.
	e2 := newTestEnvAt(t, path)
	fresh := newClient()
	code, raw, _ := e2.request(fresh, "POST", "/api/auth/login", map[string]string{"email": adminEmail, "password": adminPassword}, nil)
	if code != 200 {
		t.Fatalf("login after restart = %d %s", code, raw)
	}
	code, raw, _ = e2.request(fresh, "GET", "/api/flags/persisted-flag", nil, nil)
	if code != 200 {
		t.Fatalf("flag after restart = %d %s", code, raw)
	}
	flag := decodeMap(t, raw)
	if flag["rolloutPercent"] != float64(60) || flag["updatedBy"] != adminEmail {
		t.Fatalf("flag fields after restart: %v", flag)
	}
	code, raw, _ = e2.request(newClient(), "POST", "/api/evaluate", map[string]string{"flagKey": "persisted-flag", "userKey": "alice"}, map[string]string{"Authorization": "Bearer " + key})
	if code != 200 || !strings.Contains(string(raw), "override_allow") {
		t.Fatalf("evaluate after restart = %d %s", code, raw)
	}
	code, raw, _ = e2.request(fresh, "GET", "/api/audit", nil, nil)
	if code != 200 || !strings.Contains(string(raw), "flag.created") {
		t.Fatalf("audit after restart = %d %s", code, raw)
	}
	code, raw, _ = e2.request(fresh, "GET", "/api/users", nil, nil)
	if code != 200 || !strings.Contains(string(raw), adminEmail) {
		t.Fatalf("users after restart = %d %s", code, raw)
	}
}

func TestSecureCookieOption(t *testing.T) {
	st, _ := storeOpen(t)
	srv := New(st, Config{SessionTTL: time.Hour, LogWriter: &syncBuffer{}, SecureCookies: true})
	ts := newHTTPTestServer(t, srv)
	e := &testEnv{t: t, srv: srv, ts: ts, st: st}
	c := newClient()
	code, raw, hdr := e.request(c, "POST", "/api/setup", map[string]string{"email": adminEmail, "name": "Admin", "password": adminPassword}, nil)
	if code != 201 {
		t.Fatalf("setup = %d %s", code, raw)
	}
	cookies := (&http.Response{Header: hdr}).Cookies()
	if len(cookies) == 0 || !cookies[0].Secure {
		t.Fatalf("expected Secure cookie, got %+v", cookies)
	}
}

func TestRateLimiterWindow(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	rl := newRateLimiter(3, time.Minute, func() time.Time { return now })
	for i := 0; i < 3; i++ {
		if !rl.Allow("1.2.3.4") {
			t.Fatalf("attempt %d denied", i+1)
		}
	}
	if rl.Allow("1.2.3.4") {
		t.Fatal("4th attempt allowed")
	}
	if !rl.Allow("5.6.7.8") {
		t.Fatal("other key should be independent")
	}
	if ra := rl.RetryAfter("1.2.3.4"); ra <= 0 || ra > time.Minute {
		t.Fatalf("RetryAfter = %v", ra)
	}
	now = now.Add(61 * time.Second)
	if !rl.Allow("1.2.3.4") {
		t.Fatal("attempt after window reset denied")
	}
	rl.Reset()
	if rl.RetryAfter("1.2.3.4") != 0 {
		t.Fatal("RetryAfter after Reset != 0")
	}
}

func TestBrokerPublishSubscribe(t *testing.T) {
	b := newBroker()
	ch, cancel, ok := b.Subscribe()
	if !ok {
		t.Fatal("Subscribe failed")
	}
	if b.Subscribers() != 1 {
		t.Fatalf("Subscribers = %d", b.Subscribers())
	}
	b.Publish(Event{Type: "flag.updated", Target: "x"})
	select {
	case ev := <-ch:
		if ev.Type != "flag.updated" || ev.Target != "x" || ev.At.IsZero() {
			t.Fatalf("unexpected event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("no event received")
	}
	// Filling the buffer must not block the publisher.
	for i := 0; i < 100; i++ {
		b.Publish(Event{Type: "flood"})
	}
	cancel()
	cancel() // idempotent
	if b.Subscribers() != 0 {
		t.Fatalf("Subscribers after cancel = %d", b.Subscribers())
	}
	// Subscriber cap is enforced.
	var cancels []func()
	for i := 0; i < maxSubscribers; i++ {
		_, c, ok := b.Subscribe()
		if !ok {
			t.Fatalf("subscribe %d failed before cap", i)
		}
		cancels = append(cancels, c)
	}
	if _, _, ok := b.Subscribe(); ok {
		t.Fatal("subscribe beyond cap succeeded")
	}
	for _, c := range cancels {
		c()
	}
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}

func storeOpen(t *testing.T) (*store.Store, error) {
	t.Helper()
	return store.Open("")
}

func newHTTPTestServer(t *testing.T, srv *Server) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts
}
