#!/bin/sh
# entrypoint.sh — boot the demo Machine (WP3): migrate, seed
# (idempotent), then supervise notify-stub + serve --all. Either
# child dying stops the other and fails loud (Fly restarts the
# Machine; exit code, never a half-dead box). No secrets printed
# (no set -x anywhere near the environment).
set -u
NOTIFY_PORT="${DISTANCE_NOTIFY_PORT:-18099}"

[ -n "${DISTANCE_DATABASE_URL:-}" ] || { echo "entrypoint: DISTANCE_DATABASE_URL required" >&2; exit 1; }

echo "entrypoint: migrate"
dbctl up || exit 1
echo "entrypoint: seed (idempotent)"
dbctl seed-demo || exit 1

notify-stub --port "$NOTIFY_PORT" &
STUB_PID=$!
serve --all &
SERVE_PID=$!

stop() {
  kill -TERM "$SERVE_PID" "$STUB_PID" 2>/dev/null
  wait 2>/dev/null
  exit 0
}
trap stop TERM INT

while :; do
  if ! kill -0 "$SERVE_PID" 2>/dev/null; then
    echo "entrypoint: serve exited; stopping stub" >&2
    kill -TERM "$STUB_PID" 2>/dev/null
    wait 2>/dev/null
    exit 1
  fi
  if ! kill -0 "$STUB_PID" 2>/dev/null; then
    echo "entrypoint: stub exited; stopping serve" >&2
    kill -TERM "$SERVE_PID" 2>/dev/null
    wait 2>/dev/null
    exit 1
  fi
  sleep 2
done
