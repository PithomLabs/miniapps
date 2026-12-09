-- AP1-A-01: Class A command logical-result records (v3 §2.1/§4.4).
-- One row per (tenant, operation, logical_key): the atomic dedup
-- record committed WITH the business write, plus the tombstone
-- root for conflict rejection after detail compaction.
-- The executor NEVER deletes from this table (tombstone rule:
-- terminal identity retained >= TombstoneRetainDays; pending/
-- held/unresolved never GC'd — enforced by operator procedure,
-- not by executor code paths, of which there are none).
CREATE TABLE IF NOT EXISTS miniapp_command_results (
  tenant_id         TEXT        NOT NULL,
  operation         TEXT        NOT NULL,
  logical_key       TEXT        NOT NULL,
  input_fingerprint TEXT        NOT NULL,
  result            JSONB       NOT NULL,
  created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, operation, logical_key)
);
