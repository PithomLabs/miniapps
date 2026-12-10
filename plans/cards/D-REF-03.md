# D-REF-03 — Class A: request.create/get + continuation (WP3)

ID: D-REF-03
Phase: REF
Title: Class A request ops + Job continuation
Owner: agent
State: done
Depends-On: D-REF-02
Evidence:
  - plans/evidence/d-ref-03/classa-proof.json
  - plans/evidence/d-ref-03/classa-v1.log
Labels: PASS

## Approach

New Role 2b package `distance/core/demo/`: `request.create`
Command (tx write + atomic Class B continuation) and
`request.get` Query via execa + ingress. Demo-domain migration
000019+. v3 schema via release migrator in setup; host Verifies
and refuses stale schema. Root go.mod gains sdk/runtime pins.

## Acceptance

1. [x] Create + readback via HTTP ingress.
2. [x] Tx integrity + tenant isolation.
3. [x] Command→Job continuation fires atomically.
4. [x] No provider calls inside Class A (negative test).

## Decision log

- Root go.mod pins sdk v0.1.3 + runtime v0.1.4 (+ root
  pseudo); zero replaces (WP0 proof holds for the real tree).
- Handler order is Start-before-insert (observers see
  all-or-nothing either way; this order makes the rollback
  injectable via duplicate PK — the atomicity proof).
- Start needs its own (principal, op:target, "start") grant on
  top of Command permission (found red, fixed, mom precedent).
- v3 schema is release-migrated (db.V3Migrate single source);
  `dbctl up` prepares all Core schemas; serve refuses stale v3
  with direction (boot gate proven by refusal drill).
- Ack Job binds in WP3 (handler shell lands early); capability
  binding + worker execution are WP4.
- UI relays demo calls to Core /v1/demo/* (service-bearer
  gated); demo IDs minted server-side.
