-- AP1-ACC: provider limiter state (§11.3 — one authoritative
-- limiter across workers/attempts, Miniapp-owned userland
-- tables; no kernel primitives). Rate buckets (windowed token
-- counts) + concurrency counter/slots (leased holders).
-- Self-maintaining (stale windows/slots deleted on acquire;
-- crashed holders self-heal at TTL expiry — conservative:
-- temporary under-admission, never over-admission).
CREATE TABLE IF NOT EXISTS miniapp_fx_rate (
  scope        TEXT        NOT NULL,
  window_start TIMESTAMPTZ NOT NULL,
  used         BIGINT      NOT NULL DEFAULT 0,
  PRIMARY KEY (scope, window_start)
);
CREATE TABLE IF NOT EXISTS miniapp_fx_conc (
  scope  TEXT NOT NULL PRIMARY KEY,
  active INT  NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS miniapp_fx_slots (
  scope      TEXT        NOT NULL,
  holder     TEXT        NOT NULL,
  expires_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (scope, holder)
);
CREATE INDEX IF NOT EXISTS miniapp_fx_slots_expiry_idx
  ON miniapp_fx_slots (scope, expires_at);
