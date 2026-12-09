-- P5 agent process-ownership claims (D-P5-02). P4's agent_runs
-- lease_until is worker-liveness only (poll refreshes it for any live
-- run; TouchRun checks no owner), so agent process ownership needs
-- its own durable record: epoch + opaque token hash + expiry.
--
-- Claim rule (enforced by stores + API, not just SQL): exactly one
-- live claim per run; epoch strictly increases on reclaim; every
-- agent request verifies (epoch, token, expiry) plus conversation
-- generation/state, atomically with any write. No down file: lossy.
CREATE TABLE IF NOT EXISTS agent_claims (
  run_id TEXT PRIMARY KEY REFERENCES agent_runs(id),
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  epoch BIGINT NOT NULL DEFAULT 1 CHECK (epoch >= 1),
  token_hash BYTEA NOT NULL,
  expires_at TIMESTAMPTZ NOT NULL,
  claimed_by TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS agent_claims_tenant_id_idx ON agent_claims(tenant_id);
CREATE INDEX IF NOT EXISTS agent_claims_expires_at_idx ON agent_claims(expires_at);
