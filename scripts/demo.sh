#!/usr/bin/env bash
# Seed a fresh FlagForge instance with demo flags, users and an SDK key.
# Usage: BASE=http://127.0.0.1:8099 ./scripts/demo.sh
set -euo pipefail

BASE="${BASE:-http://127.0.0.1:8099}"
EMAIL="${DEMO_EMAIL:-demo@flagforge.local}"
PASSWORD="${DEMO_PASSWORD:-demo-password-123}"
COOKIE_JAR="$(mktemp)"
trap 'rm -f "$COOKIE_JAR"' EXIT

echo "Seeding $BASE ..."
curl -fsS -c "$COOKIE_JAR" -X POST "$BASE/api/setup" \
  -H 'Content-Type: application/json' \
  -d "{\"email\":\"$EMAIL\",\"name\":\"Auzzy Admin\",\"password\":\"$PASSWORD\"}" >/dev/null

create_flag() {
  curl -fsS -b "$COOKIE_JAR" -X POST "$BASE/api/flags" \
    -H 'Content-Type: application/json' -d "$1" >/dev/null
}

create_flag '{"key":"checkout-redesign","name":"Checkout redesign","description":"Rolls out the new checkout flow to 35% of users.","enabled":true,"rolloutPercent":35,"allow":["beta-tester"],"deny":["qa-bot"]}'
create_flag '{"key":"new-onboarding","name":"New onboarding","description":"Guided setup checklist for every new workspace.","enabled":true,"rolloutPercent":100,"allow":[],"deny":[]}'
create_flag '{"key":"pricing-experiment","name":"Pricing experiment","description":"Annual plan layout test, limited to 50% of traffic.","enabled":true,"rolloutPercent":50,"allow":["vip-42"],"deny":[]}'
create_flag '{"key":"search-v2","name":"Search v2","description":"New search ranking behind a gradual rollout.","enabled":true,"rolloutPercent":20,"allow":[],"deny":["crawler"]}'
create_flag '{"key":"dark-mode","name":"Dark mode","description":"Paused while contrast issues are fixed.","enabled":false,"rolloutPercent":75,"allow":[],"deny":[]}'

curl -fsS -b "$COOKIE_JAR" -X POST "$BASE/api/users" \
  -H 'Content-Type: application/json' \
  -d '{"email":"editor@flagforge.local","name":"Sam Editor","password":"editor-password-123","role":"editor"}' >/dev/null
curl -fsS -b "$COOKIE_JAR" -X POST "$BASE/api/users" \
  -H 'Content-Type: application/json' \
  -d '{"email":"viewer@flagforge.local","name":"Riley Viewer","password":"viewer-password-123","role":"viewer"}' >/dev/null

KEY_RESPONSE="$(curl -fsS -b "$COOKIE_JAR" -X POST "$BASE/api/keys" \
  -H 'Content-Type: application/json' -d '{"name":"checkout-service"}')"
SDK_KEY="$(python3 -c 'import json,sys; print(json.loads(sys.argv[1])["key"])' "$KEY_RESPONSE")"

echo "SDK key (demo only): $SDK_KEY"
echo "Example evaluation:"
curl -fsS -X POST "$BASE/api/evaluate" \
  -H "Authorization: Bearer $SDK_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"flagKey":"checkout-redesign","userKey":"user-42"}'
echo
echo "Demo admin: $EMAIL / $PASSWORD"
