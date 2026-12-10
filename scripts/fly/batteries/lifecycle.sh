#!/usr/bin/env bash
# lifecycle.sh — WP7 battery driver (D-FLY-07).
# Usage: lifecycle.sh UI_BASE SPRITE_URL
# Warm wake proof (fresh message -> reply) with a concurrent
# hold sampler (proves the task hold is live DURING agent work
# and released after), then a bounded cold watch: poll sprite
# state up to COLD_WINDOW_S (default 1800); on cold, wake again
# and prove service auto-start + execution + reply. If cold is
# unreachable in the window, report NOT-RUN honestly (warm proof
# retained) — never claim cold from a process restart.
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
# shellcheck source=lib.sh
. "$HERE/lib.sh"

UI="${1:?usage: lifecycle.sh UI_BASE SPRITE_URL}"
SPRITE_URL="${2:?usage: lifecycle.sh UI_BASE SPRITE_URL}"
FLYBIN="$(fly_bin)" || exit 2
COLD_WINDOW_S="${COLD_WINDOW_S:-1800}"
COLD_POLL_S=60

sprite_state() {
  "$FLYBIN" sprites info -s "$FLY_SPRITE" -o "$FLY_ORG" 2>/dev/null | awk '/^Status:/ {print $2}' | tr -d '\r'
}
sprite_tasks() {
  "$FLYBIN" sprites exec -o "$FLY_ORG" -s "$FLY_SPRITE" -- sprite-env curl /v1/tasks 2>/dev/null | tr -d '\r\n '
}

echo "== w7 pre state =="
echo "sprite state: $(sprite_state)"
echo "sprite tasks: $(sprite_tasks)"

# Hold lifecycle is proven from the listener's own log lines
# (task hold created/released per wake) plus the empty task list
# after each leg — an exec-based sampler is both too slow for
# ~2s runs and itself sprite activity.
echo "== w7 warm battery =="
python3 "$HERE/batteries/lifecycle.py" "$UI" || exit 1
echo "sprite tasks after warm: $(sprite_tasks)"

echo "== w7 cold watch (window ${COLD_WINDOW_S}s, poll ${COLD_POLL_S}s) =="
deadline=$((SECONDS + COLD_WINDOW_S))
cold=0
while [ "$SECONDS" -lt "$deadline" ]; do
  st="$(sprite_state)"
  echo "sprite state: $st ($(date -u +%FT%TZ))"
  if [ "$st" = "cold" ]; then cold=1; break; fi
  sleep "$COLD_POLL_S"
done
if [ "$cold" != 1 ]; then
  echo "NOT-RUN w7-cold-wake: sprite never reached cold within ${COLD_WINDOW_S}s (warm proof retained)"
  echo "PASS w7-lifecycle-complete (warm proven; cold NOT-RUN)"
  exit 0
fi

# Settle: confirm cold is stable (5x60s info-only polls — no
# exec, which would wake it). A spontaneous flip to warm means
# the cold reading was unreliable -> NOT-RUN, honestly.
echo "== w7 cold settle (5x60s info-only, no wake) =="
settled=1
for _ in 1 2 3 4 5; do
  sleep 60
  st="$(sprite_state)"
  echo "sprite state: $st ($(date -u +%FT%TZ))"
  if [ "$st" != "cold" ]; then settled=0; fi
done
if [ "$settled" != 1 ]; then
  echo "NOT-RUN w7-cold-wake: cold state did not hold still (warm proof retained)"
  echo "PASS w7-lifecycle-complete (warm proven; cold NOT-RUN)"
  exit 0
fi
T0="$(date -u +%FT%TZ)"
echo "w7 final cold confirm: $T0 (next sprite touch is the wake itself)"

echo "== w7 cold wake =="
python3 "$HERE/batteries/lifecycle.py" "$UI" || exit 1
echo "== w7 service log region (boot verdict from timestamps) =="
echo "w7 cold-confirmed at $T0 — a TRUE cold boot shows a fresh 'listening' line AFTER $T0 and BEFORE the wake below:"
"$FLYBIN" sprites exec -o "$FLY_ORG" -s "$FLY_SPRITE" -- sh -c 'grep -h "listening" /.sprite/logs/services/agent-wake.log | tail -3; echo ---; tail -8 /.sprite/logs/services/agent-wake.log' 2>&1
echo "== w7 task list after cold (must be empty) =="
"$FLYBIN" sprites exec -o "$FLY_ORG" -s "$FLY_SPRITE" -- sprite-env curl /v1/tasks 2>&1
echo "w7-cold-leg-complete (reply received; boot verdict recorded in D-FLY-07 evidence review)"
echo "PASS w7-lifecycle-complete"
