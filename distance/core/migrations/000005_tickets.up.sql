-- Distance tickets + notes (A-12): the operational record. Ticket status
-- values are intentionally unconstrained here: the lifecycle vocabulary
-- is owned by a later phase, and P3 must not freeze it in schema.
-- No down file: lossy.
CREATE TABLE IF NOT EXISTS tickets (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  conversation_id TEXT NOT NULL REFERENCES conversations(id),
  title TEXT NOT NULL,
  priority TEXT NOT NULL DEFAULT 'normal',
  assignee TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'open',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS tickets_tenant_id_idx ON tickets(tenant_id);
CREATE INDEX IF NOT EXISTS tickets_conversation_id_idx ON tickets(conversation_id);
CREATE INDEX IF NOT EXISTS tickets_tenant_status_idx ON tickets(tenant_id, status);

CREATE TABLE IF NOT EXISTS ticket_notes (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  ticket_id TEXT NOT NULL REFERENCES tickets(id),
  author_kind TEXT NOT NULL,
  body TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS ticket_notes_tenant_id_idx ON ticket_notes(tenant_id);
CREATE INDEX IF NOT EXISTS ticket_notes_ticket_id_idx ON ticket_notes(ticket_id);
