-- Distance conversations + messages + interaction events (A-12, A-10).
-- `state` is the A-10 closed set; `failed` is the single stored failure
-- value (`needs_attention` is UI copy only). `generation` is the fencing
-- counter, incremented only by the specified transitions. A conversation
-- always has a contact (contact_id NOT NULL). No down file: lossy.
CREATE TABLE IF NOT EXISTS conversations (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  project_id TEXT NOT NULL REFERENCES projects(id),
  contact_id TEXT NOT NULL REFERENCES contacts(id),
  state TEXT NOT NULL DEFAULT 'new'
    CHECK (state IN ('new', 'active_agent', 'active_human', 'needs_owner',
      'resolved', 'closed', 'failed')),
  generation INT NOT NULL DEFAULT 0,
  policy_digest TEXT NOT NULL DEFAULT '',
  knowledge_digest TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS conversations_tenant_id_idx ON conversations(tenant_id);
CREATE INDEX IF NOT EXISTS conversations_tenant_state_idx ON conversations(tenant_id, state);
CREATE INDEX IF NOT EXISTS conversations_project_id_idx ON conversations(project_id);
CREATE INDEX IF NOT EXISTS conversations_contact_id_idx ON conversations(contact_id);

CREATE TABLE IF NOT EXISTS messages (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  conversation_id TEXT NOT NULL REFERENCES conversations(id),
  direction TEXT NOT NULL CHECK (direction IN ('in', 'out')),
  channel TEXT NOT NULL,
  thread_ref TEXT,
  body TEXT NOT NULL,
  sent_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS messages_tenant_id_idx ON messages(tenant_id);
CREATE INDEX IF NOT EXISTS messages_conversation_id_idx ON messages(conversation_id);

CREATE TABLE IF NOT EXISTS interaction_events (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  conversation_id TEXT NOT NULL REFERENCES conversations(id),
  kind TEXT NOT NULL,
  payload JSONB NOT NULL DEFAULT '{}',
  at TIMESTAMPTZ NOT NULL DEFAULT now(),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS interaction_events_tenant_id_idx ON interaction_events(tenant_id);
CREATE INDEX IF NOT EXISTS interaction_events_conversation_id_idx ON interaction_events(conversation_id);
CREATE INDEX IF NOT EXISTS interaction_events_tenant_kind_idx ON interaction_events(tenant_id, kind);
