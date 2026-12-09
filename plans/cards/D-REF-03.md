# D-REF-03 — Class A: request.create/get + continuation (WP3)

ID: D-REF-03
Phase: REF
Title: Class A request ops + Job continuation
Owner: agent
State: todo
Depends-On: D-REF-02
Evidence:
  - plans/evidence/d-ref-03/classa-proof.json
Labels: UNPROVEN

## Approach

New Role 2b package `distance/core/demo/`: `request.create`
Command (tx write + atomic Class B continuation) and
`request.get` Query via execa + ingress. Demo-domain migration
000019+. v3 schema via release migrator in setup; host Verifies
and refuses stale schema. Root go.mod gains sdk/runtime pins.

## Acceptance

1. [ ] Create + readback via HTTP ingress.
2. [ ] Tx integrity + tenant isolation.
3. [ ] Command→Job continuation fires atomically.
4. [ ] No provider calls inside Class A (negative test).
