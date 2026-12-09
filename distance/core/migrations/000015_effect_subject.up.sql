-- P4 effect subjects (D-P4-07): executors must know WHAT an effect
-- acts on. subject_type/subject_id name the domain row (e.g.
-- booking/<id>); empty means none (effect kinds without subjects).
-- No down file: lossy.
ALTER TABLE effects ADD COLUMN IF NOT EXISTS subject_type TEXT NOT NULL DEFAULT '';
ALTER TABLE effects ADD COLUMN IF NOT EXISTS subject_id TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS effects_subject_idx ON effects(subject_type, subject_id);
