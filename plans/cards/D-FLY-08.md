# D-FLY-08 — Hosted A–D + persistence + PR (WP8)

ID: D-FLY-08
Phase: FLY
Title: Hosted A-D, restart, evidence, PR
Owner: agent
State: todo
Depends-On: D-FLY-07
Evidence:
  - plans/evidence/d-fly-08/hosted-proof.json
Labels: UNPROVEN

## Approach

Hosted Class A–D battery; SSE resume; Machine restart (only
with no active runs) + Neon persistence; resource-count
audit; full local battery; evidence report with non-claims;
one PR, CI green, STOP unmerged. No P6.

## Acceptance

1. [ ] A–D pass on the hosted Machine.
2. [ ] State survives Machine restart.
3. [ ] P2–P5 green, v1 byte-identical, CI local-only.
4. [ ] PR review-ready, green, unmerged; resources running.
