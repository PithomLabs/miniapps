-- P5 turn checkpoint + proposal message state (D-P5-02).
--
-- agent_turns + turn_checkpoints assign Core-owned stable identities
-- to turns and tool calls and persist the normalized model
-- response/intent BEFORE consequential proposals execute.
-- Model-generated IDs are unstable across replay, so replays
-- re-resolve to these rows instead of minting fresh effects: same
-- (run, tool_call_id) + same content hash converges; conflicting
-- content is refused. Turn submission itself is idempotent per
-- caller attempt key.
--
-- messages gains proposal tracking for respond-proposals: rows the
-- agent proposes stay explicitly pending + undelivered with a stable
-- proposal reference (P6 owns channel delivery). Legacy traffic rows
-- keep NULL status (never mislabeled as proposals). No down file: lossy.
CREATE TABLE IF NOT EXISTS agent_turns (
  run_id TEXT NOT NULL REFERENCES agent_runs(id),
  turn_seq BIGINT NOT NULL CHECK (turn_seq >= 1),
  attempt_key TEXT NOT NULL,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  intent JSONB NOT NULL,
  model_ref TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (run_id, turn_seq),
  UNIQUE (run_id, attempt_key)
);

CREATE INDEX IF NOT EXISTS agent_turns_tenant_id_idx ON agent_turns(tenant_id);

CREATE TABLE IF NOT EXISTS turn_checkpoints (
  run_id TEXT NOT NULL REFERENCES agent_runs(id),
  turn_seq BIGINT NOT NULL CHECK (turn_seq >= 1),
  tool_idx INT NOT NULL CHECK (tool_idx >= 0),
  tool_call_id TEXT NOT NULL,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  tool TEXT NOT NULL,
  input_hash BYTEA NOT NULL,
  input JSONB NOT NULL,
  intent JSONB NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (run_id, turn_seq, tool_idx),
  UNIQUE (run_id, tool_call_id),
  FOREIGN KEY (run_id, turn_seq) REFERENCES agent_turns(run_id, turn_seq)
);

CREATE INDEX IF NOT EXISTS turn_checkpoints_tenant_id_idx ON turn_checkpoints(tenant_id);

ALTER TABLE messages ADD COLUMN IF NOT EXISTS status TEXT
  CHECK (status IN ('pending', 'delivered', 'superseded'));
ALTER TABLE messages ADD COLUMN IF NOT EXISTS proposal_ref TEXT;
-- Unique for convergent resubmission (ON CONFLICT); NULLs stay
-- distinct, so legacy traffic rows are unaffected.
CREATE UNIQUE INDEX IF NOT EXISTS messages_proposal_ref_idx ON messages(proposal_ref);
