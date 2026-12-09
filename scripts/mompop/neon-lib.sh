#!/usr/bin/env bash
# Ported from PithomLabs/miniapp-studio@08ccb9c scripts/mompop/neon-lib.sh (P1-later D-P1-08)
# verbatim; Taskfile.yml root detection works in miniapps
# neon-lib.sh — shared helpers for S5 owner-terminal Neon legs.
# DSN bytes live in shell vars/files only; they are never echoed,
# and every transcript is leak-checked before it is kept.
# shellcheck disable=SC2034
NEON_LIB=1

neon_err() { printf 'neon: %s\n' "$*" >&2; }

neon_repo_root() {
  local d="$1"
  while [ "$d" != "/" ] && [ ! -f "$d/Taskfile.yml" ]; do d="$(dirname "$d")"; done
  [ -f "$d/Taskfile.yml" ] && printf '%s\n' "$d" || return 1
}

# neon_read_dsn FILE — print the DSN to stdout for capture ONLY.
# Callers must never echo it; assign to a var and keep it there.
neon_read_dsn() {
  [ -f "$1" ] || { neon_err "missing DSN file: $1"; return 1; }
  [ -s "$1" ] || { neon_err "empty DSN file: $1"; return 1; }
  cat "$1"
}

# neon_describe_dsn "$DSN" — metadata only (host + db, never auth).
neon_describe_dsn() {
  python3 - "$1" <<'EOF'
import sys, urllib.parse
try:
    u = urllib.parse.urlparse(sys.argv[1])
    print("host=%s db=%s" % (u.hostname or "?", (u.path or "/?").lstrip("/")))
except Exception as e:
    print("unparseable DSN: %s" % e); sys.exit(1)
EOF
}

# neon_next_log DIR STEM — next available DIR/STEM-vN.log (v1, v2, ...).
neon_next_log() {
  local n=1
  while [ -e "$1/$2-v$n.log" ]; do n=$((n+1)); done
  printf '%s/%s-v%s.log\n' "$1" "$2" "$n"
}

# neon_leak_check LOG "$DSN..." — refuse (delete + fail) on leak.
neon_leak_check() {
  local log="$1"; shift
  local s
  for s in "$@"; do
    [ -n "$s" ] || continue
    if grep -qF -- "$s" "$log"; then
      rm -f "$log"
      neon_err "secret-hygiene refusal: transcript would leak a DSN (nothing written)"
      return 4
    fi
  done
  return 0
}
