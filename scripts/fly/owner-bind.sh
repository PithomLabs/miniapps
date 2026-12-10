#!/usr/bin/env bash
# owner-bind.sh — the ONE interactive owner credential step (D-FLY-04,
# lineage-gated per prompt9 F2).
# Prompts (hidden TTY) for the dedicated Neon test-branch DSN, validates
# it (postgres scheme, direct endpoint, verify-full), then PROVES branch
# lineage via the Neon control plane (endpoint->branch->parent chain +
# owner root-ID attestation) BEFORE importing any credential. PG18 and
# reachability gate as supplementary checks. Generates the 4 application
# tokens once, sets Fly secrets via stdin import, and stages the 0600
# Sprite config. Retry-safe: tokens generate once into staging (reused on
# retry — never regenerated under a live deploy); secrets import is an
# idempotent upsert; the bound marker lands last. Secrets never touch
# argv, logs, or evidence (names + digests only). Non-interactive use
# refuses (FLY_BIND_DSN / FLY_BIND_CHOICE / FLY_LINEAGE_ATTEST env exist
# ONLY for the automated test harness — see scripts/fly_test.go).
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
# shellcheck source=lib.sh
. "$HERE/lib.sh"

FLYBIN="$(fly_bin)" || exit 2
command -v python3 >/dev/null 2>&1 || { fly_err "python3 missing"; exit 2; }
command -v go >/dev/null 2>&1 || { fly_err "go toolchain missing (dbctl build)"; exit 2; }
"$HERE/preflight.sh" || { fly_err "preflight blocked (fix above, then re-run)"; exit 2; }

TMPD="$(mktemp -d "${TMPDIR:-/tmp}/flybind.XXXXXX")"
trap 'rm -rf "$TMPD"' EXIT INT TERM

# --- 1. DSN intake (hidden TTY, or test-harness env) ---
if [ -n "${FLY_BIND_DSN:-}" ]; then
  DSN="$FLY_BIND_DSN" # test harness only (never set by owners)
else
  [ -t 0 ] || { fly_err "no TTY: run interactively so the DSN never enters shell history"; exit 2; }
  printf 'Paste the dedicated Neon TEST-branch DSN (hidden, direct endpoint, one line): ' >&2
  IFS= read -rs DSN < /dev/tty || { fly_err "read failed"; exit 2; }
  printf '\n' >&2
fi
case "$DSN" in
  postgres://*|postgresql://*) ;;
  *) fly_err "refusing: not a postgres DSN"; exit 2 ;;
esac
case "$DSN" in
  *-pooler.*) fly_err "refusing: pooler endpoint (transaction pooling breaks K6 advisory locks); use the DIRECT endpoint"; exit 2 ;;
esac
HOST="$(printf '%s' "$DSN" | python3 -c 'import sys,urllib.parse as u; print(u.urlsplit(sys.stdin.read().strip()).hostname or "")')"
case "$HOST" in
  *.neon.tech) ;;
  *) fly_err "refusing: host $HOST is not a Neon branch endpoint (*.neon.tech)"; exit 2 ;;
esac
# TLS: any non-verify-full sslmode upgrades to verify-full
# (Studio-tested normalizeDSNFile rule: the dashboard default
# `require` still encrypts but skips hostname verification, so
# we strengthen it — never weaken). The live probe below then
# fails closed if verification cannot actually establish.
MODE="$(printf '%s' "$DSN" | python3 -c 'import sys,urllib.parse as u; print(dict(u.parse_qsl(u.urlsplit(sys.stdin.read().strip()).query)).get("sslmode",""))')"
if [ "$MODE" != "verify-full" ]; then
  DSN="$(printf '%s' "$DSN" | python3 -c 'import sys,urllib.parse as u; p=u.urlsplit(sys.stdin.read().strip()); q=[(k,v) for k,v in u.parse_qsl(p.query) if k.lower()!="sslmode"]; q.append(("sslmode","verify-full")); print(u.urlunsplit((p.scheme,p.netloc,p.path,u.urlencode(q),p.fragment)))')" || { fly_err "DSN normalize failed"; exit 2; }
  if [ -z "$MODE" ]; then
    echo "fly:owner-bind: sslmode set to verify-full" >&2
  else
    echo "fly:owner-bind: sslmode upgraded $MODE -> verify-full" >&2
  fi
fi

# --- 2. Authoritative lineage (gating; prompt9 F2) ---
# The Neon control plane proves endpoint->branch->parent-chain;
# the owner attests the exact root as the empty/synthetic-only
# source (root-ID attestation subsumes the old generic YES).
# Anything unproven stops here, before any credential is
# imported or any token is generated.
"$HERE/neon-lineage.sh" "$HOST" || exit 2

