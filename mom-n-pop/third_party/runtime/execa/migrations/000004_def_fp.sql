-- AP1-D-04: definition fingerprint pin (v3 §20.7: same Flow
-- Version with a changed fingerprint is rejected). Recorded at
-- Start when the starter knows it (BindFlowManifest); empty
-- means unpinned (pre-D-04 starts) — the facade pins on first
-- sight (conditional update — first-writer-wins) and enforces
-- strictly after (mismatch ⇒ terminal reject, never silent
-- reinterpretation).
ALTER TABLE miniapp_job_intake
  ADD COLUMN IF NOT EXISTS callee_def_fp TEXT NOT NULL DEFAULT '';
