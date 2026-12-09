# AP1-B1 NON-CLAIMS (binding scope boundary)

This document lists what the B1 narrow slice explicitly does NOT
claim. Each item names where it lands instead. If any behavior
here starts passing, either the slice grew (update this file +
evidence) or a test is asserting beyond scope (fix the test).

## Not in the slice

1. **Multi-site / multi-step Jobs.** One Effect site per Job. Step
   journaling, Load/Tx verbs, and re-entry drivers need SG-1
   markers (AP1-B). A second Effect site in one handler executes
   under a separate EffectID with NO cross-site atomicity — the
   slice neither supports nor forbids it; AP1-B defines it.
2. **Full Class B conformance.** §20.3 multi-site batteries,
   kill-between-sites, B triggers, redrive-uses-EffectID at
   scale — AP1-B with the SG-1 journal.
3. **Credential injection.** The Connection transport enforces
   path/header/body rules but injects NO credentials; caller
   credential headers are refused outright. Tenant-bound secret
   resolution is AP1-B scope. The B1 demo provider is
   unauthenticated by design.
4. **TTL/lease revocation linearization.** Only row-UPDATE
   revocation on the grant tables linearizes (proven). Lease
   expiry, external consoles, TTLs: defense-in-depth only,
   explicitly UNPROVEN (never claimed).
5. **Seeded K7 jitter.** Backoff is deterministic (jitter 0).
   Seeded jitter for thundering-herd protection is AP1-B.
6. **K7 numeric finality.** MaxAttempts 4, backoff 1s×2/30s cap,
   fx lease 5s, worker snooze 30s are PROVISIONAL engine values
   decided under B1 scope — effective immediately, flagged for
   owner visibility; production tuning may revise with evidence.
7. **Reconcile-driven multi-cycle recovery.** One reconcile per
   UNKNOWN per Execute; one reconcile-driven re-attempt max;
   further progress via redelivery. Deep reconcile loops are
   operator-driven (AP1-OP).
8. **Batch/Flow/operator surfaces.** No Item/Run dispatch, no
   signals/approvals/triggers, no Explain/Resolve/Redrive —
   AP1-C/D/OP respectively.
9. **Cross-principal execution merging.** Execution authority is
   the recorded first initiator; convergers' authority covers
   their own Start only. Other policies are AP1-B decisions.
10. **Adapter correctness.** The engine trusts `Classify` verdicts
    (documented, pinned by test). Adapter contract tests own
    classification soundness — the documented kernel residual:
    misclassification is the one thing the engine cannot detect.

## What the slice DOES claim (proof pointers)

- Single-effect Job execution over frozen DoEffect/K5–K8
  (ap1-b1-v1.log: confirm/replay/terminal/retryable).
- Per-attempt authorization with a defined linearization point
  (ap1-b1gate-proof: 6 authz legs incl. live-race interleavings).
- Denied→held (zero calls), restore→resume-same-EffectID.
- UNKNOWN→reconcile-or-hold, never blind resend.
- Uses/kind/declaration enforcement at bind + call time.
- Start→River→worker→provider exactly-once end to end.