# --- 3. Supplementary content checks (NOT lineage proof) ---
# PG18 and reachability still gate (hard). Table count is
# printed for operator visibility only: contents — empty or
# not — say nothing about branch ancestry (prompt9: an emptied
# production-derived branch would pass a content check).
# FLY_BIND_DBCTL overrides the dbctl build for the automated
# harness (production always builds the real dbctl).
if [ -n "${FLY_BIND_DBCTL:-}" ]; then
  cp "$FLY_BIND_DBCTL" "$TMPD/dbctl" && chmod +x "$TMPD/dbctl" || { fly_err "dbctl override broken"; exit 2; }
else
  (cd "$FLY_ROOT" && go build -o "$TMPD/dbctl" ./distance/db/cmd/dbctl) || { fly_err "dbctl build failed"; exit 2; }
fi
(cd "$FLY_ROOT" && DISTANCE_DATABASE_URL="$DSN" "$TMPD/dbctl" probe >"$TMPD/probe.out" 2>"$TMPD/probe.err") || {
  fly_err "branch unreachable (probe failed; details withheld — DSN-adjacent)"
  exit 2
}
PG="$(sed -n 's/.* pg=\([^ ]*\).*/\1/p' "$TMPD/probe.out" | head -1)"
TABLES="$(sed -n 's/.* tables=\([^ ]*\).*/\1/p' "$TMPD/probe.out" | head -1)"
[ "$PG" = "18" ] || { fly_err "refusing: PG major $PG (18 required)"; exit 2; }
echo "fly:owner-bind: branch reachable, PG18, host ok ($TABLES tables — informational only)" >&2

# --- 4. App shell (secrets import needs it; no machines, no cost) ---
resolve_app() {
  # Returns 0 with FLY_APP set to the resolved name, or exits 2.
  if ! "$FLYBIN" apps list --json -o "$FLY_ORG" 2>/dev/null | python3 -c 'import json,sys; sys.exit(0 if any(a["Name"]=="'"$FLY_APP"'" for a in json.load(sys.stdin)) else 1)'; then
    "$FLYBIN" apps create "$FLY_APP" -o "$FLY_ORG" >/dev/null || { fly_err "app create failed"; exit 2; }
    echo "fly:owner-bind: app created: $FLY_APP" >&2
    return 0
  fi
  if fly_bound && [ "$(fly_state_get bound app)" = "$FLY_APP" ]; then
    echo "fly:owner-bind: app exists and is recorded ours (converge)" >&2
    return 0
  fi
  # Taken but unrecorded: converge only a provably empty shell,
  # and only with an explicit same-run choice (never silently).
  if ! app_is_empty "$FLYBIN" "$FLY_APP"; then
    fly_err "refusing: app $FLY_APP holds live state and is not recorded as ours (pick another name via FLY_APP_OVERRIDE)"
    exit 2
  fi
  local choice="${FLY_BIND_CHOICE:-}"
  if [ -z "$choice" ]; then
    [ -t 0 ] || { fly_err "app $FLY_APP exists unrecorded (empty shell) and no TTY is present to choose (set FLY_APP_OVERRIDE to rename)"; exit 2; }
    printf 'App %s exists but is EMPTY (no machines, secrets, releases, volumes, dedicated IPs).\n[a]dopt it, [n]ew name, [q]uit: ' "$FLY_APP" >&2
    IFS= read -r choice < /dev/tty || { fly_err "read failed"; exit 2; }
  fi
  case "$choice" in
    a|A|adopt)
      echo "fly:owner-bind: adopting empty shell: $FLY_APP" >&2
      return 0
      ;;
    n|N|new|rename)
      local new=""
      if [ -t 0 ]; then
        printf 'New app name (lowercase letters, digits, dashes): ' >&2
        IFS= read -r new < /dev/tty || { fly_err "read failed"; exit 2; }
      elif [ -n "${FLY_APP_OVERRIDE:-}" ]; then
        new="$FLY_APP_OVERRIDE"
      else
        fly_err "rename needs a TTY or FLY_APP_OVERRIDE"
        exit 2
      fi
      case "$new" in
        ""|*[!a-z0-9-]*|"-"*|*"-") fly_err "refusing: bad app name: $new"; exit 2 ;;
      esac
      if "$FLYBIN" apps list --json -o "$FLY_ORG" 2>/dev/null | python3 -c 'import json,sys; sys.exit(0 if any(a["Name"]=="'"$new"'" for a in json.load(sys.stdin)) else 1)'; then
        fly_err "refusing: $new is also taken"
        exit 2
      fi
      FLY_APP="$new"
      "$FLYBIN" apps create "$FLY_APP" -o "$FLY_ORG" >/dev/null || { fly_err "app create failed"; exit 2; }
      echo "fly:owner-bind: app created: $FLY_APP" >&2
      return 0
      ;;
    *) fly_err "aborted (nothing changed)"; exit 2 ;;
  esac
}
resolve_app

