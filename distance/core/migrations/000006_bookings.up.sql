-- Distance bookings (A-12, plan3 §7.4): hold/confirm/expiry semantics.
-- Status is the A-12 closed set. Slots are timestamptz (UTC); the
-- provider reference is opaque to Core. No down file: lossy.
CREATE TABLE IF NOT EXISTS bookings (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  conversation_id TEXT NOT NULL REFERENCES conversations(id),
  resource TEXT NOT NULL,
  slot_start TIMESTAMPTZ NOT NULL,
  slot_end TIMESTAMPTZ NOT NULL,
  status TEXT NOT NULL DEFAULT 'held'
    CHECK (status IN ('held', 'confirmed', 'expired', 'cancelled')),
  hold_expires_at TIMESTAMPTZ,
  provider_ref TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  CHECK (slot_end > slot_start)
);

CREATE INDEX IF NOT EXISTS bookings_tenant_id_idx ON bookings(tenant_id);
CREATE INDEX IF NOT EXISTS bookings_conversation_id_idx ON bookings(conversation_id);
CREATE INDEX IF NOT EXISTS bookings_tenant_status_idx ON bookings(tenant_id, status);
CREATE INDEX IF NOT EXISTS bookings_resource_slot_idx ON bookings(resource, slot_start, slot_end);
