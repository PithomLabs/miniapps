-- Kernel Class C cursor store (WU-RTB/C): durable batch positions
-- in the SAME canonical adapter (one store, one migration path).
CREATE TABLE IF NOT EXISTS kernel_cursors (
  tenant    TEXT NOT NULL,
  namespace TEXT NOT NULL,
  batch     TEXT NOT NULL,
  -- "offset" is double-quoted everywhere: OFFSET is reserved in SQL.
  "offset"  INTEGER NOT NULL DEFAULT 0,
  status    TEXT NOT NULL DEFAULT 'running',
  report    JSONB NOT NULL DEFAULT '{}',
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, namespace, batch),
  CONSTRAINT kernel_cursors_status CHECK (status IN ('running', 'completed', 'aborted')),
  CONSTRAINT kernel_cursors_offset CHECK ("offset" >= 0)
);
