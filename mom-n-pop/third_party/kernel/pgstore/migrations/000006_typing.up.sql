-- Kernel K4/K8 typed fields (RU-C2): audit rows gain the
-- object/correlation/provenance/digest columns; receipts gain actor
-- and digest. Pre-migration rows read back empty new fields
-- (absence, never drift).
ALTER TABLE kernel_audit_events
  ADD COLUMN IF NOT EXISTS object TEXT NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS correlation_id TEXT NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS provenance TEXT NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS digest TEXT NOT NULL DEFAULT '';
ALTER TABLE kernel_receipts
  ADD COLUMN IF NOT EXISTS actor TEXT NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS digest TEXT NOT NULL DEFAULT '';
