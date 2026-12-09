#!/usr/bin/env bash
# Ported from PithomLabs/miniapp-studio@08ccb9c scripts/mompop/neon-probe.sh (P1-later D-P1-08)
# EVDIR adapted below
# neon-probe.sh — R4-PROBE export + independence leg (owner terminal).
# Re-exports the current tree, then probes the export against
# Miniapp-owned Neon; versioned transcript (probe JSON lands beside it).
set -u
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
# shellcheck source=neon-lib.sh
. "$ROOT/scripts/mompop/neon-lib.sh"

DSN_FILE="${ESTIMATOR_DSN_FILE:-$HOME/.config/miniapp-studio/estimator-neon.dsn}"
DSN="$(neon_read_dsn "$DSN_FILE")" || exit 2
DST="${ESTIMATOR_EXPORT_DST:-/tmp/mompop-s5}"
EVDIR="$ROOT/plans/evidence/mompop-neon"
mkdir -p "$EVDIR"
LOG="$(neon_next_log "$EVDIR" sb5-r4-probe)"
{
  echo "== R4-PROBE export + independence leg =="
  echo "date: $(date -u +%Y%m%dT%H%M%SZ)"
  neon_describe_dsn "$DSN"
  echo "export dst: $DST"
} >"$LOG"
"$ROOT/scripts/mompop/export.sh" "$DST" >>"$LOG" 2>&1 || { code=$?; echo "transcript: $LOG (export exit $code)"; exit "$code"; }
cd "$ROOT" || exit 1
ESTIMATOR_DATABASE_URL="$DSN" ESTIMATOR_DIR="$DST" ./scripts/mompop/indep-probe.sh >>"$LOG" 2>&1
code=$?
neon_leak_check "$LOG" "$DSN" || exit 4
echo "transcript: $LOG (exit $code)"
exit "$code"
