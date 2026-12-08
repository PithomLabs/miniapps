# A-18 — Tracker/cards schema design (P1 input)

**Date:** 2026-12-08. Grounding: plan3 §13.3/§21; Studio `Taskfile` + evidence
conventions observed. DRAFT — P1 instantiates after P0-EXIT + GO.

## Layout (in the new monorepo)

`plans/tracker.md` (derived board — human-readable rollup, never hand-edited state) +
`plans/cards/<ID>.md` (one file per work unit, the source of truth) +
`plans/evidence/<card-id>/` (proof manifests + transcripts, content-addressed by name).

## Card schema (front-matter + body; IDs stable forever)

`id` (e.g. `D-P4-03`), `phase`, `title`, `owner` (agent|owner|`owner-terminal`),
`state` (`todo|doing|blocked|review|done`), `depends_on[]` (IDs),
`blocked_by` (gate ID when blocked: `OWNBLOCK-*` / `PHASE-*`),
`acceptance[]` (numbered criteria), `evidence[]` (exact relative paths),
`labels` (PASS|FAIL|UNPROVEN|NOT-RUN|OWNER-ACTION per criterion — never bare "done").
Body: approach summary, decision log, residual list. Board derives counts from cards;
`tracker:check` (A-20) fails on cards without evidence, done-without-proof, or dangling IDs.

## ID ranges (reserved up front; Addendum-D lanes disjoint)

`D-P0-*` (this planning tree's P0 records, migrated by reference), `D-P1-*`…`D-P13-*`
(phase cards), `D-LA-*`/`D-LB-*`/`D-LC-*` (Studio lanes A/B/C interface + integration
cards — file ownership disjoint per Addendum D), `D-GOV-*` (amendment/approval records).

## Evidence rules (carried from §21)

Every `done` needs a proof manifest: exact Git SHA, tool/image digests, command,
exit status, pass/fail/skip counts, artifact paths. Historical evidence is append-only;
new evidence names the SHA it proves. No transcript claim without its artifact.
