-- Down-only for dev/run databases.
ALTER TABLE durable_workflows DROP COLUMN IF EXISTS fence_generation;
