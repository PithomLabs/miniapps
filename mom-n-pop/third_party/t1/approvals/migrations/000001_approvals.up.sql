-- T1 approvals requests (Miniapp-owned database). Expiry is lazy:
-- readers transition pending→expired against database time, so all
-- processes share one clock domain (no app-clock skew).
CREATE TABLE IF NOT EXISTS approvals_requests (
  id          TEXT PRIMARY KEY,
  tenant      TEXT NOT NULL,
  subject_kind TEXT NOT NULL,
  subject_id  TEXT NOT NULL,
  asked_by    TEXT NOT NULL,
  reason      TEXT NOT NULL DEFAULT '',
  state       TEXT NOT NULL DEFAULT 'pending',
  decided_by  TEXT NOT NULL DEFAULT '',
  note        TEXT NOT NULL DEFAULT '',
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  expires_at  TIMESTAMPTZ,
  decided_at  TIMESTAMPTZ,
  CONSTRAINT approvals_state CHECK (state IN ('pending','approved','denied','expired','canceled'))
);
CREATE INDEX IF NOT EXISTS approvals_requests_tenant_idx ON approvals_requests (tenant);
