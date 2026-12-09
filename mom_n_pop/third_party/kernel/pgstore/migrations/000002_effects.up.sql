-- Kernel v0 effects store (WU-KEFFECT): effect journal + attempt
-- records + receipts. Extends the SAME canonical adapter as 000001
-- (K5/K6/K8 share one Miniapp-owned store — owner invariant).
-- No second adapter, pool, or migration path: this file adds tables
-- to the store pgstore.go already opens and migrates.
CREATE TABLE IF NOT EXISTS kernel_effects (
  tenant    TEXT NOT NULL,
  namespace TEXT NOT NULL,
  op        TEXT NOT NULL,
  state     TEXT NOT NULL,
  version   BIGINT NOT NULL DEFAULT 1,
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, namespace, op),
  CONSTRAINT kernel_effects_state CHECK (
    state IN ('PENDING', 'ATTEMPTING', 'CONFIRMED', 'FAILED', 'UNKNOWN')),
  CONSTRAINT kernel_effects_version CHECK (version >= 1)
);
CREATE TABLE IF NOT EXISTS kernel_attempts (
  tenant        TEXT NOT NULL,
  namespace     TEXT NOT NULL,
  op            TEXT NOT NULL,
  attempt       INTEGER NOT NULL,
  state         TEXT NOT NULL,
  open_evidence TEXT NOT NULL DEFAULT '',
  close_evidence TEXT NOT NULL DEFAULT '',
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, namespace, op, attempt),
  CONSTRAINT kernel_attempts_state CHECK (
    state IN ('ATTEMPTING', 'CONFIRMED', 'FAILED', 'UNKNOWN')),
  CONSTRAINT kernel_attempts_number CHECK (attempt >= 1)
);
CREATE INDEX IF NOT EXISTS kernel_attempts_op_idx
  ON kernel_attempts (tenant, namespace, op);
CREATE TABLE IF NOT EXISTS kernel_receipts (
  tenant    TEXT NOT NULL,
  namespace TEXT NOT NULL,
  op        TEXT NOT NULL,
  attempt   INTEGER NOT NULL,
  outcome   TEXT NOT NULL,
  evidence  JSONB NOT NULL DEFAULT '{}',
  at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, namespace, op, attempt),
  CONSTRAINT kernel_receipts_attempt CHECK (attempt >= 1)
);
