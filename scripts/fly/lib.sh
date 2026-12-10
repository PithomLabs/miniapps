#!/usr/bin/env bash
# lib.sh — shared helpers for the fly:* operator surface (D-FLY-04).
# Sourced, never executed. Security rules: no `set -x` anywhere in
# this suite; secrets travel via files/stdin/TTY only, never argv;
# evidence pipelines scrub identity via fly_scrub; secret_scan
# fails closed on credential-shaped evidence.
# shellcheck disable=SC2034
FLY_LIB=1
FLY_ROOT="$(CDPATH= cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)"
# FLY_DIR_OVERRIDE isolates state for the automated harness
# (production always uses the repo .fly/).
FLY_DIR="${FLY_DIR_OVERRIDE:-$FLY_ROOT/.fly}"
FLY_ORG="personal"
# Names resolve: explicit override env wins, then the bound
# record (bind may rename on collision), then the default.
FLY_APP="${FLY_APP_OVERRIDE:-distance-ref-live}"
FLY_SPRITE="${FLY_SPRITE_OVERRIDE:-distance-ref-agent}"
if [ -f "$FLY_DIR/bound" ]; then
  _a="$(grep -E '^app=' "$FLY_DIR/bound" | head -1 | cut -d= -f2-)"
  _s="$(grep -E '^sprite=' "$FLY_DIR/bound" | head -1 | cut -d= -f2-)"
  [ -z "${FLY_APP_OVERRIDE:-}" ] && [ -n "$_a" ] && FLY_APP="$_a"
  [ -z "${FLY_SPRITE_OVERRIDE:-}" ] && [ -n "$_s" ] && FLY_SPRITE="$_s"
  unset _a _s
fi
FLY_REGION="iad"
# Remote agent dir on the sprite (binaries + model + wake config).
FLY_SPRITE_DIR="/home/sprite/ref/agent"

fly_err() { echo "fly: $*" >&2; }
fly_die() { fly_err "$@"; exit "${FLY_EXIT:-1}"; }
fly_need() { command -v "$1" >/dev/null 2>&1 || { fly_err "$1 unavailable"; return 1; }; }

# Resolve the Fly CLI (both spellings; explicit FLYBIN wins).
fly_bin() {
  if [ -n "${FLYBIN:-}" ]; then echo "$FLYBIN"; return 0; fi
  command -v fly >/dev/null 2>&1 && { echo fly; return 0; }
  command -v flyctl >/dev/null 2>&1 && { echo flyctl; return 0; }
  fly_err "no fly/flyctl on PATH"
  return 1
}

# Secret inventory (names only — values never leave their store).
# Set at owner-bind: DSN + 4 generated tokens. Set at deploy:
# SPRITE_WAKE_URL (needs the created sprite first).
FLY_SECRETS_OWNER="DISTANCE_DATABASE_URL DISTANCE_AGENT_BOOTSTRAP DISTANCE_UI_SERVICE_TOKEN DISTANCE_UI_SESSION_SECRET DISTANCE_SPRITE_WAKE_TOKEN"
FLY_SECRET_DEPLOY="DISTANCE_SPRITE_WAKE_URL"

# fly_scrub removes identity material from a stream (stdin ->
# stdout): the authenticated Fly identity + the account-specific
# Sprites handle. Patterns resolve at runtime; nothing is
# hardcoded (redaction order: no account identifiers in files).
fly_scrub() {
  local flybin ident handle expr="cat"
  flybin="$(fly_bin)" || { cat; return 0; }
  ident="$("$flybin" auth whoami 2>/dev/null | head -1 | tr -d '\r\n')"
  handle="${FLY_SCRUB_HANDLE:-}"
  if [ -z "$handle" ]; then
    # Best-effort: our own sprite's Organization field (the
    # account-specific handle the API echoes in objects).
    handle="$("$flybin" sprites info -s "$FLY_SPRITE" -o "$FLY_ORG" 2>/dev/null | awk '/^Organization:/ {print $2}' | tr -d '\r\n')"
  fi
  if [ -n "$ident" ]; then
    # Escape for sed (identity may contain . @ + -).
    local esc
    esc="$(printf '%s' "$ident" | sed -e 's/[]\/$*.^[]/\\&/g')"
    expr="$expr | sed -e 's/$esc/[identity-redacted]/g'"
  fi
  if [ -n "$handle" ]; then
    local esc2
    esc2="$(printf '%s' "$handle" | sed -e 's/[]\/$*.^[]/\\&/g')"
    expr="$expr | sed -e 's/$esc2/[handle-redacted]/g'"
  fi
  eval "$expr"
}

