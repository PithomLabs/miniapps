# D-REF-04 — Class B: acknowledge Job + fake Effect (WP4)

ID: D-REF-04
Phase: REF
Title: Class B acknowledge Job + fake Effect
Owner: agent
State: todo
Depends-On: D-REF-03
Evidence:
  - plans/evidence/d-ref-04/classb-proof.json
Labels: UNPROVEN

## Approach

`request.acknowledge` Job via execb host + River worker + fx
driver; userland fake-notification capability adapter over a
configured HTTP endpoint (stub server in tests only).

## Acceptance

1. [ ] Job executes its one fake Effect.
2. [ ] Duplicate/retried delivery → one logical effect.
3. [ ] No real provider delivery (negative test).
