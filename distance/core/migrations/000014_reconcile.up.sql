-- P4 reconciliation records (D-P4-04): one row per UNKNOWN evaluation
-- attempt — the verbatim provider transcript plus the K6 evaluation.
-- Append-only audit trail; reconcile attempts count from here. Effects
-- and notifications both reconcile through this table (notifications
-- have no conversation link, so interaction_events cannot host them).
-- No down file: lossy.
CREATE TABLE IF NOT EXISTS reconcile_records (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  subject_type TEXT NOT NULL CHECK (subject_type IN ('effect', 'notification')),
  subject_id TEXT NOT NULL,
  provider TEXT NOT NULL,
  op_key TEXT NOT NULL,
  evidence_type TEXT NOT NULL,
  transcript TEXT NOT NULL,
  evaluation TEXT NOT NULL,
  -- K6 claim generation this evaluation authorizes (authorized-retry
  -- records only; 0 otherwise). Single-use binding: an adoption may
  -- execute only when the record names the generation adopted from.
  generation BIGINT NOT NULL DEFAULT 0,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS reconcile_records_tenant_id_idx ON reconcile_records(tenant_id);
CREATE INDEX IF NOT EXISTS reconcile_records_subject_idx ON reconcile_records(tenant_id, subject_type, subject_id, created_at);
