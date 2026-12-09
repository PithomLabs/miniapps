-- Seed version ledger (D-P3-06): one row per key. The seed stamps
-- ('version', '<n>') after converging; a foreign version refuses loudly
-- (explicit re-seed from an empty database, never silent drift).
-- Seed infrastructure, NOT an A-12 domain table (pinned explicitly in
-- the schema inventory test). No down file: lossy.
CREATE TABLE IF NOT EXISTS seed_meta (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
