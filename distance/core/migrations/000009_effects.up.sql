-- Distance effects + inbox dedup (A-12, A-09/A-13). Effect status is
-- the A-12 closed set; idempotency keys are globally unique (K6 claim
-- keys). inbox_dedup maps (channel, event_id) -> conversation with a
-- composite primary key: duplicates converge by PK semantics.
-- No down file: lossy.
CREATE TABLE IF NOT EXISTS effects (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  conversation_id TEXT NOT NULL REFERENCES conversations(id),
  kind TEXT NOT NULL,
  idempotency_key TEXT NOT NULL UNIQUE,
  generation INT NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending'
    CHECK (status IN ('pending', 'authorized', 'executed', 'refused',
      'unknown', 'done', 'failed')),
  outcome_ref TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS effects_tenant_id_idx ON effects(tenant_id);
CREATE INDEX IF NOT EXISTS effects_conversation_id_idx ON effects(conversation_id);
CREATE INDEX IF NOT EXISTS effects_tenant_status_idx ON effects(tenant_id, status);

CREATE TABLE IF NOT EXISTS inbox_dedup (
  channel TEXT NOT NULL,
  event_id TEXT NOT NULL,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  conversation_id TEXT NOT NULL REFERENCES conversations(id),
  at TIMESTAMPTZ NOT NULL DEFAULT now(),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (channel, event_id)
);

CREATE INDEX IF NOT EXISTS inbox_dedup_tenant_id_idx ON inbox_dedup(tenant_id);
CREATE INDEX IF NOT EXISTS inbox_dedup_conversation_id_idx ON inbox_dedup(conversation_id);
