#!/usr/bin/env bash
# Ported from PithomLabs/miniapp-studio@08ccb9c scripts/runtime/test-db.sh
# (P1-later D-P1-06/08; behavior identical, ROOT now miniapps repo)
# test-db.sh <module-dir> <dsn-env> [go-test-args...] — full `go test -race`
# for one Go module against disposable Docker PG18 (extra args appended
# verbatim, e.g. -run NAME). Spins an isolated container on a random
# loopback port, waits for readiness, exports the DSN env var for the
# child only, runs the suite, then reaps the container even on failure
# (trap = best-effort; owner labels below are the guarantee — a SIGKILL'd
# run reconciles at the next sweep). The password is a local-only
# disposable constant (never printed); production/Neon is never touched.
# Callers: task test:integration, task test:lifecycle, task mompop:host:test.
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
ROOT="$(CDPATH= cd -- "$HERE/../.." && pwd)"
MODDIR="${1:?usage: test-db.sh <module-dir> <dsn-env> [go-test-args...]}"
DSNENV="${2:?usage: test-db.sh <module-dir> <dsn-env> [go-test-args...]}"
shift 2 || true
# Lifecycle identity (contract §1): owner pid + /proc starttime
# (field 22, paren-aware: strip through the LAST ") ") + boot
# id. Unreadable facts degrade to "unknown" (keep-in-safe-mode).
STARTNS="$(sed 's/.*) //' "/proc/$$/stat" 2>/dev/null | awk '{print $20}')"
[ -n "$STARTNS" ] || STARTNS="unknown"
BOOT="$(cat /proc/sys/kernel/random/boot_id 2>/dev/null || echo unknown)"
RAND="$(od -An -tx1 -N3 /dev/urandom 2>/dev/null | tr -d ' \n')"
[ -n "$RAND" ] || RAND="norand"
NAME="ap1-pg18-$$-${RAND}"
PW="disposable-local-pw"
# Canonical PG18 digest (same identity as testlifecycle.PostgresImage;
# refresh deliberately, all copies at once — pinned equal by test).
PGIMAGE="postgres@sha256:0115267ab5a509022df9319c77be365cef335adb71556c75f60f5360ee247e71"

cleanup() { docker rm -f "$NAME" >/dev/null 2>&1 || true; }
trap cleanup EXIT

command -v docker >/dev/null 2>&1 || { echo "test-db: docker unavailable" >&2; exit 3; }
docker run -d --rm --name "$NAME" \
  --label studio.devtest.managed=true \
  --label "studio.devtest.pid=$$" \
  --label "studio.devtest.startns=$STARTNS" \
  --label "studio.devtest.boot=$BOOT" \
  --label studio.devtest.lane=runtime-sh \
  -e POSTGRES_PASSWORD="$PW" \
  -e POSTGRES_DB=testdb -p '127.0.0.1::5432' "$PGIMAGE" >/dev/null || {
  echo "test-db: container start failed" >&2; exit 1
}
for _ in $(seq 1 60); do
  if docker exec "$NAME" pg_isready -U postgres >/dev/null 2>&1; then break; fi
  sleep 1
done
docker exec "$NAME" pg_isready -U postgres >/dev/null 2>&1 || {
  echo "test-db: container never became ready" >&2; exit 1
}
PORT="$(docker port "$NAME" 5432 | head -1 | sed 's/.*://')"
[ -n "$PORT" ] || { echo "test-db: no mapped port" >&2; exit 1; }
export "$DSNENV"="postgres://postgres:$PW@127.0.0.1:$PORT/testdb?sslmode=disable"
# -p 1: test packages share the ONE disposable database by design
# (single DSN contract; per-test TRUNCATE assumes no interleave),
# so packages run serially. Deterministic ordering, no flakes.
(cd "$ROOT/$MODDIR" && go test -p 1 ./... -race -count=1 "$@")
