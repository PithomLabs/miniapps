-- Kernel 000006 down migration. Drops the K4/K8 typed columns
-- (row content in them is abandoned by rollback design).
ALTER TABLE kernel_receipts DROP COLUMN IF EXISTS digest;
ALTER TABLE kernel_receipts DROP COLUMN IF EXISTS actor;
ALTER TABLE kernel_audit_events DROP COLUMN IF EXISTS digest;
ALTER TABLE kernel_audit_events DROP COLUMN IF EXISTS provenance;
ALTER TABLE kernel_audit_events DROP COLUMN IF EXISTS correlation_id;
ALTER TABLE kernel_audit_events DROP COLUMN IF EXISTS object;

DELETE FROM kernel_schema_migrations WHERE version = '000006_typing.up.sql';
