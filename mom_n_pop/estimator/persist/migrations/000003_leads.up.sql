-- Miniapp-owned schema v3: leads (slice A production store).
-- seq orders creation (IDs are opaque tenant-qualified strings).
CREATE TABLE IF NOT EXISTS leads (
  id      TEXT PRIMARY KEY,
  tenant  TEXT NOT NULL,
  name    TEXT NOT NULL,
  address TEXT NOT NULL DEFAULT '',
  phone   TEXT NOT NULL DEFAULT '',
  email   TEXT NOT NULL DEFAULT '',
  seq     BIGSERIAL NOT NULL
);
CREATE INDEX IF NOT EXISTS leads_tenant_idx ON leads (tenant, seq);
