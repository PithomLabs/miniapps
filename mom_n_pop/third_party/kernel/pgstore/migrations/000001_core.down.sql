-- Kernel core down migration. Drops Kernel tables only; Miniapp
-- domain tables are untouched (separate ownership).
DROP TABLE IF EXISTS kernel_idempotency;
DROP TABLE IF EXISTS kernel_audit_events;

DELETE FROM kernel_schema_migrations WHERE version = '000001_core.up.sql';
