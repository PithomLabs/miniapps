#!/usr/bin/env bash
# stop.sh — stop the Machine after proving no Agent run is active
# (D-FLY-04). Refuses when any Sprite task hold is live (the hold
# IS the activity signal — no Core credentials needed). Preserves
# the App, Sprite, database, secrets, and evidence. Reversible
# (`fly deploy` or machine start brings it back).
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
# shellcheck source=lib.sh
. "$HERE/lib.sh"

FLYBIN="$(fly_bin)" || exit 2
fly_deployed || { fly_err "not deployed (nothing to stop)"; exit 2; }

TASKS="$("$FLYBIN" sprites exec -o "$FLY_ORG" -s "$FLY_SPRITE" -- sprite-env curl /v1/tasks 2>/dev/null | tr -d '\r\n ' || true)"
case "$TASKS" in
  *'"tasks":[]'*|*'tasks": []'*|"") ;;
  *) fly_err "refusing: live Sprite holds: $TASKS (an Agent run is active)"; exit 2 ;;
esac
echo "fly:stop: no live holds; stopping machines" >&2
IDS="$("$FLYBIN" machine list -a "$FLY_APP" --json 2>/dev/null | python3 -c 'import json,sys; print(" ".join(m["id"] for m in json.load(sys.stdin) if m.get("state")=="started"))' 2>/dev/null || true)"
[ -n "$IDS" ] || { fly_err "no started machines (already stopped?)"; exit 2; }
for id in $IDS; do
  "$FLYBIN" machine stop "$id" -a "$FLY_APP" || { fly_err "stop failed: $id"; exit 2; }
  echo "fly:stop: stopped $id" >&2
done
echo "fly:stop: STOPPED (app, sprite, database, secrets, evidence preserved)" >&2
