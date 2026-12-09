-- Distance tenancy root (A-12 §tenancy). Text PKs, tenant colocation,
-- timestamptz audit columns, indexed FKs. No down file: table drops are
-- lossy (A-12: down files only where lossless); dev reset recreates.
-- Version bookkeeping is migrate/v4's own schema_migrations table (uint);
-- this file must NOT create a same-named table.
CREATE TABLE IF NOT EXISTS tenants (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS projects (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  name TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS projects_tenant_id_idx ON projects(tenant_id);
