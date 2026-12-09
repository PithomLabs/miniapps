-- 000003: durable write fence (F1). Records the K6 generation owning
-- durable-write rights; every turn mutation verifies it atomically.
-- 0 means no fence installed (fresh rows; any generation installs).
ALTER TABLE durable_workflows ADD COLUMN IF NOT EXISTS fence_generation BIGINT NOT NULL DEFAULT 0;
COMMENT ON COLUMN durable_workflows.fence_generation IS 'installed K6 generation owning writes; 0 = none';
