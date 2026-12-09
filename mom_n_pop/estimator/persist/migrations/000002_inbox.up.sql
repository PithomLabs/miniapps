-- Miniapp-owned schema v2: approvals inbox pointers. Each row points
-- at one t1 approval request for an estimate; the verdict ALWAYS
-- reads live from the approvals store (never cached here), so this
-- table can only list, never contradict, the decision truth.
CREATE TABLE IF NOT EXISTS approval_inbox (
  approval_id  TEXT PRIMARY KEY,
  tenant       TEXT NOT NULL,
  estimate_key TEXT NOT NULL,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS approval_inbox_tenant_idx
  ON approval_inbox (tenant, created_at DESC);