# scrub_staged removes staged secret VALUES from a stream
# (stdin -> stdout), replacing each with [redacted]. Values
# come from the 0600 staging file (never argv); replacement is
# exact fixed-string (python, no shell interpolation).
scrub_staged() {
  python3 -c '
import json, sys
try:
    staged = json.load(open(sys.argv[1]))
except Exception:
    sys.stdout.write(sys.stdin.read())
    sys.exit(0)
text = sys.stdin.read()
for v in staged.values():
    if isinstance(v, str) and len(v) >= 16:
        text = text.replace(v, "[redacted]")
sys.stdout.write(text)
' "$FLY_DIR/tokens.json"
}

# secret_scan fails when a file contains credential-shaped
# material (DSNs, bearer tokens, private keys). Evidence
# pipelines run this before writing versioned transcripts.
secret_scan() {
  local f="$1"
  # NOTE: the DSN alternative is assembled at runtime (split
  # literal) so this file itself holds no passworded-URI shape
  # for third-party scanners to flag.
  local dsn='postgres(ql)?'
  dsn="$dsn"'://[^[:space:]"'"'"']*:[^[:space:]"'"'"']*@'
  if grep -Eq "$dsn|-----BEGIN [A-Z ]*PRIVATE KEY-----|xox[bpas]-[A-Za-z0-9-]+|Bearer [A-Za-z0-9._~+/-]{16,}|\"wake_bearer\"|\"agent_bootstrap\"|DISTANCE_[A-Z_]*TOKEN=|DISTANCE_DATABASE_URL=post" "$f"; then
    fly_err "credential-shaped material in $f (refusing)"
    return 1
  fi
  return 0
}

# Bound-state helpers (.fly/ is gitignored, 0600 secrets).
fly_bound() { [ -f "$FLY_DIR/bound" ]; }
fly_deployed() { [ -f "$FLY_DIR/deployed" ]; }

# sprite_taken: true when the sprite name exists.
sprite_taken() {
  "$1" sprites list -o "$FLY_ORG" 2>/dev/null | grep -qx "$FLY_SPRITE"
}

# sprite_is_ours: true when the existing sprite provably holds
# OUR partial deploy (our service cmd + our model digest).
# Anything else is foreign — never adopt.
sprite_is_ours() {
  local flybin="$1" out remote locald
  out="$("$flybin" sprites exec -o "$FLY_ORG" -s "$FLY_SPRITE" -- sprite-env services get agent-wake 2>/dev/null)" || return 1
  printf '%s' "$out" | grep -q "$FLY_SPRITE_DIR/sprite-wake" || return 1
  remote="$("$flybin" sprites exec -o "$FLY_ORG" -s "$FLY_SPRITE" -- sha256sum "$FLY_SPRITE_DIR/model.json" 2>/dev/null | cut -d' ' -f1 | tr -d '\r\n ')"
  [ -n "$remote" ] || return 1
  locald="$(sha256sum "$FLY_ROOT/scripts/demo/model.json" 2>/dev/null | cut -d' ' -f1)"
  [ -n "$locald" ] || return 1
  [ "$remote" = "$locald" ]
}

