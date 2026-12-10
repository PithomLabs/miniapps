# Supersede note — prompt8 lineage claims (D-FLY-09)

Date: 2026-12-10. Prior records are PRESERVED UNCHANGED below;
this note states what no longer holds.

## 1. Content-probe lineage (d-fly-04) — SUPERSEDED

`plans/evidence/d-fly-04/tasks-proof.json` records bind-time
"lineage" as a dbctl probe: PG18 + empty-or-recorded-ours.

That check proves branch CONTENTS at probe time. It does not
prove branch ANCESTRY. It is superseded by
`scripts/fly/neon-lineage.sh` + `TestFlyLineageMatrix`, which
walk live `parent_id` metadata to a root and enforce an
owner-attested, drift-checked policy. The content probe
remains as a (demoted) sanity check; it is no longer cited
as lineage evidence.

## 2. "No new project" (d-fly-08) — CORRECTED

`plans/evidence/d-fly-08/hosted-proof.json`, `cost.neon`,
states: "existing project capacity (test branch, no new
project)".

Live Neon metadata (read-only, 2026-12-10) disproves this:
the bound project was created 2026-12-10T03:26:08Z — the
same second as its single (root) branch, ~17 min before the
bind. The project is fresh today, not pre-existing capacity.

Corrected record: one fresh project + one root branch,
created today, empty at bind, single-branch project.
The d-fly-08 file itself is untouched (history preserved);
this note is the correction.

## 3. What remains valid from prompt8

All hosted behavioral proofs (wake, callbacks, reply,
classes A–D, restart, SSE resume) are unaffected — they do
not depend on the lineage claim. Only the two statements
above are superseded.
