#!/usr/bin/env bash
# spec-guard.sh — the specbuild tool module is the ONLY production importer
# of miniapp-studio/spec in this repo. Relocated from Studio's
# TestV1ImporterAllowlist R1 row (P1-later D-P1-09): the file left Studio,
# so Studio dropped its entry and this repo enforces the disposition.
# Fails unless exactly mom_n_pop_specbuild/main.go imports spec (both
# directions: new importers fail; a specbuild that drops the import fails
# as stale). Tests + third_party mirrors excluded (Studio needle semantics).
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
ROOT="$(CDPATH= cd -- "$HERE/../.." && pwd)"

AUDITED="mom_n_pop_specbuild/main.go"
NEEDLE='miniapp-studio/spec"'

found="$(cd "$ROOT" && grep -rln -F "$NEEDLE" --include='*.go' . 2>/dev/null \
  | grep -v '^\./\.git/' | grep -v '/third_party/' | grep -v '_test\.go$' \
  | sed 's|^\./||' | sort)"
fail=0
for f in $found; do
  [ "$f" = "$AUDITED" ] || { echo "spec-guard: undispositioned spec importer: $f"; fail=1; }
done
echo "$found" | grep -qxF "$AUDITED" || { echo "spec-guard: stale entry (no import): $AUDITED"; fail=1; }
[ "$fail" -eq 0 ] && echo "spec-guard: PASS" || echo "spec-guard: FAIL"
exit "$fail"
