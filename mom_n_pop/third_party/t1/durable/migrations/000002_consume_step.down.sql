-- Down-only for dev/run databases.
ALTER TABLE durable_signals DROP COLUMN IF EXISTS consumed_at_step;