# --- 5. Tokens: generate once into 0600 staging, reuse on retry ---
mkdir -p "$FLY_DIR"
umask 077
STAGE="$FLY_DIR/tokens.json"
if [ -f "$STAGE" ]; then
  BOOT="$(python3 -c 'import json;print(json.load(open("'"$STAGE"'"))["agent_bootstrap"])')"
  WAKE="$(python3 -c 'import json;print(json.load(open("'"$STAGE"'"))["wake_bearer"])')"
  SVC="$(python3 -c 'import json;print(json.load(open("'"$STAGE"'"))["ui_service"])')"
  SESS="$(python3 -c 'import json;print(json.load(open("'"$STAGE"'"))["ui_session"])')"
  echo "fly:owner-bind: reusing staged tokens (never regenerated under retry)" >&2
else
  BOOT="$(od -An -tx1 -N32 /dev/urandom | tr -d ' \n')"
  WAKE="$(od -An -tx1 -N32 /dev/urandom | tr -d ' \n')"
  SVC="$(od -An -tx1 -N32 /dev/urandom | tr -d ' \n')"
  SESS="$(od -An -tx1 -N32 /dev/urandom | tr -d ' \n')"
  [ -n "$BOOT" ] && [ -n "$WAKE" ] && [ -n "$SVC" ] && [ -n "$SESS" ] || { fly_err "no entropy"; exit 2; }
  python3 -c 'import json,sys; json.dump({"agent_bootstrap":sys.argv[1],"wake_bearer":sys.argv[2],"ui_service":sys.argv[3],"ui_session":sys.argv[4]}, open(sys.argv[5],"w"))' \
    "$BOOT" "$WAKE" "$SVC" "$SESS" "$STAGE" || { fly_err "staging write failed"; exit 2; }
  chmod 600 "$STAGE"
  echo "fly:owner-bind: tokens generated into 0600 staging" >&2
fi

# --- 6. Fly secrets via stdin import (never argv) ---
{
  printf 'DISTANCE_DATABASE_URL=%s\n' "$DSN"
  printf 'DISTANCE_AGENT_BOOTSTRAP=%s\n' "$BOOT"
  printf 'DISTANCE_UI_SERVICE_TOKEN=%s\n' "$SVC"
  printf 'DISTANCE_UI_SESSION_SECRET=%s\n' "$SESS"
  printf 'DISTANCE_SPRITE_WAKE_TOKEN=%s\n' "$WAKE"
} | "$FLYBIN" secrets import -a "$FLY_APP" >/dev/null || {
  fly_err "fly secrets import failed (safe to retry — staging is stable)"
  exit 2
}
echo "fly:owner-bind: 5 secrets imported (names: $FLY_SECRETS_OWNER)" >&2

# --- 7. Bound marker (names + digests + host; values never) ---
{
  echo "ts=$(date -u +%FT%TZ)"
  echo "app=$FLY_APP"
  echo "sprite=$FLY_SPRITE"
  echo "region=$FLY_REGION"
  echo "host=$HOST"
  echo "pg=18"
  echo "lineage_root=$(python3 -c 'import json;print(json.load(open("'"$FLY_DIR/lineage.json"'")).get("approved_root",""))')"
  echo "lineage_verified=$(python3 -c 'import json;print(json.load(open("'"$FLY_DIR/lineage.json"'")).get("last_verified_at",""))')"
  for n in BOOT WAKE SVC SESS; do
    eval "v=\$$n"
    printf 'digest_%s=%s\n' "$(echo "$n" | tr 'A-Z' 'a-z')" "$(printf '%s' "$v" | sha256sum | cut -d' ' -f1)"
  done
  printf 'digest_dsn=%s\n' "$(printf '%s' "$DSN" | sha256sum | cut -d' ' -f1)"
} >"$FLY_DIR/bound"
chmod 600 "$FLY_DIR/bound"
echo "fly:owner-bind: BOUND ($FLY_APP; record: .fly/bound)" >&2
