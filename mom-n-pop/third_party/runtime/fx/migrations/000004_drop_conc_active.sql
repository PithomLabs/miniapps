-- P7-REM-M05: drop the write-only miniapp_fx_conc.active
-- column. Decisions count live slots (crashed holders expire
-- out); the conc row survives as a LOCK ANCHOR serializing
-- slot-takers, never as a counter. The column was written on
-- every acquire/release but read by nothing — misleading
-- dead state, removed rather than left to confuse.
ALTER TABLE miniapp_fx_conc DROP COLUMN IF EXISTS active;
