-- Miniapp-owned schema v1 (estimator-pro). This database belongs
-- to the Miniapp alone: never Studio Neon, never shared. Domain
-- records + an append-only domain event log + a yearly estimate
-- counter (gap-free: increments happen inside the submit
-- transaction, so rolled-back attempts consume nothing).
CREATE TABLE IF NOT EXISTS estimates (
  id              TEXT PRIMARY KEY,
  tenant          TEXT NOT NULL,
  idempotency_key TEXT NOT NULL,
  number          TEXT NOT NULL,
  address         TEXT NOT NULL,
  property_type   TEXT NOT NULL,
  premium         BOOLEAN NOT NULL,
  request         JSONB NOT NULL,
  lines           JSONB NOT NULL,
  subtotal_cents  BIGINT NOT NULL CHECK (subtotal_cents >= 0),
  total_cents     BIGINT NOT NULL CHECK (total_cents >= 0),
  range_low_cents BIGINT NOT NULL,
  range_high_cents BIGINT NOT NULL,
  confidence      TEXT NOT NULL,
  assumptions     JSONB NOT NULL,
  valid_days      INTEGER NOT NULL,
  draft           BOOLEAN NOT NULL DEFAULT true,
  created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT estimates_tenant_key UNIQUE (tenant, idempotency_key),
  CONSTRAINT estimates_tenant_number UNIQUE (tenant, number)
);
CREATE TABLE IF NOT EXISTS estimate_counters (
  tenant TEXT NOT NULL,
  year   INTEGER NOT NULL,
  last_n INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (tenant, year)
);
CREATE TABLE IF NOT EXISTS events (
  id         BIGSERIAL PRIMARY KEY,
  estimate_id TEXT NOT NULL REFERENCES estimates (id),
  action     TEXT NOT NULL,
  actor      TEXT NOT NULL,
  details    JSONB NOT NULL,
  at         TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS events_estimate_idx ON events (estimate_id);
