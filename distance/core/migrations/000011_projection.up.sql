-- Distance Item projection + audit receipts (A-12, plan3 §3.4, A-11).
-- items_projection is the UI read-model ONLY: rebuilt from domain rows
-- by a tested projector (D-P3-05), never read back as truth. Bucket
-- vocabulary is intentionally unconstrained (owned by the projector
-- contract, not frozen in schema). audit_receipts rows are immutable
-- (`at` is the audit timestamp); tenant_id is nullable because
-- system-level receipts exist without a tenant. No down file: lossy.
CREATE TABLE IF NOT EXISTS items_projection (
  conversation_id TEXT PRIMARY KEY REFERENCES conversations(id),
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  bucket TEXT NOT NULL,
  title TEXT NOT NULL,
  subtitle TEXT NOT NULL DEFAULT '',
  receipt_refs JSONB NOT NULL DEFAULT '[]',
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS items_projection_tenant_id_idx ON items_projection(tenant_id);
CREATE INDEX IF NOT EXISTS items_projection_tenant_bucket_idx ON items_projection(tenant_id, bucket);

CREATE TABLE IF NOT EXISTS audit_receipts (
  id TEXT PRIMARY KEY,
  tenant_id TEXT REFERENCES tenants(id),
  kind TEXT NOT NULL CHECK (kind IN ('decision', 'refusal', 'effect', 'error')),
  mode TEXT NOT NULL CHECK (mode IN ('live', 'mock', 'scripted-double')),
  digests JSONB NOT NULL DEFAULT '{}',
  actor TEXT NOT NULL,
  at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS audit_receipts_tenant_id_idx ON audit_receipts(tenant_id);
CREATE INDEX IF NOT EXISTS audit_receipts_kind_idx ON audit_receipts(kind);
