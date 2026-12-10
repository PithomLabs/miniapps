#!/usr/bin/env bash
# destroy.sh — IRREVERSIBLE teardown (D-FLY-04). Destroys the
# Sprite and the Fly App after a typed confirmation, then shreds
# local secret staging. Evidence (committed transcripts) is NOT
# touched — the audit trail survives. Never runs automatically;
# no task depends on it.
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
# shellcheck source=lib.sh
. "$HERE/lib.sh"

FLYBIN="$(fly_bin)" || exit 2
[ -t 0 ] || { fly_err "no TTY: destroy requires interactive confirmation"; exit 2; }
printf 'DESTROY app %s + sprite %s + local secret staging.\nType the app name to confirm: ' "$FLY_APP" "$FLY_SPRITE" >&2
IFS= read -r CONF < /dev/tty || { fly_err "read failed"; exit 2; }
[ "$CONF" = "$FLY_APP" ] || { fly_err "confirmation mismatch (aborted, nothing destroyed)"; exit 2; }

"$FLYBIN" sprites destroy -o "$FLY_ORG" -s "$FLY_SPRITE" --yes >/dev/null 2>&1 || fly_err "sprite destroy failed (continuing)"
"$FLYBIN" apps destroy "$FLY_APP" -o "$FLY_ORG" --yes >/dev/null 2>&1 || { fly_err "app destroy failed"; exit 2; }
rm -f "$FLY_DIR/sprite.json" "$FLY_DIR/tokens.json" "$FLY_DIR/bound" "$FLY_DIR/deployed"
echo "fly:destroy: DESTROYED (evidence preserved; .fly state cleared)" >&2
