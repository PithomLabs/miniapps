#!/usr/bin/env bash
# doctor.sh — read-only local-stack preflight with redaction (D-P2-06).
# Exit 0 iff every check passes; prints causes, never secret bytes.
# Safe to run anytime; changes nothing.
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
ROOT="$(CDPATH= cd -- "$HERE/../.." && pwd)"
cd "$ROOT" || exit 1

fail=0
pass=0
check() { # name, 0/1
  if [ "$2" = 0 ]; then pass=$((pass+1)); echo "doctor: PASS $1"; else fail=$((fail+1)); echo "doctor: FAIL $1"; fi
}

# Toolchain (presence + versions; redaction: versions only).
tools_ok=0
for c in go docker openssl python3 psql task; do
  command -v "$c" >/dev/null 2>&1 || tools_ok=1
done
check "toolchain" "$tools_ok"
go version 2>/dev/null | head -n 1
docker info --format 'docker {{.ServerVersion}} OK' 2>/dev/null || echo "doctor: docker daemon unreachable"

# Endpoint files (presence + modes; never contents).
if [ -f .dev/dsn ]; then
  mode="$(stat -c '%a' .dev/dsn 2>/dev/null || stat -f '%Lp' .dev/dsn 2>/dev/null)"
  [ "$mode" = "600" ] && check "dsn-file" 0 || check "dsn-file" 1
else
  check "dsn-file" 1
fi
for f in .dev/operator.token .dev/webhook.token; do
  if [ -f "$f" ]; then
    mode="$(stat -c '%a' "$f" 2>/dev/null || stat -f '%Lp' "$f" 2>/dev/null)"
    [ "$mode" = "600" ] && check "secret-$(basename "$f")" 0 || check "secret-$(basename "$f")" 1
  else
    check "secret-$(basename "$f")" 1
  fi
done

# Database reachability + currency (read-only status gate).
if go run ./distance/db/cmd/dbctl status 2>/dev/null; then
  check "database" 0
else
  check "database" 1
fi

# Module hygiene (offline-safe, no network).
if test -z "$(gofmt -l distance/ 2>/dev/null)"; then check "gofmt" 0; else check "gofmt" 1; fi

echo "doctor: $pass passed, $fail failed"
[ "$fail" -eq 0 ]
