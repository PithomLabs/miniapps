-- Kernel tick lifecycle controls (ADR-Kernel-0001): durable per-tick
-- lifecycle records in the SAME canonical adapter (one store, one
-- migration path). The tick-control row is the tick linearization
-- point: first claims create it running, cancellation moves it
-- through cancel_requested to canceled, completion moves it to
-- completed/failed — always inside the lifecycle bundle transaction
-- (grant check + lifecycle + K6 close move together).
CREATE TABLE IF NOT EXISTS kernel_tick_controls (
  tenant     TEXT NOT NULL,
  namespace  TEXT NOT NULL,
  tick       TEXT NOT NULL,
  state      TEXT NOT NULL DEFAULT 'running',
  version    BIGINT NOT NULL DEFAULT 1,
  actor      TEXT NOT NULL DEFAULT '',
  reason     TEXT NOT NULL DEFAULT '',
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, namespace, tick),
  CONSTRAINT kernel_tick_controls_state CHECK (
    state IN ('running', 'cancel_requested', 'canceled', 'completed', 'failed')),
  CONSTRAINT kernel_tick_controls_version CHECK (version >= 1)
);
-- Batch cancellation reuses kernel_cursors with two new terminal
-- states (same table, same version fence — no second cursor store).
-- Widening is safe: every existing row satisfies the wider set.
ALTER TABLE kernel_cursors DROP CONSTRAINT IF EXISTS kernel_cursors_status;
ALTER TABLE kernel_cursors
  ADD CONSTRAINT kernel_cursors_status CHECK (
    status IN ('running', 'completed', 'aborted', 'cancel_requested', 'canceled'));
