# D-REF-04 — Class B: acknowledge Job + fake Effect (WP4)

ID: D-REF-04
Phase: REF
Title: Class B acknowledge Job + fake Effect
Owner: agent
State: done
Depends-On: D-REF-03
Evidence:
  - plans/evidence/d-ref-04/classb-proof.json
  - plans/evidence/d-ref-04/classb-v1.log
Labels: PASS

## Approach

`request.acknowledge` Job via execb host + River worker + fx
driver; userland fake-notification capability adapter over a
configured HTTP endpoint (stub server in tests only).

## Acceptance

1. [x] Job executes its one fake Effect.
2. [x] Duplicate/retried delivery → one logical effect.
3. [x] No real provider delivery (negative test).

## Decision log

- Notify capability is a userland HTTP adapter (mom mailer
  shape); the stub honors EffectID per its declaration (both
  pinned behaviorally, not by reading code).
- One River client serves Start + execution (no split brain);
  workers start explicitly (tests) / at boot (serve).
- Execution-test assertions scope by request id: a running
  worker also picks up earlier tests' leftover jobs (real
  at-least-once behavior on the shared disposable DB).
- Redrive proof uses River's public JobRetry (no SQL pokes).
- notify-stub is local dev tooling (sidecar process), wired by
  URL with a loopback default; dead URLs fail closed.
