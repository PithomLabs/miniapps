-- P7-REM-F01: tenant-bound authorization plane.
-- Root cause (F-01): grant identity was (subject, object,
-- operation) with no tenant, so any same-named principal in
-- ANY tenant shared one authorization row. Fix: identity is
-- (tenant, subject, object, operation); principals are
-- tenant-local; tenant resolves only from trusted runtime
-- context (t1/identity, installed at ingress/workers).
--
-- Fail-closed legacy disposition: this database generation has
-- no production Miniapp rows yet, but the migration must not
-- assume that. Any pre-tenancy grant rows are QUARANTINED
-- (moved to miniapp_effect_grants_quarantine, preserved for
-- audit) and authorize NOTHING. Re-granting is explicit and
-- per-tenant; there is no auto-mapping (no naming-convention
-- reliance, no fan-out).
--
-- Re-runnable: test setup re-applies DDL per test, so the
-- quarantine fires ONLY on a genuinely pre-tenancy table (no
-- tenant column) and the CHECK add is existence-guarded. Live
-- tenant-scoped grants are never moved on re-apply.
CREATE TABLE IF NOT EXISTS miniapp_effect_grants_quarantine (
  subject      TEXT        NOT NULL,
  object       TEXT        NOT NULL,
  operation    TEXT        NOT NULL,
  version      INT         NOT NULL,
  revoked_at   TIMESTAMPTZ NULL,
  created_at   TIMESTAMPTZ NOT NULL,
  quarantined_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  reason       TEXT        NOT NULL DEFAULT 'f01-tenant-quarantine: pre-tenancy grant authorizes nothing'
);
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM information_schema.columns
                 WHERE table_schema = 'public'
                 AND table_name = 'miniapp_effect_grants'
                 AND column_name = 'tenant') THEN
    INSERT INTO miniapp_effect_grants_quarantine
      (subject, object, operation, version, revoked_at, created_at)
      SELECT subject, object, operation, version, revoked_at, created_at
      FROM miniapp_effect_grants;
    DELETE FROM miniapp_effect_grants;
  END IF;
END $$;
ALTER TABLE miniapp_effect_grants
  ADD COLUMN IF NOT EXISTS tenant TEXT NOT NULL DEFAULT '';
ALTER TABLE miniapp_effect_grants DROP CONSTRAINT IF EXISTS miniapp_effect_grants_pkey;
-- Reject empty-tenant rows at the schema level (fail closed
-- even against direct SQL writers, not just the store API).
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint
                 WHERE conname = 'miniapp_effect_grants_tenant_check') THEN
    ALTER TABLE miniapp_effect_grants
      ADD CONSTRAINT miniapp_effect_grants_tenant_check CHECK (tenant <> '');
  END IF;
END $$;
ALTER TABLE miniapp_effect_grants
  ADD CONSTRAINT miniapp_effect_grants_pkey PRIMARY KEY (tenant, subject, object, operation);
ALTER TABLE miniapp_effect_grants ALTER COLUMN tenant DROP DEFAULT;
