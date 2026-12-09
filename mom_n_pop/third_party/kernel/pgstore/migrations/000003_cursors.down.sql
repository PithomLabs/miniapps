-- Kernel cursor down migration. Drops the cursor table only.
DROP TABLE IF EXISTS kernel_cursors;

DELETE FROM kernel_schema_migrations WHERE version = '000003_cursors.up.sql';
