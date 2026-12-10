#!/usr/bin/env bash
# demo.sh — POC demo lifecycle (D-REF-07).
# Usage: demo.sh up|test|down|fly
#
# up: start a disposable demo stack (Docker PG18 + notify-stub +
#   Core + UI), migrate + seed it, wait for health, print URLs.
#   Refuses when already up. State in .demo/ (record-owned, like
#   .dev/); secrets live in process env only (never on disk, never
#   in logs — no set -x anywhere near them).
# test: run the scripted local proof (check.py) against the running
#   demo. Refuses unless up.
# down: stop procs + remove ONLY the recorded container (prefix-
#   checked); clears state. Idempotent (already-down exits 0).
# fly: refuse with the hosted-leg OWNER ACTION (never provisions).
#
# Ports (env-overridable): UI 8181, Core 8182, notify-stub 18099.
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
ROOT="$(CDPATH= cd -- "$HERE/../.." && pwd)"
DEMODIR="$ROOT/.demo"
UPFILE="$DEMODIR/up"
NAMEFILE="$DEMODIR/pg.name"
BINDIR="$DEMODIR/bin"
MODELJSON="$HERE/model.json"
PGIMAGE="postgres@sha256:0115267ab5a509022df9319c77be365cef335adb71556c75f60f5360ee247e71"
PREFIX="miniapps-demo-pg18-"
UI_PORT="${DISTANCE_UI_PORT:-8181}"
CORE_PORT="${DISTANCE_CORE_PORT:-8182}"
NOTIFY_PORT="${DISTANCE_NOTIFY_PORT:-18099}"

die() { echo "demo: $*" >&2; exit "${2:-1}"; }
need_docker() { command -v docker >/dev/null 2>&1 || die "docker unavailable"; }
need_go() { command -v go >/dev/null 2>&1 || die "go unavailable"; }
randhex() { od -An -tx1 -N"$1" /dev/urandom 2>/dev/null | tr -d ' \n'; }

wait_url() { # url timeout_s
  deadline=$((SECONDS + $2))
  while [ "$SECONDS" -lt "$deadline" ]; do
    if curl -fsS --max-time 2 "$1" >/dev/null 2>&1; then return 0; fi
    sleep 1
  done
  return 1
}

up() {
  need_docker
  need_go
  command -v curl >/dev/null 2>&1 || die "curl unavailable"
  [ -f "$UPFILE" ] && die "already up (see $(cat "$UPFILE" 2>/dev/null)); demo:down first"
  orphans="$(docker ps --filter "label=miniapps.demo.managed=true" --format '{{.Names}}' 2>/dev/null || true)"
  [ -n "$orphans" ] && die "orphan demo container(s) without record: $orphans (remove manually; never auto-reaped)"
  rand="$(randhex 6)"; [ -n "$rand" ] || die "no entropy"
  name="${PREFIX}$$-${rand}"
  pw="$(randhex 18)"; [ -n "$pw" ] || die "no entropy"
  docker run -d --rm --name "$name" \
    --label miniapps.demo.managed=true \
    --label miniapps.demo.repo="$ROOT" \
    -e POSTGRES_PASSWORD="$pw" \
    -e POSTGRES_DB=demo -p '127.0.0.1::5432' "$PGIMAGE" >/dev/null \
    || die "container start failed"
  ok=0
  for _ in $(seq 1 60); do
    if docker exec "$name" pg_isready -U postgres >/dev/null 2>&1; then ok=1; break; fi
    sleep 1
  done
  [ "$ok" = 1 ] || { docker rm -f "$name" >/dev/null 2>&1; die "container never became ready"; }
  port="$(docker port "$name" 5432 | head -1 | sed 's/.*://')"
  [ -n "$port" ] || { docker rm -f "$name" >/dev/null 2>&1; die "no mapped port"; }
  ver="$(docker exec "$name" psql -U postgres -d demo -tAc 'SHOW server_version_num' 2>/dev/null | tr -d ' ')"
  case "$ver" in
    18*) ;;
    *) docker rm -f "$name" >/dev/null 2>&1; die "not PG18 (server_version_num=$ver)" ;;
  esac
  mkdir -p "$DEMODIR" "$BINDIR"
  printf '%s' "$name" >"$NAMEFILE"
  export DISTANCE_DATABASE_URL="postgres://postgres:$pw@127.0.0.1:$port/demo?sslmode=disable"
  (cd "$ROOT" && go build -o "$BINDIR/dbctl" ./distance/db/cmd/dbctl \
    && go build -o "$BINDIR/serve" ./distance/local/cmd/serve \
    && go build -o "$BINDIR/agent" ./distance/agent/cmd/agent \
    && go build -o "$BINDIR/notify-stub" ./distance/local/cmd/notify-stub) \
    || { docker rm -f "$name" >/dev/null 2>&1; die "build failed"; }
  "$BINDIR/dbctl" up >/dev/null || { docker rm -f "$name" >/dev/null 2>&1; die "migrate failed"; }
  "$BINDIR/dbctl" seed-demo >/dev/null || { docker rm -f "$name" >/dev/null 2>&1; die "demo seed failed"; }
  bootstrap="$(randhex 32)"; svc="$(randhex 32)"; sess="$(randhex 32)"
  [ -n "$bootstrap" ] && [ -n "$svc" ] && [ -n "$sess" ] || { docker rm -f "$name" >/dev/null 2>&1; die "no entropy"; }
  # nohup (not setsid): $! stays the real child pid for pidfiles,
  # output already redirected, immune to terminal hangup.
  nohup "$BINDIR/notify-stub" --port "$NOTIFY_PORT" >>"$DEMODIR/notify.log" 2>&1 < /dev/null &
  echo $! >"$DEMODIR/notify.pid"
  disown || true
  nohup env DISTANCE_DATABASE_URL="$DISTANCE_DATABASE_URL" DISTANCE_AGENT_BOOTSTRAP="$bootstrap" \
    DISTANCE_UI_SERVICE_TOKEN="$svc" DISTANCE_AGENT_BIN="$BINDIR/agent" \
    DISTANCE_AGENT_MODEL_SCRIPT="$MODELJSON" DISTANCE_DEMO_NOTIFY_URL="http://127.0.0.1:$NOTIFY_PORT" \
    "$BINDIR/serve" --role core --port "$CORE_PORT" >>"$DEMODIR/core.log" 2>&1 < /dev/null &
  echo $! >"$DEMODIR/core.pid"
  disown || true
  # UI env strips the DSN (DB-free by construction, like the drills).
  nohup env -u DISTANCE_DATABASE_URL DISTANCE_CORE_URL="http://127.0.0.1:$CORE_PORT" \
    DISTANCE_UI_SERVICE_TOKEN="$svc" DISTANCE_UI_SESSION_SECRET="$sess" \
    "$BINDIR/serve" --role ui --port "$UI_PORT" >>"$DEMODIR/ui.log" 2>&1 < /dev/null &
  echo $! >"$DEMODIR/ui.pid"
  disown || true
  wait_url "http://127.0.0.1:$NOTIFY_PORT/healthz" 20 || { echo "demo: notify-stub unhealthy (see $DEMODIR/notify.log)" >&2; return 1; }
  wait_url "http://127.0.0.1:$CORE_PORT/readyz" 30 || { echo "demo: core unhealthy (see $DEMODIR/core.log)" >&2; return 1; }
  wait_url "http://127.0.0.1:$UI_PORT/readyz" 30 || { echo "demo: ui unhealthy (see $DEMODIR/ui.log)" >&2; return 1; }
  printf 'ui=http://127.0.0.1:%s core=http://127.0.0.1:%s notify=http://127.0.0.1:%s container=%s' \
    "$UI_PORT" "$CORE_PORT" "$NOTIFY_PORT" "$name" >"$UPFILE"
  echo "demo: up ($name PG18, ui http://127.0.0.1:$UI_PORT)"
  echo "demo: next: task demo:test (proof) — or open the UI URL in a browser"
}

