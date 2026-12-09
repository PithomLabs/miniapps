-- P7-REM-F03: engine-enforced approval serialization.
--
-- Delivery linearization (v3 §10.4 row lock): the binder
-- declares the subject row (table + PK); the engine holds it
-- FOR SHARE from revalidation through accept-commit, so no
-- subject mutation commits unnoticed between revalidation and
-- acceptance — regardless of Miniapp locking discipline.
-- Coordinates pin at wait-park (shown subject); delivery
-- re-locks the pinned row before re-running BindTo.
--
-- Apply-time rule (v3 §10.4 last paragraph): the accepted
-- (subject, revision, digest + coordinates) pins IMMUTABLY at
-- accept (the binding row keeps evolving via reshow and must
-- NOT be re-read as accepted truth). Marked applying-Tx verbs
-- re-lock + re-read + compare in the applying transaction.
--
-- M-08 correction (record): the 000002 header claims bindings
-- are "never updated" with "re-park re-binds"; actual
-- semantics (verified): first-wins park (ON CONFLICT DO
-- NOTHING) + reshow UPDATEs on stale reject. 000002 is
-- checksum-immutable (F-05 drift gate) so its stale header
-- stands unedited; THIS header is the corrected record.
ALTER TABLE miniapp_approval_bindings
  ADD COLUMN IF NOT EXISTS subject_table TEXT,
  ADD COLUMN IF NOT EXISTS subject_key JSONB;
CREATE TABLE IF NOT EXISTS miniapp_approval_accepts (
  tenant_id        TEXT        NOT NULL,
  flow_key         TEXT        NOT NULL,
  signal           TEXT        NOT NULL,
  subject_id       TEXT        NOT NULL,
  subject_revision BIGINT      NOT NULL,
  digest           TEXT        NOT NULL,
  subject_table    TEXT        NOT NULL,
  subject_key      JSONB       NOT NULL,
  accepted_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, flow_key, signal)
);
