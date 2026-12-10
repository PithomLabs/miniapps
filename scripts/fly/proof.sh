#!/usr/bin/env bash
# proof.sh — hosted acceptance harness (D-FLY-04 shell; batteries
# land in WP6–WP8). Usage: proof.sh <battery> [evidence-dir].
# Resolves URLs from .fly/deployed, captures the battery
# transcript, scrubs identity, secret-scans the result, and
# refuses to write tainted evidence. Unknown batteries refuse.
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
# shellcheck source=lib.sh
. "$HERE/lib.sh"

BATTERY="${1:?usage: proof.sh <battery> [evidence-dir]}"
EVDIR="${2:-}"
fly_deployed || { fly_err "not deployed (run task fly:deploy first)"; exit 2; }
UI="$(fly_state_get deployed ui)" || { fly_err "deployed record lacks ui url"; exit 2; }
SPRITE_URL="$(fly_state_get deployed sprite_url)" || { fly_err "deployed record lacks sprite url"; exit 2; }

run_battery() {
  case "$BATTERY" in
    conversation) fly_err "battery conversation lands in WP6 (D-FLY-06)"; return 3 ;;
    lifecycle) fly_err "battery lifecycle lands in WP7 (D-FLY-07)"; return 3 ;;
    classes) fly_err "battery classes lands in WP8 (D-FLY-08)"; return 3 ;;
    *) fly_err "unknown battery: $BATTERY (want conversation|lifecycle|classes)"; return 2 ;;
  esac
}

if [ -z "$EVDIR" ]; then
  run_battery
  exit "$?"
fi
mkdir -p "$EVDIR"
TMPD="$(mktemp -d "${TMPDIR:-/tmp}/flyproof.XXXXXX")"
trap 'rm -rf "$TMPD"' EXIT INT TERM
if run_battery >"$TMPD/raw.log" 2>&1; then
  code=0
else
  code=$?
fi
if [ "$code" = 3 ]; then
  fly_err "battery not implemented (not a pass — see above)"
  exit 3
fi
fly_scrub <"$TMPD/raw.log" >"$TMPD/clean.log"
secret_scan "$TMPD/clean.log" || exit 2
STAMP="$(date -u +%Y%m%d-%H%M%S)"
cp "$TMPD/clean.log" "$EVDIR/proof-$BATTERY-$STAMP.log"
echo "fly:proof: $BATTERY exit=$code evidence=$EVDIR/proof-$BATTERY-$STAMP.log"
exit "$code"
