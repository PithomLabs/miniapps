#!/usr/bin/env bash
# Ported from PithomLabs/miniapp-studio@08ccb9c scripts/mompop/indep-probe.sh (P1-later D-P1-08)
# defaults + check-1 carve-out adapted below
# Independence battery probe: proves the estimator Miniapp stands
# alone — builds and serves with no Studio process, env, or imports.
# Owner-terminal (needs a Miniapp-owned Postgres DSN; loopback serve).
#
#   ESTIMATOR_DATABASE_URL=... task mompop:indep:probe
#   ESTIMATOR_DATABASE_URL=... ESTIMATOR_DIR=/tmp/mompop-export \
#     task mompop:indep:probe   # handoff proof against the export
#
# Evidence (statuses only — DSN/tokens never recorded):
#   plans/evidence/v0-impl/indep-probe-<ts>.json
set -u
REPOROOT="$(cd "$(dirname "$0")/../.." && pwd)"
ESTDIR="${ESTIMATOR_DIR:-$REPOROOT/mom_n_pop/estimator}"
cd "$ESTDIR" || exit 1

DSN="${ESTIMATOR_DATABASE_URL:?set ESTIMATOR_DATABASE_URL to a Miniapp-owned Postgres DSN}"
ADDR="${ESTIMATOR_ADDR:-127.0.0.1:18099}"
EVDIR="${ESTIMATOR_EVIDENCE_DIR:-$REPOROOT/plans/evidence/mompop-neon}"
TS="$(date -u +%Y%m%dT%H%M%SZ)"
OUT="$EVDIR/indep-probe-$TS.json"
TMP="$(mktemp -d)"
trap 'kill "$SRVPID" 2>/dev/null; rm -rf "$TMP"' EXIT

pass=0; fail=0
# shellcheck source=probe_emit.sh
. "$REPOROOT/scripts/mompop/probe_emit.sh"
check() { # name, result(0/1)
  if [ "$2" = 0 ]; then pass=$((pass+1)); else fail=$((fail+1)); fi
  probe_check "$1" "$2"
}

command -v go >/dev/null && command -v curl >/dev/null && command -v openssl >/dev/null && command -v python3 >/dev/null || { echo "need go + curl + openssl + python3"; exit 2; }
[ -n "${OPERATOR_TOKEN:-}" ] || OPERATOR_TOKEN="$(openssl rand -hex 16)"
[ -n "${WEBHOOK_TOKEN:-}" ] || WEBHOOK_TOKEN="$(openssl rand -hex 16)"
export OPERATOR_TOKEN WEBHOOK_TOKEN

# 1. Module-level independence: no Studio-ROOT package in the build
# closure. The drift-gated D2 mirrors (kernel/t1/sdk/runtime) are carved
# out — same rule as the in-tree boundary test. (Pre-G7 this check read
# bare "miniapp-studio/"; the G7 rename made kernel/t1 paths match, so
# the uncarved form fails on every post-G7 tree. Fixed at port time.)
if go list -deps . 2>/dev/null | grep "miniapp-studio/" | grep -vqE "miniapp-studio/(kernel|t1|sdk|runtime)(/|$)"; then
  check "go-deps-no-studio" 1
else
  check "go-deps-no-studio" 0
fi

# 2. Clean-env standalone build (only PATH+HOME survive: no Studio env).
if env -i PATH="$PATH" HOME="$HOME" go build -o "$TMP/estimator-pro" . 2>"$TMP/build.log"; then
  check "clean-env-build" 0
else
  check "clean-env-build" 1
  tail -5 "$TMP/build.log"
fi
BIN="$TMP/estimator-pro"

# 3. Serve with a clean env (no Studio vars can leak in), over HTTPS
# (self-signed loopback cert: session cookies are Secure and will
# not round-trip over plain HTTP — the probe tests the TLS path).
openssl req -x509 -newkey rsa:2048 -keyout "$TMP/key.pem" -out "$TMP/cert.pem" \
  -days 1 -nodes -subj "/CN=127.0.0.1" >/dev/null 2>&1
