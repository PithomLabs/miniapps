#!/usr/bin/env bash
# db.sh — Distance dev-database lifecycle (D-P2-01).
# Usage: db.sh up|down|status
#
# up: start a uniquely-named PG18 container, wait for readiness, assert
#   PG18, write .dev/dsn (0600) + .dev/pg.name. Refuses when already up.
# down: remove ONLY the recorded container (prefix-checked); removes records.
# status: report container + DSN-file + version state (read-only).
#
# Ownership: the .dev/pg.name RECORD owns the container (dev services
# outlive the creating task, so pid-ownership labels would read dead
# instantly — see D-P2-01; descriptive labels only, never managed=true).
# Orphans (container without record) are reported, never auto-reaped.
# No fixed names, no blind pre-remove, digest-pinned image, loopback only.
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
ROOT="$(CDPATH= cd -- "$HERE/../.." && pwd)"
DEVDIR="$ROOT/.dev"
NAMEFILE="$DEVDIR/pg.name"
DSNFILE="$DEVDIR/dsn"
# Canonical PG18 digest. Source of truth: Studio
# internal/testlifecycle.PostgresImage @ 08ccb9c (P1-later). Refresh
# deliberately (all copies at once) if Studio rotates it.
PGIMAGE="postgres@sha256:0115267ab5a509022df9319c77be365cef335adb71556c75f60f5360ee247e71"
PREFIX="distance-dev-pg18-"
PWBYTES=18

die() { echo "db: $*" >&2; exit "${2:-1}"; }
need_docker() { command -v docker >/dev/null 2>&1 || die "docker unavailable"; }

recorded_name() { [ -f "$NAMEFILE" ] && cat "$NAMEFILE" || true; }

up() {
  need_docker
  if [ -f "$NAMEFILE" ]; then
    cur="$(cat "$NAMEFILE")"
    if docker inspect "$cur" >/dev/null 2>&1; then
      die "already up ($cur); dev:down first"
    fi
    echo "db: stale record $cur (container gone); replacing" >&2
  fi
  rand="$(od -An -tx1 -N6 /dev/urandom 2>/dev/null | tr -d ' \n')"
  [ -n "$rand" ] || die "no entropy"
  name="${PREFIX}$$-${rand}"
  pw="$(od -An -tx1 -N"$PWBYTES" /dev/urandom 2>/dev/null | tr -d ' \n')"
  [ -n "$pw" ] || die "no entropy"
  docker run -d --rm --name "$name" \
    --label miniapps.distance.devdb=true \
    --label miniapps.distance.repo="$ROOT" \
    -e POSTGRES_PASSWORD="$pw" \
    -e POSTGRES_DB=distance_dev -p '127.0.0.1::5432' "$PGIMAGE" >/dev/null \
    || die "container start failed"
  ok=0
  for _ in $(seq 1 60); do
    if docker exec "$name" pg_isready -U postgres >/dev/null 2>&1; then ok=1; break; fi
    sleep 1
  done
  [ "$ok" = 1 ] || { docker rm -f "$name" >/dev/null 2>&1; die "container never became ready"; }
  port="$(docker port "$name" 5432 | head -1 | sed 's/.*://')"
  [ -n "$port" ] || { docker rm -f "$name" >/dev/null 2>&1; die "no mapped port"; }
  ver="$(docker exec "$name" psql -U postgres -d distance_dev -tAc 'SHOW server_version_num' 2>/dev/null | tr -d ' ')"
  case "$ver" in
    18*) ;;
    *) docker rm -f "$name" >/dev/null 2>&1; die "not PG18 (server_version_num=$ver)" ;;
  esac
  mkdir -p "$DEVDIR"
  umask 077
  tmp="$(mktemp "$DEVDIR/.dsn.XXXXXX")" || die "mktemp failed"
  printf 'postgres://postgres:%s@127.0.0.1:%s/distance_dev?sslmode=disable' "$pw" "$port" >"$tmp"
  chmod 600 "$tmp" && mv "$tmp" "$DSNFILE"
  printf '%s' "$name" >"$NAMEFILE"
  echo "db: up $name (PG18 $ver, 127.0.0.1:$port)"
}

down() {
  need_docker
  [ -f "$NAMEFILE" ] || die "not up (no $NAMEFILE)"
  name="$(cat "$NAMEFILE")"
  case "$name" in
    "$PREFIX"*) ;;
    *) die "refusing: record names foreign container ($name)"
      ;;
  esac
  if docker inspect "$name" >/dev/null 2>&1; then
    docker rm -f "$name" >/dev/null 2>&1 || die "remove failed: $name"
    echo "db: down $name"
  else
    echo "db: already gone ($name); clearing record"
  fi
  rm -f "$NAMEFILE" "$DSNFILE"
}

status() {
  # Read-only report: always exits 0 (callers grep the text).
  if ! command -v docker >/dev/null 2>&1; then
    echo "db: docker unavailable"
  fi
  if [ -f "$NAMEFILE" ]; then
    name="$(cat "$NAMEFILE")"
    if docker inspect "$name" >/dev/null 2>&1; then
      state="$(docker inspect -f '{{.State.Status}}' "$name" 2>/dev/null)"
      echo "db: up $name ($state)"
    else
      echo "db: record without container ($name) — dev:down to clear, then dev:up"
    fi
  else
    echo "db: down (no record)"
  fi
  if [ -f "$DSNFILE" ]; then
    mode="$(stat -c '%a' "$DSNFILE" 2>/dev/null || stat -f '%Lp' "$DSNFILE" 2>/dev/null)"
    echo "db: dsn file present (mode $mode)"
  else
    echo "db: no dsn file"
  fi
  orphans="$(docker ps -a --filter "label=miniapps.distance.devdb=true" --format '{{.Names}}' 2>/dev/null || true)"
  if [ -f "$NAMEFILE" ]; then
    orphans="$(printf '%s\n' "$orphans" | grep -v "^$(cat "$NAMEFILE")$" || true)"
  fi
  if [ -n "$orphans" ]; then
    echo "db: ORPHANS (container without record — manual removal only):"
    printf '%s\n' "$orphans" | sed 's/^/db:   docker rm -f /'
  fi
  return 0
}

case "${1:-}" in
  up) up ;;
  down) down ;;
  status) status ;;
  *) echo "usage: db.sh up|down|status" >&2; exit 2 ;;
esac
