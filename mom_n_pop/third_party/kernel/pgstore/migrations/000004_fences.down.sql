-- Kernel 000004 down migration. Drops the fence/lease and
-- resolve-evidence columns (data in them is abandoned by rollback
-- design — re-migrate recreates them empty).
ALTER TABLE kernel_effects DROP COLUMN IF EXISTS resolved_evidence;
ALTER TABLE kernel_idempotency DROP COLUMN IF EXISTS claimed_at;
ALTER TABLE kernel_idempotency DROP COLUMN IF EXISTS lease_until;
ALTER TABLE kernel_idempotency DROP COLUMN IF EXISTS generation;

DELETE FROM kernel_schema_migrations WHERE version = '000004_fences.up.sql';
