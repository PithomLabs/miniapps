#!/usr/bin/env bash
# Ported from PithomLabs/miniapp-studio@08ccb9c scripts/mompop/neon-test-db.sh (P1-later D-P1-08)
# paths adapted below
# neon-test-db.sh — R3-NEON estimator leg (owner terminal).
# DSN from file (ESTIMATOR_DSN_FILE, default ~/.config/.../estimator-neon.dsn);
# runs the Miniapp suites against Miniapp-owned Neon; versioned transcript.
set -u
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
# shellcheck source=neon-lib.sh
. "$ROOT/scripts/mompop/neon-lib.sh"

DSN_FILE="${ESTIMATOR_DSN_FILE:-$HOME/.config/miniapp-studio/estimator-neon.dsn}"
DSN="$(neon_read_dsn "$DSN_FILE")" || exit 2
EVDIR="$ROOT/plans/evidence/mompop-neon"
mkdir -p "$EVDIR"
LOG="$(neon_next_log "$EVDIR" sb5-r3-estimator)"
{
  echo "== R3-NEON estimator leg (miniapps home; Studio R3 box cites this transcript) =="
  echo "date: $(date -u +%Y%m%dT%H%M%SZ)"
  neon_describe_dsn "$DSN"
  echo "cmd: go test ./estimator/persist/ ./estimator/approval/ ./estimator/ -count=1 -v (in $ROOT/mom_n_pop)"
} >"$LOG"
cd "$ROOT/mom_n_pop" || exit 1
ESTIMATOR_TEST_DATABASE_URL="$DSN" go test ./estimator/persist/ ./estimator/approval/ ./estimator/ -count=1 -v >>"$LOG" 2>&1
code=$?
neon_leak_check "$LOG" "$DSN" || exit 4
echo "transcript: $LOG (exit $code)"
exit "$code"
