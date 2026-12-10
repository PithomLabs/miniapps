# D-REF-06 — Class D: approval Flow + UI decision (WP6)

ID: D-REF-06
Phase: REF
Title: Class D approval Flow + UI decision
Owner: agent
State: done
Depends-On: D-REF-05
Evidence:
  - plans/evidence/d-ref-06/classd-proof.json
  - plans/evidence/d-ref-06/classd-v1.log
Labels: PASS

## Approach

`request.approval` via BindFlow (translator-built manifest) +
BindSignal + FlowWorker; one durable Wait; UI Approve/Reject
delivers the signal; resume persists request status. The Flow
is deterministic service-request logic — never the Agent loop.

## Acceptance

1. [x] Flow durably waits for the user.
2. [x] Approval resumes exactly once; rejection handled.
3. [x] Duplicate/stale signals cause no double transition.
4. [x] Flow state visible via UI result text.

## Decision log

- Raw BindSignal (one-shot) instead of BindApproval: the POC
  demonstrates Wait/signal/resume + Tx apply; governed
  approvals (subject revision, TxApproval) are the production
  path, named explicitly.
- Flow handler is straight-line by translator law (no value
  branches, base verbs only): decision mapping lives in the
  decide Command; tenant rides the durable input; the signal
  value IS the outcome string.
- Manifests translate from embedded handler source at host
  build (drift-impossible; loud on translator refusal).
- Fenced runner (flows/resumes/sweeps) + periodic sweep for
  stuck redrive; fence TTL sized to demo turns (10s) after a
  red round proved oversized TTLs amplify contention into
  minutes stuck.
- UI decide retries briefly (flow row races start); redelivery
  is safe (one-shot converges).
- v3/durable tables pinned in the schema inventory as
  optional-presence sets (isolated legs never see them; full
  integration always does) — fixes a latent WP3 full-suite gap.
- F-UPSTREAM-1: translator PureCalls dead entries for
  multi-segment paths (encoding/json unreachable) — reported,
  not fixed (Studio-owned); worked around via strings ops.
