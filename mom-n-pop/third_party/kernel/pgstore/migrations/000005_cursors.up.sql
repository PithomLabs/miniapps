-- Kernel Class C cursor resume identity (RU-R2): versioned
-- conditional saves + persisted item-list digest. Pre-R2 rows adopt
-- version 0 and an empty digest; empty digests refuse resume (fail
-- closed — re-run legacy batches under a new batch key).
ALTER TABLE kernel_cursors
  ADD COLUMN IF NOT EXISTS version BIGINT NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS items_digest TEXT NOT NULL DEFAULT '';
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint WHERE conname = 'kernel_cursors_version') THEN
    ALTER TABLE kernel_cursors
      ADD CONSTRAINT kernel_cursors_version CHECK (version >= 0);
  END IF;
END $$;
