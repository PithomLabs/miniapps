-- Distance knowledge packs + policy bundles (A-12): digest-pinned,
-- immutable once referenced by a run (enforced by stores, D-P3-02:
-- Postgres has no declarative "immutable once referenced" constraint).
-- Digests are globally unique content addresses. No down file: lossy.
CREATE TABLE IF NOT EXISTS knowledge_packs (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  project_id TEXT NOT NULL REFERENCES projects(id),
  version TEXT NOT NULL,
  digest TEXT NOT NULL UNIQUE,
  blob_ref TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (project_id, version)
);

CREATE INDEX IF NOT EXISTS knowledge_packs_tenant_id_idx ON knowledge_packs(tenant_id);
CREATE INDEX IF NOT EXISTS knowledge_packs_project_id_idx ON knowledge_packs(project_id);

CREATE TABLE IF NOT EXISTS policy_bundles (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  project_id TEXT NOT NULL REFERENCES projects(id),
  version TEXT NOT NULL,
  digest TEXT NOT NULL UNIQUE,
  blob_ref TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (project_id, version)
);

CREATE INDEX IF NOT EXISTS policy_bundles_tenant_id_idx ON policy_bundles(tenant_id);
CREATE INDEX IF NOT EXISTS policy_bundles_project_id_idx ON policy_bundles(project_id);
