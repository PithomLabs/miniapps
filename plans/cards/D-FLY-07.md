# D-FLY-07 — Sprite lifecycle proof (WP7)

ID: D-FLY-07
Phase: FLY
Title: Warm/cold wake + task-leak audit
Owner: agent
State: todo
Depends-On: D-FLY-06
Evidence:
  - plans/evidence/d-fly-07/lifecycle-proof.json
Labels: UNPROVEN

## Approach

Warm wake + conversation; idle observation via supported
interface; bounded cold attempt; Service auto-start after
cold boot; hold active during work, released after; audit
`GET /v1/tasks` for leaks. Honest `NOT-RUN` if cold is
unreachable in the window (never claim from a restart).

## Acceptance

1. [ ] Warm wake succeeds with full callback loop.
2. [ ] Cold wake succeeds or is explicit `NOT-RUN` + reason.
3. [ ] No leaked tasks or permanent keepalives.
4. [ ] Only documented controls used.
