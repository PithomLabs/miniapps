-- 000001: durable runtime core (WU-RTD): workflow rows, step
-- checkpoints, signal queue. Installed in the APPLICATION database
-- (Studio or Miniapp-owned) via durable.MigrateUp — explicit runs
-- only, same pattern as river.MigrateUp. No kernel tables, no RLS:
-- single-app databases carry the tenant predicate in every statement
-- (cross-tenant reads fail ErrNotFound, never leak).
CREATE TABLE IF NOT EXISTS durable_workflows (
  tenant_id  TEXT NOT NULL,
  id         TEXT NOT NULL,
  kind       TEXT NOT NULL,
  version    TEXT NOT NULL,
  status     TEXT NOT NULL,
  next_step  INTEGER NOT NULL DEFAULT 0,
  attempts   INTEGER NOT NULL DEFAULT 0,
  input      BYTEA NOT NULL DEFAULT '\x'::bytea,
  wait_chan  TEXT NOT NULL DEFAULT '',
  wait_timer TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, id),
  CONSTRAINT durable_workflows_kind CHECK (kind <> '' AND length(kind) <= 128),
  CONSTRAINT durable_workflows_version CHECK (version <> ''),
  CONSTRAINT durable_workflows_status CHECK (
    status IN ('pending', 'running', 'waiting', 'held', 'completed', 'failed', 'canceled')),
  CONSTRAINT durable_workflows_next CHECK (next_step >= 0),
  CONSTRAINT durable_workflows_attempts CHECK (attempts >= 0)
);
-- Sweep path: waiting rows by due timer. Partial: the waiting set is
-- tiny next to history, and terminal rows never match the sweep.
CREATE INDEX IF NOT EXISTS durable_workflows_sweep_idx
  ON durable_workflows (wait_timer NULLS LAST, id) WHERE status = 'waiting';

CREATE TABLE IF NOT EXISTS durable_steps (
  tenant_id   TEXT NOT NULL,
  workflow_id TEXT NOT NULL,
  name        TEXT NOT NULL,
  status      TEXT NOT NULL,
  result      BYTEA NOT NULL DEFAULT '\x'::bytea,
  error       TEXT NOT NULL DEFAULT '',
  attempts    INTEGER NOT NULL DEFAULT 0,
  updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, workflow_id, name),
  CONSTRAINT durable_steps_status CHECK (status IN ('completed', 'failed')),
  CONSTRAINT durable_steps_attempts CHECK (attempts >= 0)
);

CREATE TABLE IF NOT EXISTS durable_signals (
  id          BIGSERIAL PRIMARY KEY,
  tenant_id   TEXT NOT NULL,
  workflow_id TEXT NOT NULL,
  channel     TEXT NOT NULL,
  payload     BYTEA NOT NULL DEFAULT '\x'::bytea,
  consumed    BOOLEAN NOT NULL DEFAULT false,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT durable_signals_channel CHECK (channel <> '')
);
-- Consume path: oldest unconsumed payload per (workflow, channel).
CREATE INDEX IF NOT EXISTS durable_signals_consume_idx
  ON durable_signals (tenant_id, workflow_id, channel, id) WHERE NOT consumed;
-- Sweep path: stale unconsumed signals by age.
CREATE INDEX IF NOT EXISTS durable_signals_stale_idx
  ON durable_signals (created_at) WHERE NOT consumed;
