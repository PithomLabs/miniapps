-- AP1-D-03: delivery identity + approval bindings (Miniapp-owned,
-- engine-defined rules — same ownership shape as step markers).
--
-- miniapp_delivery_identities records the FIRST decision per
-- (tenant, flow, signal, event-id): duplicates converge on the
-- recorded (fingerprint, decision); a conflicting fingerprint is
-- an evidence row for the rejection (the table IS the
-- record-accepts-only memory — no second identity store).
CREATE TABLE IF NOT EXISTS miniapp_delivery_identities (
  tenant_id  TEXT        NOT NULL,
  flow_key   TEXT        NOT NULL,
  signal     TEXT        NOT NULL,
  event_id   TEXT        NOT NULL,
  value_fp   TEXT        NOT NULL,
  decision   TEXT        NOT NULL,
  decided_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, flow_key, signal, event_id)
);
-- AP1-D-03: approval shown-state bindings (one row per parked
-- approval wait — written at Wait entry (§10.6), compared at
-- Deliver (revalidation), never updated (shown state is
-- immutable; a re-parked wait re-binds).
CREATE TABLE IF NOT EXISTS miniapp_approval_bindings (
  tenant_id        TEXT   NOT NULL,
  flow_key         TEXT   NOT NULL,
  signal           TEXT   NOT NULL,
  subject_id       TEXT   NOT NULL,
  subject_revision BIGINT NOT NULL,
  digest           TEXT   NOT NULL,
  view_json        JSONB  NOT NULL,
  requested_by     TEXT   NOT NULL,
  bound_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, flow_key, signal)
);
