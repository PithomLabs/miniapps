-- Distance agent runs + attempts + tool calls (A-12, A-11). Run status
-- vocabulary is intentionally unconstrained (lifecycle owned by later
-- phases). tool_calls.receipt_id is nullable (pending calls have no
-- receipt yet) and NOT a foreign key: audit_receipts is created in a
-- later migration and the reference is logical (A-12 specifies no FK).
-- No down file.
CREATE TABLE IF NOT EXISTS agent_runs (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  conversation_id TEXT NOT NULL REFERENCES conversations(id),
  generation_at_start INT NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending',
  budget_snapshot JSONB NOT NULL DEFAULT '{}',
  usage JSONB NOT NULL DEFAULT '{}',
  stop_reason TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS agent_runs_tenant_id_idx ON agent_runs(tenant_id);
CREATE INDEX IF NOT EXISTS agent_runs_conversation_id_idx ON agent_runs(conversation_id);

CREATE TABLE IF NOT EXISTS run_attempts (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  run_id TEXT NOT NULL REFERENCES agent_runs(id),
  n INT NOT NULL,
  outcome TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (run_id, n)
);

CREATE INDEX IF NOT EXISTS run_attempts_tenant_id_idx ON run_attempts(tenant_id);
CREATE INDEX IF NOT EXISTS run_attempts_run_id_idx ON run_attempts(run_id);

CREATE TABLE IF NOT EXISTS tool_calls (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  run_id TEXT NOT NULL REFERENCES agent_runs(id),
  tool TEXT NOT NULL,
  envelope JSONB NOT NULL DEFAULT '{}',
  outcome TEXT NOT NULL DEFAULT '',
  receipt_id TEXT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS tool_calls_tenant_id_idx ON tool_calls(tenant_id);
CREATE INDEX IF NOT EXISTS tool_calls_run_id_idx ON tool_calls(run_id);
