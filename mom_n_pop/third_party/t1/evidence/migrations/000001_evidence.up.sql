-- T1 evidence records (Miniapp-owned database). Append-only by
-- convention (no UPDATE/DELETE paths exist). Timestamps stored at
-- microsecond precision to match the Go-side digest normalization.
CREATE TABLE IF NOT EXISTS evidence_records (
  seq      BIGSERIAL PRIMARY KEY,
  tenant   TEXT NOT NULL,
  key      TEXT NOT NULL,
  layer    TEXT NOT NULL,
  decision TEXT NOT NULL DEFAULT '',
  reason   TEXT NOT NULL DEFAULT '',
  at       TIMESTAMPTZ NOT NULL,
  digest   TEXT NOT NULL,
  CONSTRAINT evidence_layer CHECK (layer IN ('audit','receipt','diagnostic'))
);
CREATE INDEX IF NOT EXISTS evidence_records_lookup_idx
  ON evidence_records (tenant, layer, key, seq);
