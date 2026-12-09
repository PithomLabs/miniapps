-- 000002: crash recovery for signal consume (RTD6). Records the
-- workflow pointer at consume time so a retry redelivers a
-- consumed-but-uncheckpointed signal to the SAME wait (pointer
-- equality; NextStep is monotonic), while later waits on the channel
-- never see stale payloads. -1 marks never-consumed (and any
-- pre-RTD6 rows, of which none exist in live databases).
ALTER TABLE durable_signals ADD COLUMN IF NOT EXISTS consumed_at_step INTEGER NOT NULL DEFAULT -1;
COMMENT ON COLUMN durable_signals.consumed_at_step IS 'workflow next_step when consumed; -1 = never consumed';
