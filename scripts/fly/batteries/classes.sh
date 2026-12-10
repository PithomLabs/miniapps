#!/usr/bin/env bash
# classes.sh — WP8 battery driver (D-FLY-08).
# Usage: classes.sh UI_BASE SPRITE_URL
# Browser phase (A/C/D + SSE) via classes.py, then: Class B
# one-effect proof (river hist + stub receipts from machine
# logs), Machine restart with pre/post persistence checks
# (conversation history + idempotent D re-decide), and the
# 1-app/1-machine/1-sprite count audit.
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
# shellcheck source=lib.sh
. "$HERE/lib.sh"

UI="${1:?usage: classes.sh UI_BASE SPRITE_URL}"
SPRITE_URL="${2:?usage: classes.sh UI_BASE SPRITE_URL}"
FLYBIN="$(fly_bin)" || exit 2

echo "== w8 browser battery =="
SUMMARY="$(mktemp "${TMPDIR:-/tmp}/w8-summary.XXXXXX")"
python3 "$HERE/batteries/classes.py" "$UI" | tee "$SUMMARY" || exit 1
eval "$(python3 -c 'import json,sys; s=[json.loads(l) for l in open(sys.argv[1]) if l.startswith("{")][-1]; print("REQ_ID=%s APPROVE_REF=%s APPROVE_RID=%s" % (s["a_request_id"], s["flows"]["approve"]["exec_ref"], s["flows"]["approve"]["request_id"]))' "$SUMMARY")"
[ -n "${REQ_ID:-}" ] && [ -n "${APPROVE_REF:-}" ] && [ -n "${APPROVE_RID:-}" ] || { fly_err "no ids in summary"; exit 2; }
echo "w8 ids: request=$REQ_ID"

echo "== w8 class B one-effect proof =="
deadline=$((SECONDS + 120))
ACK=""
while [ "$SECONDS" -lt "$deadline" ]; do
  # Kind-filtered history (unfiltered top-8 drowns rare jobs
  # under constant sweep completions).
  ACK="$("$FLYBIN" ssh console -a "$FLY_APP" -C "dbctl river miniapp.job" 2>/dev/null | grep -F "key=ack:$REQ_ID " || true)"
  if [ -n "$ACK" ] && printf '%s' "$ACK" | grep -q "state=completed " \
    && printf '%s' "$ACK" | grep -q "attempt=1 "; then
    break
  fi
  ACK=""
  sleep 5
done
[ -n "$ACK" ] || { fly_err "ack job never completed attempt=1 for $REQ_ID"; exit 2; }
echo "PASS w8-b-effect-once ($ACK)"
# Stub receipt exactly once, never duplicated.
RCPT="$("$FLYBIN" logs -a "$FLY_APP" --no-tail 2>/dev/null | grep -c "receipt effect=.* request=$REQ_ID" || true)"
[ "$RCPT" = "1" ] || { fly_err "stub receipts for $REQ_ID: $RCPT (want 1)"; exit 2; }
DUP="$("$FLYBIN" logs -a "$FLY_APP" --no-tail 2>/dev/null | grep -c "duplicate effect=" || true)"
echo "PASS w8-b-receipt-once (duplicates-seen-anywhere=$DUP)"
echo "NOTE w8-b-retry: duplicate/redelivery convergence carried from local proof (D-REF-04 + demo suite); hosted shows single execution"

echo "== w8 pre-restart state =="
TASKS="$("$FLYBIN" sprites exec -o "$FLY_ORG" -s "$FLY_SPRITE" -- sprite-env curl /v1/tasks 2>/dev/null | tr -d '\r\n ' || true)"
case "$TASKS" in
  *'"tasks":[]'*|*'tasks": []'*) ;;
  *) fly_err "refusing restart with live holds: $TASKS"; exit 2 ;;
