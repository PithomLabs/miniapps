# D-FLY-07 — Sprite lifecycle proof (WP7)

ID: D-FLY-07
Phase: FLY
Title: Warm/cold wake + task-leak audit
Owner: agent
State: done
Depends-On: D-FLY-06
Evidence:
  - plans/evidence/d-fly-07/lifecycle-proof.json
  - plans/evidence/d-fly-07/proof-lifecycle-20261210-051435.log
Labels: PROVEN

## Approach

Warm wake + conversation; idle observation via supported
interface; bounded cold attempt; Service auto-start after
cold boot; hold active during work, released after; audit
`GET /v1/tasks` for leaks. Honest `NOT-RUN` if cold is
unreachable in the window (never claim from a restart).

## Acceptance

1. [x] Warm wake succeeds with full callback loop.
2. [x] Cold wake succeeds or is explicit `NOT-RUN` + reason. (NOT-RUN: no cold boot in window — see proof.)
3. [x] No leaked tasks or permanent keepalives.
4. [x] Only documented controls used.
