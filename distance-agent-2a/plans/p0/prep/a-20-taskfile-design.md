# A-20 — Taskfile surface design (P1/P2 input)

**Date:** 2026-12-08. Grounding: plan3 §13.2 task list; Studio `Taskfile.*.yml`
include pattern (observed: `Taskfile.mompop.yml`, `Taskfile.op.yml`, …). DRAFT —
P1/P2 implement after P0-EXIT + GO. Zero-CLI rule: every repeatable operation is a
task; scripts hold logic, tasks orchestrate; no credentials in args/logs.

## Layout

Root `Taskfile.yml` (includes only) + `Taskfile.dev.yml` (setup/serve/reset) +
`Taskfile.db.yml` (migrate/seed/check) + `Taskfile.test.yml` (all suites) +
`Taskfile.slack.yml` (simulate/verify/live-gate) + `Taskfile.fly.yml`
(plan/preflight/deploy-demo/deploy-prod/network:*) + `Taskfile.neon.yml`
(preflight/test) + `Taskfile.evidence.yml` (collect/tracker-check). `scripts/` holds
implementations; `task --list` is the complete operator surface.

## Canonical tasks (names fixed here; flags at implementation)

`setup` (one guided path: prereqs → Docker PG18 → roles/creds → migrate+seed → fakes →
health+policy → UI link + evidence) · `doctor` (read-only preflight with redaction) ·
`dev:up|down|serve|reset` (reset = safe + scoped-only, refuses outside dev scope) ·
`db:migrate|seed|check` · `test:unit|integration|lifecycle|agent-eval|security|all` ·
`slack:simulate|verify|live` (`live` = owner-authorized gate only) ·
`fly:plan|preflight|deploy:demo|deploy:prod` + `fly:network:doctor|ensure|status|
verify|rotate|revoke` (agent/Studio-operated; A-16 ops) · `neon:preflight|test`
(owner-terminal, branch-scoped) · `evidence:collect` + `tracker:check` (A-18 rules).

## Safety rails (designed in, not bolted on)

- Every task declares its tier: `local` (default, hermetic) | `live` (owner gate) —
  `live` tasks refuse without an explicit authorization env/file handshake.
- Destructive tasks require scope confirmation + print the exact blast radius first.
- All tasks emit proof-manifest fragments into `plans/evidence/` (A-18); `test:*`
  tasks fail closed on infra drift (wrong PG major, dirty tree where pinned).
