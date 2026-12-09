-- P7-REM-F04: wire-schema identity for B/C inputs.
--
-- Same-version breaking input-shape changes are otherwise
-- undetectable (JSON leniency reinterprets silently). Start
-- persists the canonical input shape (wireschema JSON) beside
-- the input bytes; workers compare deployed-vs-recorded BEFORE
-- decoding/executing and HOLD on incompatible (deploy-skew
-- semantics — the operator aligns or migrates). NULL =
-- pre-enforcement row: grandfathered (flows unimpeded — the
-- check constrains versioned work only).
ALTER TABLE miniapp_job_intake
  ADD COLUMN IF NOT EXISTS input_shape JSONB;
