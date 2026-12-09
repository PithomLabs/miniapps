-- P4 run lease/deadline columns (D-P4-02): sweep.stuck finds expired
-- leases here; K6 has no list API so run-level columns are required.
-- Nullable: NULL means no lease/deadline (legacy + unconstrained runs).
-- No down file: lossy.
ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS lease_until TIMESTAMPTZ;
ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS deadline TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS agent_runs_lease_until_idx ON agent_runs(lease_until)
  WHERE lease_until IS NOT NULL;
