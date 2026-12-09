-- AP1-D-04: wait-expiry sweep index (facade-owned). One row
-- per armed expiring wait (written by waitPark in the SAME tx
-- as the wait marker + approval binding — atomic). The sweep
-- joins due rows to waiting workflows and enqueues resumes;
-- the hook decides consume-vs-timeout (the sweep never
-- interprets). Rows linger after resolution (due past +
-- non-waiting ⇒ join excludes); retention is operator policy
-- (same rule as step markers — the executor never deletes).
CREATE TABLE IF NOT EXISTS miniapp_wait_expiries (
  tenant_id  TEXT        NOT NULL,
  operation  TEXT        NOT NULL,
  flow_key   TEXT        NOT NULL,
  signal     TEXT        NOT NULL,
  due        TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (tenant_id, operation, flow_key, signal)
);
CREATE INDEX IF NOT EXISTS miniapp_wait_expiries_due_idx
  ON miniapp_wait_expiries (due);
