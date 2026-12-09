-- Kernel 000005 down migration. Drops the cursor version and
-- items-digest columns (resume state in them is abandoned by
-- rollback design).
ALTER TABLE kernel_cursors DROP COLUMN IF EXISTS items_digest;
ALTER TABLE kernel_cursors DROP COLUMN IF EXISTS version;

DELETE FROM kernel_schema_migrations WHERE version = '000005_cursors.up.sql';
