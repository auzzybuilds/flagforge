# Design

FlagForge is a single Go binary: HTTP server, embedded dashboard and file-backed store. This document explains the data model, authentication, evaluation semantics, concurrency and the tradeoffs behind them.

## Components

| Package | Responsibility |
| --- | --- |
| `internal/store` | Mutex-protected state: users, sessions, API keys, flags, audit log. Validation and atomic JSON persistence. |
| `internal/auth` | PBKDF2-HMAC-SHA256 password hashing, random tokens, SHA-256 token/key hashing, API key generation. |
| `internal/eval` | Pure functions: deterministic bucket and flag evaluation. No I/O, no clock. |
| `internal/server` | HTTP routes, middleware (request IDs, JSON logs, security headers, panic recovery), auth/RBAC, SSE broker, rate limiter, Prometheus metrics, embedded static files. |
| `web` | Embedded HTML, CSS and vanilla JS dashboard (`go:embed`). |
| `cmd/flagforge` | Server entry point, flags/env parsing, graceful shutdown. |
| `cmd/flagbench` | HTTP load generator used for the measured evaluation numbers. |

Dependencies point inward: `server` uses `store`, `auth` and `eval`; `eval` uses only `store.Flag`; `store` and `auth` use only the standard library.

## Data model

State is one JSON document:

- `users`: id, email (unique, lowercased), name, role (`admin`/`editor`/`viewer`), PBKDF2 hash, creation time.
- `sessions`: SHA-256 hash of the session token → user id and expiry. Plaintext tokens never hit disk.
- `apiKeys`: id, name, display prefix (first 10 characters), SHA-256 hash of the key, creation time.
- `flags`: key (unique slug), name, description, enabled, rollout percent, allow/deny user keys, version, timestamps and last actor.
- `audit`: append-only entries with id, time, actor email, action, target and human-readable details.

### Persistence and atomicity

Every mutation runs under the store mutex and then writes the complete document:

1. `json.MarshalIndent` the data.
2. Create a temp file in the same directory, write, `fsync`, close, `chmod 0600`.
3. `os.Rename` over `data.json` (atomic on POSIX).

If a mutation fails in memory or while persisting, the in-memory change is rolled back where practical (users, flags, keys, audit) and the store keeps serving the previous state. On startup, a missing file means empty state; an empty file opens as empty; corrupt JSON is a startup error rather than silent data loss.

**Tradeoff:** every write rewrites the entire file, and concurrency is a single process-wide mutex. That is appropriate for admin-frequency writes (flags, users, keys) and evaluation reads, which only take a read lock on the flag map. A production multi-node deployment would replace this package with rows in Postgres and keep the same handler and eval code.

## Authentication and sessions

- **Passwords:** PBKDF2-HMAC-SHA256, 210,000 iterations, 16-byte random salt, 32-byte derived key, self-describing encoded form `pbkdf2-sha256$210000$<salt>$<hash>`. Verification is constant-time. The implementation is in `internal/auth` with RFC 8018 test vectors.
- **Sessions:** 32 random bytes, base64url (unpadded), sent as `ff_session` cookie (`HttpOnly`, `SameSite=Lax`, `Path=/`, `Secure` optional, expiry = session TTL). Only SHA-256(token) is stored. Expired sessions are purged lazily while looking up and creating sessions.
- **API keys:** `ff_` prefix plus 32 random bytes, shown once at creation. Only SHA-256(key) and a display prefix are stored. The evaluation endpoint accepts `Authorization: Bearer` or `X-API-Key`.
- **First-run setup:** while no users exist, `POST /api/setup` creates the first admin atomically (`BootstrapAdmin` checks count and inserts under one lock). After that it returns `409 setup_complete`. No default credentials exist.
- **Login throttling:** fixed-window per-IP limiter (10 attempts/minute) in memory; 429 responses include `Retry-After`. Unknown emails still pay for a dummy PBKDF2 computation to reduce timing differences.
- **CSRF posture:** cookie-authenticated unsafe requests are rejected when an `Origin` header is present and does not match the request host. Requests without an `Origin` header (curl, server-to-server) are allowed. Cookies are `SameSite=Lax`. The dashboard only sends same-origin fetches.

## RBAC

Three ordered roles: viewer (read flags and audit), editor (also create/update/delete flags), admin (also manage users and SDK keys). `requireRole(min, handler)` authenticates the cookie session, checks the hierarchy, enforces same-origin on unsafe methods, and puts the user in the request context. Unknown cookie or missing cookie → `401 unauthenticated`; known user below the required level → `403 forbidden`.

