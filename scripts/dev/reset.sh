#!/usr/bin/env bash
# reset.sh — scoped dev reset (D-P2-07): drop the dev database + state,
# then rebuild (up + migrate + seed). Prints the blast radius FIRST and
# requires a literal --yes (refuses otherwise). Scope is confined to
# the .dev/ record + its container; nothing else is touched.
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
ROOT="$(CDPATH= cd -- "$HERE/../.." && pwd)"
cd "$ROOT" || exit 1

echo "reset blast radius (dev scope only):"
echo "  - container: $(cat .dev/pg.name 2>/dev/null || echo '(none recorded)')"
echo "  - state dir: $ROOT/.dev/ (dsn + tokens; regenerated)"
echo "  - rebuild: dev:up + db:migrate + db:seed"
echo "  - never touched: any database outside .dev/, Neon, prod, other checkouts"
[ "${1:-}" = "--yes" ] || { echo "reset: pass -- --yes to confirm" >&2; exit 2; }

if out=$(./scripts/dev/db.sh down 2>&1); then
  :
elif printf '%s' "$out" | grep 'not up (no ' >/dev/null; then
  echo "reset: noting: $out"
else
  echo "reset: down failed ($out); continuing is unsafe" >&2
  exit 1
fi
rm -rf ./.dev
./scripts/dev/db.sh up || exit 1
./scripts/dev/secrets.sh ensure >/dev/null || exit 1
go run ./distance/db/cmd/dbctl up || exit 1
go run ./distance/db/cmd/dbctl seed || exit 1
go run ./distance/db/cmd/dbctl status || exit 1
echo "reset: COMPLETE"
