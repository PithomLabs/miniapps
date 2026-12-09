-- AP1-D-03: execution-ref resolution (engine-issued refs only).
-- Start returns "v1:"+LogicalExecutionID (an opaque hash —
-- unparseable by construction); this table resolves it back to
-- (tenant, operation, key) for Deliver targeting. Written in the
-- Start tx (same commit as intake); never updated, never deleted
-- (executions are never deleted — same monotonicity as intake).
CREATE TABLE IF NOT EXISTS miniapp_exec_refs (
  exec_ref   TEXT        NOT NULL PRIMARY KEY,
  tenant_id  TEXT        NOT NULL,
  operation  TEXT        NOT NULL,
  logical_key TEXT       NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS miniapp_exec_refs_target_idx
  ON miniapp_exec_refs (tenant_id, operation, logical_key);
