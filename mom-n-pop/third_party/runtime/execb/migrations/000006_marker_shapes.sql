-- P7-REM-F04: wire-schema identity for step results.
--
-- Markers record the canonical result shape (wireschema JSON,
-- derived from the recorded value) beside the result bytes.
-- Replay compares recorded-vs-current-fn-type BEFORE returning
-- recorded bytes and HOLDS on incompatible (same deploy-skew
-- semantics as inputs). NULL = pre-enforcement marker:
-- grandfathered. schema_id ("json/v1") keeps its encoding
-- meaning; shape carries the type contract.
ALTER TABLE miniapp_step_markers
  ADD COLUMN IF NOT EXISTS shape JSONB;
