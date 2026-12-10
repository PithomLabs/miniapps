-- POC demo domain (D-REF-03): service requests. Tenant-scoped
-- business rows owned by the v3 demo ops (request.create/get,
-- acknowledge, import-samples, approval). Status is free text by
-- design (each WP documents its transitions); no second ledger,
-- no new uniqueness beyond the PK. No down file: lossy.
CREATE TABLE IF NOT EXISTS service_requests (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL REFERENCES tenants(id),
  title TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'new',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS service_requests_tenant_id_idx ON service_requests(tenant_id);
