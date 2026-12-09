-- AP1-B: step result markers (ADR-0018 SG-1). One row per
-- logical step (StepID): the business result committed ATOMICALLY
-- with the business write in the step's transaction. K6 claims
-- provide cross-worker fencing/ownership; THIS table provides the
-- execution-skipping truth (present ⇒ return recorded, never
-- re-execute). Miniapp-owned schema, engine-defined rules. The
-- executor NEVER deletes (retention is operator policy).
CREATE TABLE IF NOT EXISTS miniapp_step_markers (
  step_id    TEXT        NOT NULL PRIMARY KEY,
  tenant     TEXT        NOT NULL,
  operation  TEXT        NOT NULL,
  result     JSONB       NOT NULL,
  schema_id  TEXT        NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS miniapp_step_markers_op_idx
  ON miniapp_step_markers (tenant, operation);
