# API reference

Base URL: `http://localhost:8080` in local runs. Request and response bodies are JSON (`Content-Type: application/json`). Errors use:

```json
{"error": {"code": "validation_error", "message": "rolloutPercent must be between 0 and 100"}}
```

Common status codes: `400` validation error or bad JSON, `401` not signed in or invalid SDK key, `403` role/origin forbidden, `404` missing resource, `409` conflict (duplicate key/email, last admin, setup complete), `413` body over 1 MB, `415` non-JSON content type, `429` login rate limited.

## Public endpoints

### `GET /healthz`, `GET /readyz`

```json
{"status": "ok"}
{"status": "ready"}
```

### `GET /metrics`

Prometheus text format (`text/plain; version=0.0.4`). Includes:

- `http_requests_total{method, route, status}` — route is the ServeMux pattern without the method, e.g. `/api/flags/{key}`
- `flag_evaluations_total{enabled}` — evaluations by result
- `flags_total` — gauge
- `sse_subscribers` — gauge

### `GET /api/auth/state`

```json
{"setupRequired": false, "authenticated": true, "user": {"id": "usr_…", "email": "demo@flagforge.local", "name": "Auzzy Admin", "role": "admin", "createdAt": "2026-12-18T22:43:00Z"}}
```

When no user is signed in, only `setupRequired` and `authenticated: false` are returned.

## Authentication

### `POST /api/setup`

Creates the first admin account. Returns `409 setup_complete` once any user exists.

Request: `{"email": "...", "name": "...", "password": "..."}` (password at least 10 characters). Response `201`: public user object. Sets the session cookie.

### `POST /api/auth/login`

Request: `{"email": "...", "password": "..."}`. Response `200`: public user object, sets `ff_session` cookie (`HttpOnly`, `SameSite=Lax`, `Path=/`, `Secure` when configured). Failed logins return `401 invalid_credentials`. More than 10 attempts per IP per minute returns `429 rate_limited` with a `Retry-After` header.

### `POST /api/auth/logout`

Clears the session server-side and the cookie. Response `204`. Cross-origin requests with a valid session cookie are rejected with `403 bad_origin`.

### `GET /api/auth/me` (viewer+)

Returns the signed-in user's public object.

## Flags

All flag responses include `key`, `name`, `description`, `enabled`, `rolloutPercent`, `allow`, `deny`, `version`, `createdAt`, `updatedAt`, `updatedBy`.

### `GET /api/flags` (viewer+)

```json
{"flags": [{"key": "checkout-redesign", "enabled": true, "rolloutPercent": 35, "...": "..."}]}
```

### `POST /api/flags` (editor+)

```json
{"key": "checkout-redesign", "name": "Checkout redesign", "description": "New checkout flow", "enabled": true, "rolloutPercent": 35, "allow": ["beta-tester"], "deny": ["qa-bot"]}
```

- `key`: lowercase `[a-z0-9-_]`, 1–64 characters, unique
- `name`: required, up to 120 characters
- `rolloutPercent`: integer 0–100
- `allow` / `deny`: trimmed, de-duplicated, sorted user keys

Response `201`: the flag with `version: 1`. Duplicate key returns `409 flag_key_exists`. Records `flag.created` in the audit log and publishes an SSE event.

### `GET /api/flags/{key}` (viewer+)

Returns the flag or `404 flag_not_found`.

### `PUT /api/flags/{key}` (editor+)

Partial update; any subset of `name`, `description`, `enabled`, `rolloutPercent`, `allow`, `deny`. Fields not present are unchanged. Response `200`: the flag with `version` incremented and `updatedBy` set to the actor. Invalid patches leave the stored flag unchanged (covered by tests). Records `flag.updated` and publishes SSE `flag.updated`.

### `DELETE /api/flags/{key}` (editor+)

Response `204`. Records `flag.deleted` and publishes SSE `flag.deleted`.

## Evaluation

### `POST /api/evaluate` (SDK key)

Authentication: `Authorization: Bearer <key>` or `X-API-Key: <key>`. Session cookies are not accepted here. Missing key: `401 api_key_required`; unknown or revoked key: `401 invalid_api_key`.