check() {
  [ -f "$UPFILE" ] || die "not up (run demo:up first)"
  command -v python3 >/dev/null 2>&1 || die "python3 unavailable"
  ui="$(sed 's/.*ui=\(http[^ ]*\).*/\1/' "$UPFILE")"
  core="$(sed 's/.*core=\(http[^ ]*\).*/\1/' "$UPFILE")"
  notify="$(sed 's/.*notify=\(http[^ ]*\).*/\1/' "$UPFILE")"
  [ -n "$ui" ] && [ -n "$core" ] && [ -n "$notify" ] || die "unreadable $UPFILE"
  exec python3 "$HERE/check.py" "$ui" "$core" "$notify"
}

down() {
  need_docker
  for p in notify core ui; do
    if [ -f "$DEMODIR/$p.pid" ]; then
      pid="$(cat "$DEMODIR/$p.pid")"
      if kill -0 "$pid" 2>/dev/null; then
        kill -TERM "$pid" 2>/dev/null || true
        for _ in $(seq 1 50); do kill -0 "$pid" 2>/dev/null || break; sleep 0.1; done
        kill -KILL "$pid" 2>/dev/null || true
        echo "demo: stopped $p ($pid)"
      fi
    fi
  done
  if [ -f "$NAMEFILE" ]; then
    name="$(cat "$NAMEFILE")"
    case "$name" in
      "$PREFIX"*) ;;
      *) die "refusing: record names foreign container ($name)" ;;
    esac
    if docker inspect "$name" >/dev/null 2>&1; then
      docker rm -f "$name" >/dev/null 2>&1 || die "remove failed: $name"
      echo "demo: down $name"
    else
      echo "demo: container already gone ($name); clearing record"
    fi
  else
    echo "demo: no container record (already down)"
  fi
  rm -rf "$DEMODIR"
  echo "demo: state cleared"
}

fly() {
  cat >&2 <<'EOF'
demo:fly is OWNER ACTION (frozen — never runs from an agent session).

The hosted leg needs, all owner-held:
  1. Fly access (flyctl authenticated; Sprite app provisioned).
  2. A Sprite-side agent listener (the P5 agent speaks Core HTTP;
     Sprite wake delivery to that listener is undeployed).
  3. Core wake bindings (Sprite URL + bearer — no placeholders exist).

Unblock: provision 1–3 from an owner terminal, then re-run with the
bindings exported. This command provisions nothing and spends nothing.
EOF
  exit 2
}

case "${1:-}" in
  up) up ;;
  test) check ;;
  down) down ;;
  fly) fly ;;
  *) echo "usage: demo.sh up|test|down|fly" >&2; exit 2 ;;
esac
