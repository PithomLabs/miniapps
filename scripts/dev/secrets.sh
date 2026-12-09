#!/usr/bin/env bash
# secrets.sh — local dev secret store (D-P2-03).
# Usage: secrets.sh ensure
#
# Ensures .dev/operator.token + .dev/webhook.token exist (generated,
# 0600, gitignored). Never overwrites, never prints secret bytes
# (stdout carries paths + modes only). The DB DSN is owned by db.sh.
# OpenBao server integration: deferred to P9/P10 deployment topology
# (no OpenBao implementation exists anywhere in Studio; file store is
# the proven dev pattern). Rotation = delete the file + re-run.
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
ROOT="$(CDPATH= cd -- "$HERE/../.." && pwd)"
DEVDIR="$ROOT/.dev"

ensure_one() {
  f="$DEVDIR/$1"
  if [ -f "$f" ]; then
    echo "secrets: present $1"
    return 0
  fi
  mkdir -p "$DEVDIR"
  umask 077
  tmp="$(mktemp "$DEVDIR/.tok.XXXXXX")" || { echo "secrets: mktemp failed" >&2; return 1; }
  openssl rand -hex 32 >"$tmp" || { echo "secrets: no entropy" >&2; rm -f "$tmp"; return 1; }
  chmod 600 "$tmp" && mv "$tmp" "$f"
  echo "secrets: generated $1"
}

case "${1:-}" in
  ensure)
    command -v openssl >/dev/null 2>&1 || { echo "secrets: openssl required" >&2; exit 2; }
    ensure_one operator.token && ensure_one webhook.token
    ;;
  *) echo "usage: secrets.sh ensure" >&2; exit 2 ;;
esac
