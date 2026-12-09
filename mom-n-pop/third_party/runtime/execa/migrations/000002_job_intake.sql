-- AP1-A-02: Job intake + Start attribution (v3 §4.5/§9.2).
-- miniapp_job_intake: one row per logical callee (tenant,
-- operation, key). The PK is the Start convergence linearization
-- point (upsert-converge, no advisory lock, no deadlock — see
-- start.go). Status starts 'pending'; the B1 worker claims and
-- transitions it (terminal-status convergence for post-completion
-- duplicate starts is the worker's half, recorded in start.go).
-- miniapp_start_attribution: one row per caller invocation
-- (StartInvocationID PK) — per-source authority evidence that
-- MUST NOT create a second callee execution.
-- initiated_by records the FIRST starter (execution authority for
-- the worker; convergers' authority covers their own Start only).
-- Added AP1-B1 (pre-release, test-only migrations — safe edit).
-- callee_version pins the callee bind version at Start (v3 §20.7:
-- the worker HOLDS on version skew instead of silently
-- reinterpreting in-flight work under a new handler).
-- Added AP1-B-02 (same pre-release rule).
CREATE TABLE IF NOT EXISTS miniapp_job_intake (
  tenant_id     TEXT        NOT NULL,
  operation     TEXT        NOT NULL,
  logical_key   TEXT        NOT NULL,
  fingerprint   TEXT        NOT NULL,
  status        TEXT        NOT NULL DEFAULT 'pending',
  initiated_by  TEXT        NOT NULL DEFAULT '',
  callee_version INTEGER    NOT NULL DEFAULT 0,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, operation, logical_key)
);

-- AP1-B1 addition on the pre-release table (idempotent for test
-- DBs migrated before the column existed).
ALTER TABLE miniapp_job_intake
  ADD COLUMN IF NOT EXISTS initiated_by TEXT NOT NULL DEFAULT '';

-- AP1-B-02 addition (same idempotent rule).
ALTER TABLE miniapp_job_intake
  ADD COLUMN IF NOT EXISTS callee_version INTEGER NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS miniapp_start_attribution (
  invocation_id    TEXT        NOT NULL PRIMARY KEY,
  tenant_id        TEXT        NOT NULL,
  callee_operation TEXT        NOT NULL,
  callee_key       TEXT        NOT NULL,
  caller_operation TEXT        NOT NULL,
  caller_key       TEXT        NOT NULL,
  site             TEXT        NOT NULL,
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
