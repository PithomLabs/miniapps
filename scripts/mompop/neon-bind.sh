#!/usr/bin/env bash
# Ported from PithomLabs/miniapp-studio@08ccb9c scripts/mompop/neon-bind.sh (P1-later D-P1-08)
# estimator-only (k18 stays Studio-side)
# neon-bind.sh — one-time S5 credential handoff (owner terminal).
# Prompts once (hidden input) for a Neon DSN and stores it 0600.
# Usage: neon-bind.sh estimator [FILE]  (FORCE=1 to overwrite)
# Miniapps port: estimator target only. The k18 (Studio kernel T2) target
# stays Studio-side (task kernel:neon:bind); it was never lane-owned.
set -u
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
# shellcheck source=neon-lib.sh
. "$ROOT/scripts/mompop/neon-lib.sh"

TARGET="${1:?usage: neon-bind.sh estimator [FILE]}"
case "$TARGET" in
  estimator) DEFAULT="$HOME/.config/miniapp-studio/estimator-neon.dsn" ;;
  k18) neon_err "k18 lives Studio-side now (task kernel:neon:bind)"; exit 2 ;;
  *) neon_err "unknown target: $TARGET (want estimator)"; exit 2 ;;
esac
FILE="${2:-$DEFAULT}"
if [ -e "$FILE" ] && [ "${FORCE:-0}" != "1" ]; then
  neon_err "refusing to overwrite $FILE (FORCE=1 to replace)"
  exit 2
fi
[ -t 0 ] || { neon_err "no TTY: run interactively so the DSN is never in shell history"; exit 2; }
printf 'Paste the %s Neon DSN (hidden, one line): ' "$TARGET" >&2
IFS= read -rs DSN < /dev/tty || { neon_err "read failed"; exit 2; }
printf '\n' >&2
case "$DSN" in
  postgres://*|postgresql://*) ;;
  *) neon_err "refusing: not a postgres DSN (must start postgres://)"; exit 2 ;;
esac
case "$DSN" in
  *-pooler.*) neon_err "refusing: pooler endpoint (transaction pooling breaks K6 advisory locks); in the Neon dashboard connection dialog turn OFF pooled connection and paste the DIRECT endpoint DSN"; exit 2 ;;
esac
# Enforce verify-full (dev-bind parity): rewrite ONLY the query part
# via URL parsing (never string-surgery across userinfo).
command -v python3 >/dev/null 2>&1 || { neon_err "python3 missing (DSN normalize)"; exit 2; }
DSN="$(printf '%s' "$DSN" | python3 -c 'import sys,urllib.parse as u; p=u.urlsplit(sys.stdin.read().strip()); q=[(k,v) for k,v in u.parse_qsl(p.query) if k.lower()!="sslmode"]; q.append(("sslmode","verify-full")); print(u.urlunsplit((p.scheme,p.netloc,p.path,u.urlencode(q),p.fragment)))')" || { neon_err "DSN normalize failed"; exit 2; }
mkdir -p "$(dirname "$FILE")"
umask 077
printf '%s' "$DSN" >"$FILE"
chmod 600 "$FILE"
neon_describe_dsn "$DSN" >&2 || exit 1
printf 'stored: %s (0600)\n' "$FILE" >&2
