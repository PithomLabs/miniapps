#!/usr/bin/env bash
# status.sh — read-only resource state (D-FLY-04). Prints app,
# machine, sprite, health, secret NAMES, versions, and config
# metadata. Never prints secret values or account identity
# (output passes through fly_scrub before display).
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
# shellcheck source=lib.sh
. "$HERE/lib.sh"

FLYBIN="$(fly_bin)" || exit 2
{
  echo "== app: $FLY_APP (org: $FLY_ORG) =="
  "$FLYBIN" status -a "$FLY_APP" 2>&1 || echo "(app missing)"
  echo "== machines =="
  "$FLYBIN" machine list -a "$FLY_APP" --json 2>/dev/null | python3 -c 'import json,sys; [print(m["id"], m.get("state","?"), m.get("region","?"), (m.get("config",{}) or {}).get("size","?")) for m in json.load(sys.stdin)]' 2>/dev/null || echo "(none)"
  echo "== checks =="
  "$FLYBIN" checks list -a "$FLY_APP" 2>&1 | head -8 || true
  echo "== secrets (names only) =="
  "$FLYBIN" secrets list -a "$FLY_APP" -o "$FLY_ORG" --json 2>/dev/null | python3 -c 'import json,sys; print(" ".join(sorted(s["Name"] for s in json.load(sys.stdin))))' 2>/dev/null || echo "(none)"
  echo "== sprite: $FLY_SPRITE =="
  "$FLYBIN" sprites info -s "$FLY_SPRITE" -o "$FLY_ORG" 2>&1 || echo "(sprite missing)"
  echo "== local state =="
  if fly_bound; then grep -E '^(ts|app|sprite|region|host|pg)=' "$FLY_DIR/bound"; else echo "(not bound)"; fi
  if fly_deployed; then grep -E '^(ts|app|sprite|sprite_url|ui|region|goarch)=' "$FLY_DIR/deployed"; else echo "(not deployed)"; fi
} 2>&1 | fly_scrub