# sprite_resolve sets SPRITE_ACTION=create|converge (or exits 2).
# Taken-but-foreign sprites refuse hard (rename via
# FLY_SPRITE_OVERRIDE). Taken-but-ours prompts adopt-or-rename
# (TTY, or FLY_DEPLOY_CHOICE for the harness).
sprite_resolve() {
  local flybin="$1"
  if ! sprite_taken "$flybin"; then
    SPRITE_ACTION=create
    return 0
  fi
  if fly_deployed && [ "$(fly_state_get deployed sprite)" = "$FLY_SPRITE" ]; then
    SPRITE_ACTION=converge
    return 0
  fi
  if ! sprite_is_ours "$flybin"; then
    fly_err "refusing: sprite $FLY_SPRITE is foreign (rename via FLY_SPRITE_OVERRIDE)"
    return 2
  fi
  local choice="${FLY_DEPLOY_CHOICE:-}"
  if [ -z "$choice" ]; then
    [ -t 0 ] || { fly_err "sprite $FLY_SPRITE holds our partial deploy but no TTY is present to choose (set FLY_DEPLOY_CHOICE=adopt, or FLY_SPRITE_OVERRIDE to rename)"; return 2; }
    printf 'Sprite %s holds OUR partial deploy (service + model digest match).\n[a]dopt it, [n]ew name, [q]uit: ' "$FLY_SPRITE" >&2
    IFS= read -r choice < /dev/tty || { fly_err "read failed"; return 2; }
  fi
  case "$choice" in
    a|A|adopt)
      SPRITE_ACTION=converge
      return 0
      ;;
    n|N|new|rename)
      local new=""
      if [ -t 0 ]; then
        printf 'New sprite name (lowercase letters, digits, dashes): ' >&2
        IFS= read -r new < /dev/tty || { fly_err "read failed"; return 2; }
      elif [ -n "${FLY_SPRITE_OVERRIDE:-}" ]; then
        new="$FLY_SPRITE_OVERRIDE"
      else
        fly_err "rename needs a TTY or FLY_SPRITE_OVERRIDE"
        return 2
      fi
      case "$new" in
        ""|*[!a-z0-9-]*|"-"*|*"-") fly_err "refusing: bad sprite name: $new"; return 2 ;;
      esac
      FLY_SPRITE="$new"
      if sprite_taken "$flybin"; then
        fly_err "refusing: $new is also taken"
        return 2
      fi
      SPRITE_ACTION=create
      return 0
      ;;
    *) fly_err "aborted (nothing changed)"; return 2 ;;
  esac
}

# app_is_empty: true when the app holds no state worth
# protecting (no machines, secrets, releases, volumes, or
# dedicated IPs). Read-only. Used to distinguish a fresh shell
# (safe to converge) from foreign state (never adopt).
app_is_empty() {
  local flybin="$1" app="$2" n
  n="$("$flybin" machine list -a "$app" --json 2>/dev/null | python3 -c 'import json,sys; print(len(json.load(sys.stdin)))' 2>/dev/null || echo '?')"
  [ "$n" = "0" ] || return 1
  n="$("$flybin" secrets list -a "$app" --json 2>/dev/null | python3 -c 'import json,sys; print(len(json.load(sys.stdin)))' 2>/dev/null || echo '?')"
  [ "$n" = "0" ] || return 1
  n="$("$flybin" releases -a "$app" --json 2>/dev/null | python3 -c 'import json,sys; d=json.load(sys.stdin); print(len(d) if isinstance(d,list) else 1)' 2>/dev/null || echo '?')"
  [ "$n" = "0" ] || return 1
  n="$("$flybin" volumes list -a "$app" --json 2>/dev/null | python3 -c 'import json,sys; print(len(json.load(sys.stdin)))' 2>/dev/null || echo '?')"
  [ "$n" = "0" ] || return 1
  # Dedicated IPs cost monthly; shared/none are free. (Match the
  # JSON Type field — the human table's docs line mentions the
  # word "dedicated" and must not trip this.)
  n="$("$flybin" ips list -a "$app" --json 2>/dev/null | python3 -c 'import json,sys; print(sum(1 for i in json.load(sys.stdin) if str(i.get("Type","")).lower()=="dedicated"))' 2>/dev/null || echo '?')"
  [ "$n" = "0" ] || return 1
  return 0
}
fly_state_get() { # file key (files: bound, deployed)
  [ -f "$FLY_DIR/$1" ] || return 1
  grep -E "^$2=" "$FLY_DIR/$1" | head -1 | cut -d= -f2-
}
