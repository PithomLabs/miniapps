-- P5 run digest snapshot (D-P5-02). Every agent run pins the exact
-- policy + knowledge digests it may use, snapshotted at creation in
-- the same transaction (intake + replay paths). Nullable: P4-era
-- rows predate the columns; the agent drain refuses undigested runs
-- (fail-closed), so legacy rows can never serve the agent. No down
-- file: lossy.
ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS policy_digest TEXT;
ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS knowledge_digest TEXT;
