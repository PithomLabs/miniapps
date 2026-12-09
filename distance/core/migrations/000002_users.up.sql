-- Distance users (A-12 tenancy root completion): operator/human identities
-- scoped to tenants. Handles unique per tenant (login + audit anchor).
CREATE TABLE IF NOT EXISTS users (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  handle TEXT NOT NULL,
  role TEXT NOT NULL DEFAULT 'operator',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, handle)
);

CREATE INDEX IF NOT EXISTS users_tenant_id_idx ON users(tenant_id);
