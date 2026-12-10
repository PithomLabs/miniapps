#!/usr/bin/env bash
# dsn-guard.sh — every pool-construction site must be an audited file.
# Relocated from Studio policy/endpoint.go (P1-later D-P1-09): the two
# miniapps entries moved here with their justifications when the trees
# moved. Scans production Go (tests + third_party mirrors excluded —
# mirrors are upstream code, audited at source) for pgxpool.New and
# fails unless the site set is EXACTLY the audited set below (both
# directions: unknown sites fail; audited files that lose their site
# fail as stale).
#
# Audited sites (justifications carried from Studio policy/endpoint.go):
# - mom_n_pop/estimator/persist/store.go: Copy-B audited — Miniapp-owned
#   env DSN, never logged (E4 persist move; TestSecretHygiene in-suite).
# - mom-n-pop/host/main.go: AP1-A-03 audited — demo-host env DSN, static
#   DSN-path errors, exit-2 when absent (ap1-moma-v1.log).
# P2 additions (D-P2-02/04/07; audited at P2+P3 publication, PR #4):
# - distance/db/db.go: two short-lived pools (Migrate river step,
#   Status), defer-closed; caller-provided DSN only (dbctl: env else
#   0600 .dev/dsn, prints host only); statically wrapped errors; no
#   DSN bytes in logs (grep-verified).
# - distance/db/seed/seed.go: one short-lived pool, defer-closed;
#   same DSN sourcing and hygiene as db.go.
# - distance/local/server.go: one pool per role server, ping-verified,
#   closed on failure paths + serve-main defer; /healthz+/readyz
#   return static strings only; DSN from env else 0600 .dev/dsn.
# POC addition (D-REF-03, audited with the v3 schema step):
# - distance/db/cmd/dbctl/main.go: one short-lived pool for the v3
#   migrate step, defer-closed; caller-provided DSN only (env else
#   0600 .dev/dsn, prints host only); statically wrapped errors; no
#   DSN bytes in logs (grep-verified).
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
ROOT="$(CDPATH= cd -- "$HERE/../.." && pwd)"

AUDITED="mom_n_pop/estimator/persist/store.go mom-n-pop/host/main.go distance/db/db.go distance/db/seed/seed.go distance/local/server.go distance/db/cmd/dbctl/main.go"

found="$(cd "$ROOT" && grep -rln 'pgxpool\.New' --include='*.go' . 2>/dev/null \
  | grep -v '^\./\.git/' | grep -v '/third_party/' | grep -v '_test\.go$' \
  | sed 's|^\./||' | sort)"
fail=0
for f in $found; do
  case " $AUDITED " in
    *" $f "*) ;;
    *) echo "dsn-guard: unaudited pool site: $f"; fail=1 ;;
  esac
done
for f in $AUDITED; do
  echo "$found" | grep -qxF "$f" || { echo "dsn-guard: stale entry (no site): $f"; fail=1; }
done
[ "$fail" -eq 0 ] && echo "dsn-guard: PASS" || echo "dsn-guard: FAIL"
exit "$fail"
