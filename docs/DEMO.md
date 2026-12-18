# Demo guide

The dashboard screenshot in the README (`docs/screenshot.png`) was captured from a real local run of FlagForge. This page lists the exact steps to reproduce the demo workspace and the capture.

## 1. Start a fresh server

Use a temporary data file so the demo stays separate from any real data:

```bash
go run ./cmd/flagforge serve --addr 127.0.0.1:8099 --data /tmp/flagforge-demo.json
```

## 2. Seed the workspace

In a second terminal:

```bash
BASE=http://127.0.0.1:8099 ./scripts/demo.sh
```

The script performs these requests with a cookie jar:

1. `POST /api/setup` — creates the admin `demo@flagforge.local` (password `demo-password-123`). This only works while the store has no users.
2. `POST /api/flags` × 5 — `checkout-redesign` (35%, allow `beta-tester`, deny `qa-bot`), `new-onboarding` (100%), `pricing-experiment` (50%, allow `vip-42`), `search-v2` (20%, deny `crawler`), and `dark-mode` (disabled, 75%).
3. `POST /api/users` × 2 — an editor and a viewer with demo passwords.
4. `POST /api/keys` — one key named `checkout-service`; the response contains the plaintext SDK key, which is printed once.
5. `POST /api/evaluate` — one sample evaluation for `checkout-redesign` and `user-42`.

All credentials above are demo values. The SDK key printed by the script is generated at runtime and is only valid for that local data file.

## 3. Open the dashboard

Go to <http://127.0.0.1:8099> and sign in with:

- Email: `demo@flagforge.local`
- Password: `demo-password-123`

The flags view shows the five flags, the enabled toggles, rollout bars and override badges. The "Live" pill turns green when the SSE stream is connected; changing a flag in another tab refreshes this one.

## 4. Reproduce the screenshot

The screenshot was taken with headless Chromium at 1440×900 after signing in and waiting for the first toast to clear:

1. Open `http://127.0.0.1:8099/`.
2. Fill `#auth-email` with `demo@flagforge.local` and `#auth-password` with `demo-password-123`.
3. Click `#auth-submit`, wait for `.sidebar`, wait about 5 seconds.
4. Capture the viewport as PNG.

The result is committed as `docs/screenshot.png` (1440×900, about 175 KB).

## 5. Run the load test against the demo

```bash
KEY='<sdK key printed by scripts/demo.sh>'
go run ./cmd/flagbench -url http://127.0.0.1:8099 -flag checkout-redesign -api-key "$KEY" -workers 20 -duration 3s
```

Exact recorded output is in [BENCHMARKS.md](BENCHMARKS.md).
