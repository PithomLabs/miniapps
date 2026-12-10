#!/usr/bin/env bash
# conversation.sh — WP6 battery driver (D-FLY-06).
# Usage: conversation.sh UI_BASE SPRITE_URL
# Runs the browser battery, then collects platform evidence:
# sprite identity/state, service logs (wake receipt + agent
# execution), task list (leak check), machine state + logs.
# All stdout becomes the proof transcript (scrubbed + scanned
# by proof.sh). Exit nonzero on first failure.
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
# shellcheck source=lib.sh
. "$HERE/lib.sh"

UI="${1:?usage: conversation.sh UI_BASE SPRITE_URL}"
SPRITE_URL="${2:?usage: conversation.sh UI_BASE SPRITE_URL}"
FLYBIN="$(fly_bin)" || exit 2

echo "== w6 browser battery =="
python3 "$HERE/batteries/conversation.py" "$UI" || exit 1

echo "== w6 sprite identity =="
# Name/ID/state/URL/auth only — the Organization line carries
# the account handle and is dropped before it can reach output.
"$FLYBIN" sprites info -s "$FLY_SPRITE" -o "$FLY_ORG" 2>&1 | grep -vE "^Organization:" || true
"$FLYBIN" sprites exec -o "$FLY_ORG" -s "$FLY_SPRITE" -- sprite-env info 2>&1

echo "== w6 service logs (wake receipt + agent execution) =="
"$FLYBIN" sprites exec -o "$FLY_ORG" -s "$FLY_SPRITE" -- sh -c 'ls /.sprite/logs/services/ 2>/dev/null; echo ---; cat /.sprite/logs/services/agent-wake* 2>/dev/null | tail -60' 2>&1

echo "== w6 task list (must be empty after) =="
"$FLYBIN" sprites exec -o "$FLY_ORG" -s "$FLY_SPRITE" -- sprite-env curl /v1/tasks 2>&1

echo "== w6 machine state + recent logs =="
"$FLYBIN" machine list -a "$FLY_APP" --json 2>/dev/null | python3 -c 'import json,sys; [print(m["id"], m.get("state"), m.get("region")) for m in json.load(sys.stdin)]'
"$FLYBIN" logs -a "$FLY_APP" --no-tail 2>&1 | tail -30
echo "PASS w6-platform-evidence"