Request:

```json
{"flagKey": "checkout-redesign", "userKey": "user-42"}
```

Response `200`:

```json
{"flagKey": "checkout-redesign", "userKey": "user-42", "enabled": true, "reason": "rollout", "rolloutPercent": 35, "version": 1}
```

`reason` is one of:

| Reason | Enabled | Meaning |
| --- | --- | --- |
| `override_deny` | false | `userKey` is in the flag's `deny` list (checked first) |
| `override_allow` | true | `userKey` is in the flag's `allow` list |
| `disabled` | false | Flag is disabled |
| `rollout` | true/false | `bucket(flagKey, userKey) < rolloutPercent * 100` |
| `not_found` | false | No flag with that key exists; `version` is omitted and `rolloutPercent` is 0 |

`bucket` is `fnv1a64(flagKey + ":" + userKey) % 10000`. Unknown flags return `200` with `reason: "not_found"` so SDKs can default safely. Each evaluation increments `flag_evaluations_total`.

## Users (admin only)

### `GET /api/users`

```json
{"users": [{"id": "usr_…", "email": "...", "name": "...", "role": "editor", "createdAt": "..."}]}
```

### `POST /api/users`

Request: `{"email": "...", "name": "...", "password": "(min 10 chars)", "role": "admin|editor|viewer"}`. Response `201`: public user. Duplicate email: `409 user_email_exists`.

### `PATCH /api/users/{id}`

Request: `{"role": "admin|editor|viewer"}`. Response `200`: updated public user. Demoting the last admin: `409 last_admin`.

### `DELETE /api/users/{id}`

Response `204`. Deletes the user and all their sessions. Deleting your own account: `409 self_delete`. Removing the last admin: `409 last_admin`.

All user mutations record audit entries and publish SSE events.

## SDK keys (admin only)

### `GET /api/keys`

Returns metadata only: `{"keys": [{"id": "key_…", "name": "checkout-service", "prefix": "ff_abc1234", "createdAt": "..."}]}`. Plaintext keys and hashes are never returned here.

### `POST /api/keys`

Request: `{"name": "checkout-service"}`. Response `201`:

```json
{"key": "ff_<random>", "apiKey": {"id": "key_…", "name": "checkout-service", "prefix": "ff_abcdefg", "createdAt": "..."}}
```

The plaintext `key` is shown only in this response; only its SHA-256 hash is stored.

### `DELETE /api/keys/{id}`

Response `204`; the key stops working immediately. Missing key: `404 key_not_found`.

## Audit (viewer+)

### `GET /api/audit?limit=100`

`limit` defaults to 100 and is clamped to 500. Entries are newest first:

```json
{"entries": [{"id": "aud_…", "at": "2026-12-18T22:43:00Z", "actor": "demo@flagforge.local", "action": "flag.created", "target": "checkout-redesign", "details": "enabled=true rollout=35%"}]}
```

Recorded actions: `system.setup`, `auth.login`, `flag.created`, `flag.updated`, `flag.deleted`, `user.created`, `user.updated`, `user.deleted`, `key.created`, `key.deleted`.

## Server-sent events (viewer+)

### `GET /api/events`

Requires a session cookie. Response headers: `Content-Type: text/event-stream`, `Cache-Control: no-cache`, `X-Accel-Buffering: no`. The server sends `: connected` immediately, a `: ping` comment every 15 seconds, and on each mutation a data line:

```text
data: {"type":"flag.updated","at":"2026-12-18T22:43:10Z","target":"checkout-redesign","actor":"demo@flagforge.local"}

```

Event types: `flag.created`, `flag.updated`, `flag.deleted`, `user.created`, `user.updated`, `user.deleted`, `key.created`, `key.deleted`. Subscribers are capped at 256; slow subscribers drop events instead of blocking publishers, and the dashboard reloads state on the next event. Disconnecting closes the subscription.

## Static assets

`GET /` serves the embedded dashboard (`index.html`, `app.js`, `styles.css`, `favicon.svg`). Unknown non-API paths return `index.html` for client-side navigation. Unknown `/api/...` paths return `404 {"error":{"code":"not_found", ...}}`.
