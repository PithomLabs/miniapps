-- Kernel effects down migration. Drops Kernel effects tables only.
DROP TABLE IF EXISTS kernel_receipts;
DROP TABLE IF EXISTS kernel_attempts;
DROP TABLE IF EXISTS kernel_effects;

DELETE FROM kernel_schema_migrations WHERE version = '000002_effects.up.sql';
