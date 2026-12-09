-- Kernel K6 fenced leases (RU-R1; RU-R5 co-authors the
-- resolved_evidence column into this file in listed order, reviewed
-- as one migration).
-- Claims carry generation + lease; adoption bumps the generation
-- conditionally on expiry (single-winner).
ALTER TABLE kernel_idempotency
  ADD COLUMN IF NOT EXISTS generation BIGINT NOT NULL DEFAULT 1,
  ADD COLUMN IF NOT EXISTS lease_until TIMESTAMPTZ NOT NULL DEFAULT now(),
  ADD COLUMN IF NOT EXISTS claimed_at TIMESTAMPTZ NOT NULL DEFAULT now();
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint WHERE conname = 'kernel_idempotency_generation') THEN
    ALTER TABLE kernel_idempotency
      ADD CONSTRAINT kernel_idempotency_generation CHECK (generation >= 1);
  END IF;
END $$;
-- Pre-existing claims adopt lease_until=now() (immediately expired:
-- adoptable, which is exactly crash recovery for pre-lease rows).

-- RU-R5 contribution (co-authored in listed order): the
-- resolve-evidence transcript column — quarantine accountability
-- survives resolution (DoReconcile persists provider transcripts
-- verbatim here).
ALTER TABLE kernel_effects
  ADD COLUMN IF NOT EXISTS resolved_evidence TEXT NOT NULL DEFAULT '';