Guards:

- The last admin cannot be demoted or deleted (`409 last_admin`).
- A user cannot delete their own account (`409 self_delete`).
- Deleting a user removes their sessions immediately.

## Evaluation

```text
Evaluate(flag, userKey):
  if flag == nil                         -> enabled=false, reason=not_found
  if userKey in flag.Deny                -> enabled=false, reason=override_deny
  if userKey in flag.Allow               -> enabled=true,  reason=override_allow
  if !flag.Enabled                       -> enabled=false, reason=disabled
  if rolloutPercent >= 100               -> enabled=true,  reason=rollout
  if rolloutPercent <= 0                 -> enabled=false, reason=rollout
  enabled = Bucket(flag.Key, userKey) < rolloutPercent * 100
             where Bucket = fnv1a64(flagKey + ":" + userKey) % 10000
```

Why this order:

- Deny wins over allow so a kill-switch override cannot be accidentally defeated by an allow list.
- Overrides apply to disabled flags so a specific user can be let into a dark-mode feature (allow) or kept out (deny) without changing global state.
- Bucketing depends on both the flag key and the user key, so the same user lands in independent buckets for different flags, and the same flag gives the same result on every node and after restarts.
- The bucketing space is 10,000 so 1% granularity is exact. Distribution tests check each percentage across 20,000 users within ±1.5 percentage points.

`eval` is pure: tests cover determinism, edge percentages, override precedence and distribution without HTTP.

## SSE and realtime updates

`Broker` keeps a map of subscriber channels (buffer 32, cap 256 subscribers). `Publish` uses a non-blocking send so one slow dashboard cannot stall mutations; a full buffer drops the event for that subscriber. Handlers publish after the store mutation succeeds, with type, target, actor and timestamp. `GET /api/events` checks auth, registers a subscriber, writes headers, flushes `: connected`, then loops on request context, events and a 15-second heartbeat. The dashboard opens one `EventSource` after sign-in, shows `Live`/`Reconnecting`, and refreshes its current view (debounced) when an event arrives.

## HTTP middleware and operations

Order (outermost first): panic recovery → security headers → request logging/metrics → mux.

- **Request logs:** one JSON object per request to stdout with time, level, request_id, method, path (without query string), route pattern, status, duration_ms, remote IP. No bodies, passwords or keys are logged.
- **Metrics:** hand-written counters and gauges in Prometheus text format. Routes use the ServeMux pattern (without method) to keep label cardinality bounded.
- **Security headers:** CSP (`default-src 'self'`, `script-src 'self'`, `style-src 'self' 'unsafe-inline'` for the few dynamic meter widths, no inline scripts), `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, `Cross-Origin-Opener-Policy: same-origin`.
- **Body handling:** 1 MB limit via `http.MaxBytesReader`, required `application/json` content type, exactly one JSON value per request.
- **Graceful shutdown:** SIGINT/SIGTERM triggers `http.Server.Shutdown` with a 5-second deadline.

## Dashboard

The UI is dependency-free vanilla JS rendered into `#root` by `web/app.js` (~900 lines), styled by `web/styles.css`. It keeps state in memory and re-renders per view. Security-relevant choices:

- All user-controlled strings are escaped before insertion into HTML templates.
- No `onclick` attributes, no inline scripts, no external resources (CSP compatible).
- API calls use `credentials: "same-origin"` and JSON; errors are shown as toasts or inline form errors.
- Rollout meter widths are applied through CSSOM (`element.style.width`), not inline markup.

The chart-free design keeps the embedded payload tiny: the whole UI is about 80 KB of text and the full binary is a few MB.

## Benchmark methodology and caveats

- Go micro-benchmarks isolate `Evaluate` and `Bucket` (ns/op, allocations).
- `cmd/flagbench` measures the real HTTP path with 20 keep-alive workers for 3 seconds, generating a fresh user key per request, reporting throughput and client-side p50/p95/p99.
- Environment: 2 vCPU shared cloud VM, Go 1.23.6, loopback HTTP (no TLS). Numbers are reproducible with the commands in `docs/BENCHMARKS.md`, not absolute promises.

## Known limitations

- Single workspace, single node, JSON snapshot storage.
- No flag change history beyond audit entries; no scheduling or experimentation statistics.
- No user-attribute targeting, only per-user allow/deny lists and percentage rollout.
- Login limiter and metrics are per-process and reset on restart.
- No password reset or MFA; admins create accounts with temporary passwords.
