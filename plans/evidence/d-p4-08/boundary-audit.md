# D-P4-08 boundary audit — file ownership classification

Base: Miniapps `main` @ `7f9e8a1`, branch `distance/p4-core-durability`.
Ruling: R-0 option (a) — `distance/` is the canonical tree.
Rule: P4 implements Role 2b only (rule.md). Every changed production
file is classified Role 2b / Shared contract / Test fixture. Any
Role 2a implementation file is a P4 blocker (none found).

## Verdict: PASS

- Role 2a implementation files: NONE (`distance/agent/` absent;
  agent-symbol scan clean — role-guard check 4, PASS).
- Shared contract `distance/core/runtime/v1/`: UNTOUCHED (stdlib-only
  purity re-verified — role-guard check 2, PASS).
- P5–P13 surface: NO symbols or implementations. The strings P5..P13
  appear in production `.go` files only inside `//` doc comments that
  declare what P4 does NOT own (e.g. "P6 owns Slack transport",
  "fake in P4; real wake is P10-gated"). No code, no wiring.
- Fixture direction: production Core imports NO fixture packages
  (role-guard check 3, PASS). The one violation found during D-P4-08
  (`booking.go` importing the P2 calendar fake) was fixed at the
  owning component: Core-owned `Calendar` seam interface in
  `distance/core/adapters/calendar.go`, P2 fake behind a test-only
  shim, vocabulary drift pinned by `TestCalendarSeamVocabulary`.
- River direction: all enqueue paths go through `t1river.Enqueue` /
  `EnqueueTx`; runner built via `t1river.NewRunner`; claims/fencing
  via Kernel pgstore + t1 fencing middleware. Direct `riverqueue`
  surface is confined to the adapter vocabulary every River program
  needs: `Client[pgx.Tx]` handle type, `Worker`/`Job`/`JobArgs`
  interfaces, `InsertOpts`/`UniqueOpts`, `JobCancel`. The only raw
  `client.Insert` in the tree is P2's pre-existing seed smoke
  (`distance/db/seed/seed.go`, untouched by P4).
- No test weakened: `db_test.go` 12→15 asserts the NEW exact
  migration count (13/14/15 added); `schema_test.go` ADDS pinned
  tables (reconcile_records + 8 kernel tables); machine refactor
  splits `Transition` into a delegating wrapper + `TransitionWithStore`
  with identical legality/locking/markers.

## Role 2b — Core execution and authority (new)

- `distance/core/auth/auth.go` (+ doc) — tenant authn context
- `distance/core/intake/intake.go` (+ doc) — transactional inbound
- `distance/core/jobs/` — 6 River arg shapes + queue map
  (`dispatch/execute/notify/poll/reconcile/sweep`, + doc)
- `distance/core/worker/` — 6 workers + runner + adopt/dead-letter/
  seams/wake (+ doc)
- `distance/core/callbacks/callbacks.go` (+ doc)
- `distance/core/reconcile/` — provider seam, engine, P4-owned fake
- `distance/core/authorize/authorize.go` (+ doc)
- `distance/core/budgets/` — spend ledger, gate, limits (+ doc)
- `distance/core/adapters/` — booking executor, webhook sender,
  Core-owned Calendar seam (+ doc)
- `distance/core/migrations/000013_run_lease.up.sql` — run leases
- `distance/core/migrations/000014_reconcile.up.sql` — reconcile records
- `distance/core/migrations/000015_effect_subject.up.sql` — effect subjects

## Role 2b — persistence, accepted `distance/db/` allocation (R-0)

- `distance/db/store/core.go` (new) — run/effect/reconcile stores
- `distance/db/store/core_test.go` (new) — store tests
- `distance/db/store/runs.go` (Δ) — lease/deadline columns
- `distance/db/store/effects.go` (Δ) — subject columns + scans
- `distance/db/db.go` (Δ) — Kernel K1–K8 migrate step
- `distance/db/machine/machine.go` (Δ) — tx-joining transition
- `distance/db/db_test.go` (Δ) — migration count 15 (test)
- `distance/db/schema_test.go` (Δ) — new table pins (test)

## Test fixture / tooling

- `distance/core/*/*_test.go` — all P4 package suites (incl. seam
  shim + fake HTTPS endpoint, both `_test.go`-only)
- `scripts/ci/role-guard.sh` (new, +x) — R-2 boundary guard, CI-wired
- `go.mod` (Δ) — kernel + river promoted direct (already in go.sum;
  zero new modules, zero replaces)

## Shared / planning / evidence (no execution)

- `.github/workflows/ci.yml` (Δ) — role-guard step (R-2)
- `contracts/README.md`, `distance-agent-2b-ui/README.md` (Δ, R-1a)
- `distance-agent-2a/plans/plan4.md` (Δ, OQ3 ruling),
  `plan4-progress.md` (Δ, append-only reconciliation record)
- `distance-agent-2a/plans/adr/0001-effect-authorization-split.md`
  (D-P4-01 split-tx protocol),
  `adr/0002-distance-canonical-tree.md` (R-0 ruling)
- `distance-agent-2a/plans/{prompt2,prompt3,rule}.md` (task prompts +
  standing ownership rule; prompt.md precedent on main)
- `distance-agent-2a/plans/p4-core-durability-report.md` (this phase)
- `plans/cards/D-P4-01..08.md`, `plans/tracker.md` (Δ)
- `plans/evidence/d-p4-01..08/` (per-card proofs + gate transcripts)
- `plans/role-ownership-audit/` (6 audit reports justifying R-0..R-3)

## Deliberately NOT in this PR (left uncommitted, owner-owned)

- `AGENTS.md` — worktree 611-line rewrite EXCLUDED: the canonical
  checkout holds the owner's own uncommitted 94-line workflow
  section; the two must be reconciled by the owner, not merged
  past each other inside the P4 PR.
- `AGENTS_ROLE_BOUNDARIES.md` (new) — beyond R-1a/R-2/R-3 scope;
  held for the same owner reconciliation.
- `distance-agent-2a/plans/roadmap.md` — status snapshot, no
  precedent (progress record is plan4-progress.md); held.
- `distance-agent-2b-ui/codebase.md` — ungoverned explainer note; held.
