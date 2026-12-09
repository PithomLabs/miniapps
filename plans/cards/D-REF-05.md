# D-REF-05 — Class C: import-samples Batch (WP5)

ID: D-REF-05
Phase: REF
Title: Class C import-samples Batch
Owner: agent
State: todo
Depends-On: D-REF-04
Evidence:
  - plans/evidence/d-ref-05/classc-proof.json
Labels: UNPROVEN

## Approach

`request.import-samples` via BindBatch + BatchWorker; fixed
in-memory 3-record source with stable IDs through the
Source/Record contract; per-record progress + re-entry.

## Acceptance

1. [ ] Three records processed with stable identities.
2. [ ] Restart/re-entry duplicates nothing completed.
3. [ ] Counts visible via UI result text.
