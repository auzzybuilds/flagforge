# FlagForge

[![CI](https://github.com/auzzybuilds/flagforge/actions/workflows/ci.yml/badge.svg)](https://github.com/auzzybuilds/flagforge/actions/workflows/ci.yml)
![Go](https://img.shields.io/badge/Go-1.23-00ADD8?logo=go&logoColor=white)
![License](https://img.shields.io/badge/license-MIT-blue.svg)

**Feature flags, deterministic percentage rollouts and role-based access, with an audit trail for every change — in one Go binary with an embedded dashboard.**

FlagForge is a small, complete feature-flag service: a Go HTTP API, a JSON snapshot store, session and SDK-key authentication, admin/editor/viewer roles, server-sent events for live dashboard updates, Prometheus metrics, and a responsive vanilla-JS dashboard embedded in the binary. It has no external dependencies and runs locally with one command.

![FlagForge dashboard](docs/screenshot.png)

## What it does

- **Flags** with a name, description, enabled switch, 0–100% rollout, and per-user allow/deny overrides. Every change bumps a version and records who changed it.
- **Deterministic bucketing**: `FNV-1a(flagKey + ":" + userKey) % 10000 < rolloutPercent * 100`. The same flag and user always land in the same bucket, across restarts and across servers.
- **Evaluation API** for services, authenticated with revocable SDK keys (`Authorization: Bearer` or `X-API-Key`). Keys are shown once and stored only as a SHA-256 hash.
- **Roles**: admins manage users, SDK keys and flags; editors manage flags; viewers read flags and audit. Every endpoint enforces the matrix and returns 401 vs 403 correctly.
- **First-run setup**: when no users exist, `POST /api/setup` or the dashboard creates the first admin. No default password is shipped.
- **Audit log**: every state-changing action is stored with actor, action, target, details and timestamp.
- **Live updates**: mutations are pushed over SSE (`/api/events`); open dashboards refresh automatically and show a live indicator.
- **Operations**: `/healthz`, `/readyz`, `/metrics` (Prometheus text format), JSON request logs with request IDs, graceful shutdown, security headers, same-origin checks for cookie-authenticated writes, and a per-IP login rate limit.
- **Dashboard**: setup, sign-in, flags table with toggles and rollout bars, create/edit modal, team management, SDK keys, audit view, toasts, keyboard support (Esc closes modals), responsive down to mobile widths. No external fonts, scripts or CDNs.

## Quick start

Needs Go 1.23+. Docker is optional.

```bash
# 1. Run the server (creates ./data.json on first write)
go run ./cmd/flagforge serve --addr :8080 --data ./data.json

# 2. Open http://localhost:8080 and create the first admin account.
```

Or with Docker Compose:

```bash
docker compose up --build     # http://localhost:8080, data in the flagforge-data volume
```

Options (flags override environment variables):

| Flag | Environment | Default | Purpose |
| --- | --- | --- | --- |
| `--addr` | `FLAGFORGE_ADDR` | `:8080` | Listen address |
| `--data` | `FLAGFORGE_DATA` | `./data.json` | JSON snapshot path |
| `--secure-cookies` | `FLAGFORGE_SECURE_COOKIES` | `false` | Set `Secure` on the session cookie (enable behind HTTPS) |
| `--session-ttl` | — | `12h` | Session lifetime |

### Seed a demo workspace

With the server running on `127.0.0.1:8080`:

```bash
BASE=http://127.0.0.1:8080 ./scripts/demo.sh
```

The script creates five demo flags, an editor, a viewer and one SDK key, prints the key, and runs one evaluation. It uses only demo credentials (`demo@flagforge.local` / `demo-password-123`). See [docs/DEMO.md](docs/DEMO.md) for the manual curl flow and how `docs/screenshot.png` was captured.

### curl walkthrough

```bash
# First-run admin (cookie jar stores the HttpOnly session cookie)
curl -sS -c cookies.txt -X POST http://localhost:8080/api/setup \
  -H 'Content-Type: application/json' \
  -d '{"email":"demo@flagforge.local","name":"Auzzy Admin","password":"demo-password-123"}'

# Create a flag
curl -sS -b cookies.txt -X POST http://localhost:8080/api/flags \
  -H 'Content-Type: application/json' \
  -d '{"key":"checkout-redesign","name":"Checkout redesign","description":"New checkout flow","enabled":true,"rolloutPercent":35,"allow":["beta-tester"],"deny":["qa-bot"]}'

# Create an SDK key (the plaintext key is returned once)
curl -sS -b cookies.txt -X POST http://localhost:8080/api/keys \
  -H 'Content-Type: application/json' -d '{"name":"checkout-service"}'

# Evaluate the flag from a service
curl -sS -X POST http://localhost:8080/api/evaluate \
  -H "Authorization: Bearer $SDK_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"flagKey":"checkout-redesign","userKey":"user-42"}'
# {"flagKey":"checkout-redesign","userKey":"user-42","enabled":true,"reason":"rollout","rolloutPercent":35,"version":1}

# Stream live mutation events (session cookie required)
curl -sS -N -b cookies.txt http://localhost:8080/api/events
```

## Architecture

```mermaid
flowchart LR
    subgraph Client
        UI["Dashboard<br/>embedded HTML/CSS/JS"]
        SDK["Service / SDK<br/>Bearer or X-API-Key"]
    end

    subgraph Server["flagforge binary"]
        MW["Middleware<br/>request ID · JSON logs · security headers · panic recovery"]
        API["HTTP handlers<br/>auth · flags · users · keys · audit · evaluate"]
        AUTH["Auth<br/>PBKDF2-HMAC-SHA256 · hashed session tokens · hashed API keys"]
        EVAL["Eval<br/>deny → allow → disabled → FNV-1a bucket"]
        STORE["Store<br/>RWMutex · validate · audit"]
        SSE["SSE broker<br/>bounded subscribers"]
        MET["Metrics<br/>hand-written Prometheus text"]
    end

    SNAP[("data.json<br/>atomic temp+rename, 0600")]
    UI -->|"cookie session"| MW
    SDK -->|"API key"| MW
    MW --> API
    API --> AUTH
    API --> EVAL
    API --> STORE
    API --> SSE
    API --> MET
    STORE --> SNAP
    SSE -.->|"EventSource refresh"| UI
```

Evaluation precedence is deliberate and tested: an explicit **deny** override wins over an **allow** override, overrides apply even when the flag is disabled, a disabled flag denies everyone else, and only enabled flags evaluate the percentage rollout.

## API

Full request and response examples are in [docs/API.md](docs/API.md).

| Method | Path | Access | Purpose |
| --- | --- | --- | --- |
| `GET` | `/healthz`, `/readyz` | public | Liveness and readiness |
| `GET` | `/metrics` | public | Prometheus text metrics |
| `GET` | `/api/auth/state` | public | Setup flag and current session |
| `POST` | `/api/setup` | public (first run only) | Create the first admin |
| `POST` | `/api/auth/login` | public (rate limited) | Sign in, set session cookie |
| `POST` | `/api/auth/logout` | session | Clear session |
| `GET` | `/api/auth/me` | viewer+ | Current user |
| `GET` | `/api/flags` | viewer+ | List flags |
| `POST` | `/api/flags` | editor+ | Create a flag |
| `GET` | `/api/flags/{key}` | viewer+ | Get a flag |
| `PUT` | `/api/flags/{key}` | editor+ | Patch a flag |
| `DELETE` | `/api/flags/{key}` | editor+ | Delete a flag |
| `POST` | `/api/evaluate` | SDK key | Evaluate a flag for a user |
| `GET` | `/api/audit?limit=100` | viewer+ | Audit entries, newest first (max 500) |
| `GET` | `/api/events` | viewer+ | SSE stream of mutations |
| `GET`/`POST` | `/api/users` | admin | List / create users |
| `PATCH`/`DELETE` | `/api/users/{id}` | admin | Change role / remove user |
| `GET`/`POST` | `/api/keys` | admin | List / create SDK keys |
| `DELETE` | `/api/keys/{id}` | admin | Revoke an SDK key |

### Roles

| Capability | Admin | Editor | Viewer |
| --- | :---: | :---: | :---: |
| Read flags and audit log | yes | yes | yes |
| Create, edit, delete flags | yes | yes | no |
| Manage users | yes | no | no |
| Manage SDK keys | yes | no | no |

The last admin cannot be demoted or deleted, and users cannot delete their own account.

## Measured results

All numbers below were measured on 2026-12-18 on a Linux x86_64 cloud VM (2 vCPU, AMD Ryzen 7 3800X, Go 1.23.6) over loopback. A shared VM is a noisy environment, so treat them as indicative. Raw output and exact commands are in [docs/BENCHMARKS.md](docs/BENCHMARKS.md).

**Evaluation micro-benchmarks** (`go test -run '^$' -bench . -benchmem -count=3 ./internal/eval`):

| Benchmark | Result (3 runs) | Allocations |
| --- | --- | --- |
| `BenchmarkEvaluate` | 33.47–35.32 ns/op | 0 B/op, 0 allocs/op |
| `BenchmarkEvaluateParallel` | 46.95–51.43 ns/op | 2 B/op, 0 allocs/op |
| `BenchmarkBucket` | 25.28–29.02 ns/op | 0 B/op, 0 allocs/op |

**HTTP evaluation load** (`flagbench -workers 20 -duration 3s`, POST `/api/evaluate`, loopback):

| Metric | Result |
| --- | --- |
| Completed requests | 45,972 (45,972 OK, 0 errors) |
| Throughput | **15,321.0 req/s** |
| Latency p50 / p95 / p99 / max | 1.041 ms / 3.296 ms / 5.100 ms / 11.240 ms |

## Testing

```bash
go test -race -count=1 ./...     # 45 test functions across store, auth, eval and server
go vet ./...
gofmt -l .
```

The suite covers:

- **Store**: validation, conflicts, last-admin protection, session expiry, API keys, flag lifecycle, audit ordering and limit clamping, atomic persistence roundtrip, corrupt-file handling, concurrent access.
- **Auth**: PBKDF2-HMAC-SHA256 known vectors, hash/verify, malformed hashes, token and API-key generation.
- **Eval**: bucket determinism and range, override precedence, disabled and 0%/100% edges, distribution across 20,000 users per percentage (±1.5%), stability across repeats.
- **Server**: setup and login/logout, login rate limit (`Retry-After`), full RBAC matrix for anonymous/viewer/editor/admin, flag CRUD and validation, user and key lifecycle, evaluation via both header styles, SSE mutation events and disconnect cleanup, security headers, same-origin enforcement, request-size and content-type checks, metrics and JSON logs (including no-secret-in-logs checks), static assets and SPA fallback, persistence across restart, secure-cookie option, broker backpressure and subscriber cap.

CI runs `gofmt`, `go vet`, `go test -race -count=1 ./...`, `go build ./...`, plus a Docker build and container smoke test. See [.github/workflows/ci.yml](.github/workflows/ci.yml).

## Design notes and tradeoffs

- **JSON snapshot instead of a database.** One file, atomic temp+rename writes, mode `0600`, readable by humans. This makes the service a single static binary with zero setup, but the whole document is rewritten on every change and the service is single-node. At high write rates a database and per-flag row updates would be the next step; evaluation throughput is dominated by HTTP and hashing, not storage.
- **Hashed tokens everywhere.** Session cookies hold 32 random bytes and only their SHA-256 hash is stored; SDK keys are stored the same way and shown once. A leaked data file does not directly hand out sessions or keys.
- **PBKDF2 instead of bcrypt/scrypt/Argon2.** The standard library has no memory-hard KDF, and staying dependency-free was a goal. PBKDF2-HMAC-SHA256 at 210,000 iterations is acceptable for a small service, and the hash format is self-describing for future upgrades.
- **Fixed-window login limiter.** Simple, in-memory and per-IP; it resets on restart and does not coordinate across instances. Enough to blunt password guessing on a single node.
- **Deny-over-allow precedence.** Explicit denies are treated as kill switches, so putting a user in both lists denies them. This is documented and tested rather than left to chance.
- **SSE with bounded subscribers and non-blocking publish.** Slow clients drop events instead of blocking writes; the dashboard reloads state on the next event, so dropped events heal on the next change.
- **What I learned:** keeping the HTTP layer thin (validation and auth in middleware, evaluation in a pure package) made the RBAC matrix and determinism tests straightforward; and a tiny `r.Pattern` bug taught me to assert metric label shapes, not just total counts.

## Limitations

- Single node, fixed workspace (no multi-tenancy or projects).
- JSON snapshot storage; no WAL, no replication, no history of flag values beyond the audit log.
- Boolean flags with percentage rollout and user overrides; no scheduled changes, experiments or rule builder by user attributes.
- Rate limiting and metrics are per-process and in memory.
- No email invitations, password reset or MFA.

## Documentation

- [docs/API.md](docs/API.md) — endpoints, payloads, error codes and SSE events
- [docs/DESIGN.md](docs/DESIGN.md) — data model, auth, evaluation, concurrency, tradeoffs
- [docs/BENCHMARKS.md](docs/BENCHMARKS.md) — raw benchmark and load-test output
- [docs/DEMO.md](docs/DEMO.md) — reproducible demo and screenshot steps

## License

MIT — see [LICENSE](LICENSE).
