# D-REF-05 — Class C: import-samples Batch (WP5)

ID: D-REF-05
Phase: REF
Title: Class C import-samples Batch
Owner: agent
State: done
Depends-On: D-REF-04
Evidence:
  - plans/evidence/d-ref-05/classc-proof.json
  - plans/evidence/d-ref-05/classc-v1.log
Labels: PASS

## Approach

`request.import-samples` via BindBatch + BatchWorker; fixed
in-memory 3-record source with stable IDs through the
Source/Record contract; per-record progress + re-entry.

## Acceptance

1. [x] Three records processed with stable identities.
2. [x] Restart/re-entry duplicates nothing completed.
3. [x] Counts visible via UI result text.

## Decision log

- Item persistence uses the tracked sdk.Tx site (never
  handler-owned pools — the P4-rejected pattern).
- Source paginates 2+1 (proves the cursor contract, not just
  the happy path); cursor "v1:<offset>".
- Import runs namespace by UI-minted tag (fresh run per click,
  convergent rows); same-tag restarts converge to one run.
- Batch worker joins the demo River client (default queue);
  stores completed with Cursors + Lifecycle (BatchWorker
  requires them — found red, fixed).
- Crash-mid-batch relies on AP1-C engine evidence; POC pins
  re-entry + first-wins upserts + created_at immutability.
