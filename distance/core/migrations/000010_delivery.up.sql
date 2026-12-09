-- Distance notifications + budget ledgers (A-12, A-13). Notification
-- status vocabulary is intentionally unconstrained (provider-driven).
-- Money in integer minor units (BIGINT); ledger `version` starts at 1
-- for the A-13 optimistic-concurrency debit. `window` is a reserved
-- word: the A-12 column name is kept, always double-quoted.
-- No down file: lossy.
CREATE TABLE IF NOT EXISTS notifications (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  dest TEXT NOT NULL,
  body_digest TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'queued',
  provider_ref TEXT NOT NULL DEFAULT '',
  attempts INT NOT NULL DEFAULT 0,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS notifications_tenant_id_idx ON notifications(tenant_id);
CREATE INDEX IF NOT EXISTS notifications_tenant_status_idx ON notifications(tenant_id, status);

CREATE TABLE IF NOT EXISTS budget_ledgers (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  scope_type TEXT NOT NULL CHECK (scope_type IN ('run', 'conversation', 'tenant')),
  scope_id TEXT NOT NULL,
  "window" TEXT NOT NULL DEFAULT '',
  spent_minor BIGINT NOT NULL DEFAULT 0,
  cap_minor BIGINT NOT NULL,
  version INT NOT NULL DEFAULT 1,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (scope_type, scope_id, "window"),
  CHECK (spent_minor >= 0),
  CHECK (cap_minor >= 0)
);

CREATE INDEX IF NOT EXISTS budget_ledgers_tenant_id_idx ON budget_ledgers(tenant_id);
