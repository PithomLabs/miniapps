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
FLY_APP="distance-ref-live"
FLY_SPRITE="distance-ref-agent"
FLY_REGION="iad"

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
  handle=""
  if [ -n "${FLY_SCRUB_HANDLE:-}" ]; then
    handle="$FLY_SCRUB_HANDLE"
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

# secret_scan fails when a file contains credential-shaped
# material (DSNs, bearer tokens, private keys). Evidence
# pipelines run this before writing versioned transcripts.
secret_scan() {
  local f="$1"
  if grep -Eq 'postgres(ql)?://[^[:space:]"'\'']*:[^[:space:]"'\'']*@|-----BEGIN [A-Z ]*PRIVATE KEY-----|xox[bpas]-[A-Za-z0-9-]+|Bearer [A-Za-z0-9._~+/-]{16,}|"wake_bearer"|"agent_bootstrap"|DISTANCE_[A-Z_]*TOKEN=|DISTANCE_DATABASE_URL=post' "$f"; then
    fly_err "credential-shaped material in $f (refusing)"
    return 1
  fi
  return 0
}

# Bound-state helpers (.fly/ is gitignored, 0600 secrets).
fly_bound() { [ -f "$FLY_DIR/bound" ]; }
fly_deployed() { [ -f "$FLY_DIR/deployed" ]; }
fly_state_get() { # file key (files: bound, deployed)
  [ -f "$FLY_DIR/$1" ] || return 1
  grep -E "^$2=" "$FLY_DIR/$1" | head -1 | cut -d= -f2-
}
