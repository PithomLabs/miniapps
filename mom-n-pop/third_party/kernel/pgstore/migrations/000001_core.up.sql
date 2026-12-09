-- Kernel v0 core store (WU-KLIB): append-only audit events +
-- idempotency claims. Tables are kernel_-prefixed so Miniapp domain
-- tables never collide. WU-KEFFECT extends this SAME adapter with
-- the journal/receipt tables — K5/K6/K8 share exactly one canonical
-- Miniapp-owned store (owner invariant); no second adapter.
CREATE TABLE IF NOT EXISTS kernel_audit_events (
  id        BIGSERIAL PRIMARY KEY,
  tenant    TEXT NOT NULL,
  actor     TEXT NOT NULL,
  action    TEXT NOT NULL,
  outcome   TEXT NOT NULL,
  details   JSONB NOT NULL DEFAULT '{}',
  at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT kernel_audit_events_fields CHECK (
    tenant <> '' AND actor <> '' AND action <> '' AND outcome <> '')
);
CREATE INDEX IF NOT EXISTS kernel_audit_tenant_idx
  ON kernel_audit_events (tenant, id);

CREATE TABLE IF NOT EXISTS kernel_idempotency (
  tenant     TEXT NOT NULL,
  namespace  TEXT NOT NULL,
  key        TEXT NOT NULL,
  completed  BOOLEAN NOT NULL DEFAULT false,
  failed     BOOLEAN NOT NULL DEFAULT false,
  result     BYTEA,
  err_text   TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, namespace, key),
  CONSTRAINT kernel_idempotency_not_both CHECK (NOT (completed AND failed))
);