chmod 600 "$TMP/key.pem"
export ESTIMATOR_DATABASE_URL="$DSN" ESTIMATOR_RATECARD="config/ratecard.json"
export ESTIMATOR_TENANT="indep" ESTIMATOR_ADDR="$ADDR"
export ESTIMATOR_OPERATOR_TOKEN="$OPERATOR_TOKEN" ESTIMATOR_WEBHOOK_TOKEN="$WEBHOOK_TOKEN"
if [ ! -f "$ESTIMATOR_RATECARD" ]; then ESTIMATOR_RATECARD="config/ratecard.sample.json"; export ESTIMATOR_RATECARD; fi
export ESTIMATOR_RATECARD ESTIMATOR_TLS_CERT="$TMP/cert.pem" ESTIMATOR_TLS_KEY="$TMP/key.pem"
env -i PATH="$PATH" HOME="$HOME" \
  ESTIMATOR_DATABASE_URL="$DSN" ESTIMATOR_RATECARD="$ESTIMATOR_RATECARD" \
  ESTIMATOR_TENANT="indep" ESTIMATOR_ADDR="$ADDR" \
  ESTIMATOR_OPERATOR_TOKEN="$OPERATOR_TOKEN" ESTIMATOR_WEBHOOK_TOKEN="$WEBHOOK_TOKEN" \
  ESTIMATOR_TLS_CERT="$TMP/cert.pem" ESTIMATOR_TLS_KEY="$TMP/key.pem" \
  "$BIN" serve >"$TMP/serve.log" 2>&1 &
SRVPID=$!
# Bounded readiness (cold Neon compute + migrations observed >30s;
# Docker answers in ~1s). Aborts fast if the server process dies.
WAIT_OUT="$(probe_wait_serve "https://$ADDR/login" "$SRVPID" 150)"
WAIT_CODE=$?
echo "serve wait: $WAIT_OUT"
if [ "$WAIT_CODE" = 0 ]; then
  check "serve-clean-env-tls" 0
else
  check "serve-clean-env-tls" 1
  if kill -0 "$SRVPID" 2>/dev/null; then
    echo "serve process state: ALIVE (killed by trap on exit)"
  else
    wait "$SRVPID"; echo "serve process state: DEAD (exit $?)"
  fi
  echo "--- serve.log (tail 20) ---"
  tail -20 "$TMP/serve.log"
fi

BASE="https://$ADDR"
CJ="$TMP/cj"
code() { curl -sk -o /dev/null -w '%{http_code}' --max-time 5 "$@"; }

# 4. Login + six screens.
[ "$(curl -sk -c "$CJ" -o /dev/null -w '%{http_code}' --max-time 5 \
  --data 'tenant=indep&principal=op-1&token='"$OPERATOR_TOKEN" "$BASE/login")" = "303" ]
check "login" $?
for screen in leads estimates approvals imports receipts; do
  [ "$(code -b "$CJ" "$BASE/$screen")" = "200" ]
  check "screen-$screen" $?
done

# 5. UI create + webhook create (canonical-op legs through HTTPS).
[ "$(code -b "$CJ" --data 'name=Indep&phone=555-0' "$BASE/leads")" = "303" ]
check "ui-lead-create" $?
[ "$(curl -sk -o /dev/null -w '%{http_code}' --max-time 5 -H "Authorization: Bearer $WEBHOOK_TOKEN" \
  -H 'X-Tenant: indep' --data '{"Name":"Hook"}' "$BASE/webhook/lead")" = "201" ]
check "webhook-lead-create" $?

# 6. CLI legs through the same binary.
echo '{"address":"9 Probe Ln","type":"apartment","bedrooms":1}' >"$TMP/req.json"
ESTIMATOR_DATABASE_URL="$DSN" ESTIMATOR_RATECARD="$ESTIMATOR_RATECARD" \
  ESTIMATOR_TENANT="indep" "$BIN" price --request "$TMP/req.json" --key "indep-$TS" >"$TMP/price.json" 2>"$TMP/price.err"
check "cli-price" $?
ESTIMATOR_DATABASE_URL="$DSN" ESTIMATOR_TENANT="indep" \
  "$BIN" show --key "indep-$TS" >"$TMP/show.json" 2>/dev/null
check "cli-show" $?

mkdir -p "$EVDIR"
HEAD="$(git -C "$REPOROOT" rev-parse --short HEAD 2>/dev/null || echo unknown)"
probe_emit "$OUT" "$TS" "$HEAD" "$ESTDIR" || { echo "evidence emission failed"; exit 1; }
[ -s "$OUT" ] || { echo "evidence artifact missing: $OUT"; exit 1; }
echo "evidence: $OUT (pass=$pass fail=$fail)"
[ "$fail" = 0 ]