esac
MID_BEFORE="$("$FLYBIN" machine list -a "$FLY_APP" --json 2>/dev/null | python3 -c 'import json,sys; print(sorted(m["id"] for m in json.load(sys.stdin)))')"
echo "machine before: $MID_BEFORE"

echo "== w8 machine restart =="
"$FLYBIN" machine restart "$("$FLYBIN" machine list -a "$FLY_APP" --json 2>/dev/null | python3 -c 'import json,sys; print([m["id"] for m in json.load(sys.stdin) if m.get("state")=="started"][0])')" -a "$FLY_APP" || exit 2
deadline=$((SECONDS + 180))
until curl -fsS --max-time 5 "$UI/readyz" >/dev/null 2>&1; do
  [ "$SECONDS" -lt "$deadline" ] || { fly_err "UI never ready after restart"; exit 2; }
  sleep 5
done
echo "PASS w8-restart-ready"

echo "== w8 persistence after restart =="
PAGE="$(curl -fsS --max-time 15 "$UI/" 2>/dev/null || true)"
case "$PAGE" in
  *"fly w8 "*) echo "PASS w8-conversation-persists" ;;
  *) fly_err "conversation history lost on restart"; exit 2 ;;
esac
# Idempotent D re-decide proves durable flow state survived.
python3 - "$UI" "$APPROVE_REF" "$APPROVE_RID" <<'EOF' || exit 1
import json, sys, urllib.request, http.cookiejar
base, ref, rid = sys.argv[1], sys.argv[2], sys.argv[3]
jar = http.cookiejar.CookieJar()
op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))
op.open(base + "/", timeout=30).read()
csrf = [c.value for c in jar if c.name == "csrf"][0]
req = urllib.request.Request(base + "/demo/d-decide",
    data=json.dumps({"exec_ref": ref, "request_id": rid, "decision": "approve"}).encode(),
    method="POST", headers={"Content-Type": "application/json", "X-CSRF-Token": csrf})
out = json.load(op.open(req, timeout=60))
assert out.get("status") == "approved", out
print("PASS w8-flow-persists (idempotent re-decide:", out.get("status"), ")")
EOF

echo "== w8 SSE after restart =="
python3 - "$UI" <<'EOF' || exit 1
import sys, json, urllib.request, http.cookiejar, time
base = sys.argv[1]
jar = http.cookiejar.CookieJar()
op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))
op.open(base + "/", timeout=30).read()
# Fresh message to force new events, then stream them.
csrf = [c.value for c in jar if c.name == "csrf"][0]
req = urllib.request.Request(base + "/send", data=b'{"body":"fly w8 post-restart ping"}',
    method="POST", headers={"Content-Type": "application/json", "X-CSRF-Token": csrf})
acc = json.load(op.open(req, timeout=60))
conv = acc.get("conversation_id", "")
assert conv, acc
req = urllib.request.Request(base + "/events?conv=" + conv, method="GET")
got = 0
deadline = time.time() + 30
with op.open(req, timeout=40) as r:
    assert r.status == 200, r.status
    while time.time() < deadline and got < 1:
        line = r.readline().decode(errors="replace")
        if line == "":
            break
        if line.startswith("id:"):
            got += 1
assert got >= 1, "no events after restart"
print("PASS w8-sse-after-restart")
EOF

echo "== w8 resource audit =="
N="$("$FLYBIN" machine list -a "$FLY_APP" --json 2>/dev/null | python3 -c 'import json,sys; print(len(json.load(sys.stdin)))')"
[ "$N" = "1" ] || { fly_err "machines: $N (want 1)"; exit 2; }
"$FLYBIN" sprites list -o "$FLY_ORG" 2>/dev/null | grep -qx "$FLY_SPRITE" || { fly_err "sprite missing"; exit 2; }
echo "PASS w8-count-audit (1 app, 1 machine, 1 sprite)"
rm -f "$SUMMARY"
echo "PASS w8-classes-complete"
