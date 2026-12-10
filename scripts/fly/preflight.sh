#!/usr/bin/env bash
# preflight.sh — read-only Fly/live readiness (D-FLY-04).
# Checks CLI version, login presence (never prints identity),
# org reachability, target-name availability, region catalog,
# repo state, and tool deps. Mutates nothing. Exit 0 = ready to
# bind; exit 2 = blocked (with the exact reason).
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
# shellcheck source=lib.sh
. "$HERE/lib.sh"

blocked=0
say() { echo "fly:preflight: $*"; }
block() { say "BLOCKED: $*"; blocked=2; }

command -v python3 >/dev/null 2>&1 || block "python3 missing"
command -v go >/dev/null 2>&1 || block "go toolchain missing (dbctl builds)"
command -v curl >/dev/null 2>&1 || block "curl missing"
FLYBIN="$(fly_bin)" || block "no fly/flyctl on PATH"
[ "$blocked" -ne 0 ] && exit "$blocked"

ver="$("$FLYBIN" version 2>/dev/null | head -1)"
say "cli: $ver"
# Sprites integration needs flyctl >= 0.5.20.
if ! "$FLYBIN" sprites --help >/dev/null 2>&1; then
  block "sprites subcommand missing (run: $FLYBIN version upgrade)"
fi
if "$FLYBIN" auth whoami >/dev/null 2>&1; then
  say "login: present (identity not shown)"
else
  block "no Fly login (run: $FLYBIN auth login)"
fi
[ "$blocked" -ne 0 ] && exit "$blocked"

# Org reachability (slugs only — the list may name identities).
orgs="$("$FLYBIN" orgs list --json 2>/dev/null | python3 -c 'import json,sys; d=json.load(sys.stdin); print(" ".join(sorted(d.keys() if isinstance(d,dict) else [o["Slug"] for o in d])))' 2>/dev/null || true)"
if [ -z "$orgs" ]; then
  block "cannot list orgs"
else
  say "orgs reachable"
  case " $orgs " in
    *" $FLY_ORG "*) say "target org ok: $FLY_ORG" ;;
    *) block "target org missing: $FLY_ORG (reachable: $orgs)" ;;
  esac
fi

# Target names must be free, or recorded as ours by a prior
# deploy (never adopt a foreign resource on a name match).
app_taken=0
"$FLYBIN" apps list --json -o "$FLY_ORG" 2>/dev/null | python3 -c 'import json,sys; sys.exit(0 if any(a["Name"]=="'"$FLY_APP"'" for a in json.load(sys.stdin)) else 1)' && app_taken=1
if [ "$app_taken" = 1 ]; then
  if fly_deployed && [ "$(fly_state_get deployed app)" = "$FLY_APP" ]; then
    say "app recorded ours: $FLY_APP (converge, not create)"
  elif app_is_empty "$FLYBIN" "$FLY_APP"; then
    say "app taken-but-empty: $FLY_APP (owner-bind will offer adopt-or-rename)"
  else
    block "app name taken with live state: $FLY_APP (refusing to adopt — pick another name)"
  fi
else
  say "app name free: $FLY_APP"
fi
sprite_taken=0
"$FLYBIN" sprites list -o "$FLY_ORG" 2>/dev/null | grep -qx "$FLY_SPRITE" && sprite_taken=1
if [ "$sprite_taken" = 1 ]; then
  if fly_deployed && [ "$(fly_state_get deployed sprite)" = "$FLY_SPRITE" ]; then
    say "sprite recorded ours: $FLY_SPRITE (converge, not create)"
  else
    block "sprite name taken: $FLY_SPRITE (refusing to adopt)"
  fi
else
  say "sprite name free: $FLY_SPRITE"
fi

# Region catalog contains the target.
if "$FLYBIN" platform regions 2>/dev/null | grep -q "$FLY_REGION"; then
  say "region ok: $FLY_REGION"
else
  block "region missing from catalog: $FLY_REGION"
fi

# Repo state (informational; deploy pins the SHA separately).
if git -C "$FLY_ROOT" rev-parse --git-dir >/dev/null 2>&1; then
  say "repo: $(git -C "$FLY_ROOT" rev-parse --short HEAD 2>/dev/null || echo '?') $(git -C "$FLY_ROOT" branch --show-current 2>/dev/null || echo '?')"
else
  say "repo: not a git checkout (evidence still records fly state)"
fi

if [ -f "$FLY_DIR/bound" ]; then say "binding: present (.fly/bound)"; else say "binding: absent (run task fly:owner-bind)"; fi
if [ -f "$FLY_DIR/deployed" ]; then say "deploy record: present"; else say "deploy record: absent"; fi

[ "$blocked" -ne 0 ] && exit "$blocked"
say "READY"
