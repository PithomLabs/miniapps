#!/usr/bin/env bash
# setup.sh — one guided path to a working local Distance stack (D-P2-06):
# prereqs -> dev DB -> secrets -> migrate -> seed -> fakes -> health.
# Idempotent: re-runs converge (each step skips or no-ops when satisfied).
# Fails closed with the exact failed step; never prints secret bytes
# (paths, versions, counts only). Serves no traffic (see dev:serve, D-P2-07).
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
ROOT="$(CDPATH= cd -- "$HERE/../.." && pwd)"
cd "$ROOT" || exit 1

step=0
ok() { step=$((step+1)); echo "setup[$step/7] ok: $1"; }
die() { echo "setup: FAILED at step $((step+1)): $1" >&2; exit 1; }

# 1. Prerequisites.
for c in go docker openssl python3 psql task; do
  command -v "$c" >/dev/null 2>&1 || die "missing prerequisite: $c"
done
ok "prereqs (go/docker/openssl/python3/psql/task present)"

# 2. Dev database (up unless already up). NOTE: no `grep -q` in a
# pipeline under pipefail (early-exit SIGPIPEs the producer and fails
# the test spuriously); the consuming grep below reads all input.
st="$(./scripts/dev/db.sh status 2>/dev/null)" || die "dev db status failed"
if printf '%s\n' "$st" | grep '^db: up ' >/dev/null; then
  ok "dev db already up (converged)"
else
  ./scripts/dev/db.sh up >/dev/null || die "dev db up failed"
  ok "dev db up"
fi

# 3. Secrets (generated once, kept after).
./scripts/dev/secrets.sh ensure >/dev/null || die "secrets ensure failed"
ok "secrets present (0600, gitignored)"

# 4-5. Migrate + seed (both idempotent).
go run ./distance/db/cmd/dbctl up >/dev/null || die "db migrate failed"
ok "migrations applied"
go run ./distance/db/cmd/dbctl seed >/dev/null || die "db seed failed"
ok "seed converged"

# 6. Fakes green (no network by construction).
go test ./distance/fakes/... -count=1 >/dev/null 2>&1 || die "fakes suite failed"
ok "fakes green"

# 7. Health: db:check gate.
go run ./distance/db/cmd/dbctl status || die "db check failed"
ok "health green (db current, river present, PG18)"
echo "setup: COMPLETE (serve/health endpoints land with D-P2-07 dev:serve)"
