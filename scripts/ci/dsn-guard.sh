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
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
ROOT="$(CDPATH= cd -- "$HERE/../.." && pwd)"

AUDITED="mom_n_pop/estimator/persist/store.go mom-n-pop/host/main.go"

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
