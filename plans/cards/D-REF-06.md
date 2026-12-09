# D-REF-06 — Class D: approval Flow + UI decision (WP6)

ID: D-REF-06
Phase: REF
Title: Class D approval Flow + UI decision
Owner: agent
State: todo
Depends-On: D-REF-05
Evidence:
  - plans/evidence/d-ref-06/classd-proof.json
Labels: UNPROVEN

## Approach

`request.approval` via BindFlow (translator-built manifest) +
BindSignal + FlowWorker; one durable Wait; UI Approve/Reject
delivers the signal; resume persists request status. The Flow
is deterministic service-request logic — never the Agent loop.

## Acceptance

1. [ ] Flow durably waits for the user.
2. [ ] Approval resumes exactly once; rejection handled.
3. [ ] Duplicate/stale signals cause no double transition.
4. [ ] Flow state visible via UI result text.
