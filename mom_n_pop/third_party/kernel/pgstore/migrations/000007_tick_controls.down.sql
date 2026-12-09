-- Kernel 000007 down migration. Drops the tick-controls table and
-- restores the narrow cursor status set. Operator note: cancel rows
-- (cancel_requested/canceled cursors) must be drained first — the
-- restored CHECK rejects them (rollback design refuses to silently
-- reclassify terminal cancellations).
DROP TABLE IF EXISTS kernel_tick_controls;
ALTER TABLE kernel_cursors DROP CONSTRAINT IF EXISTS kernel_cursors_status;
ALTER TABLE kernel_cursors
  ADD CONSTRAINT kernel_cursors_status CHECK (
    status IN ('running', 'completed', 'aborted'));

DELETE FROM kernel_schema_migrations WHERE version = '000007_tick_controls.up.sql';
