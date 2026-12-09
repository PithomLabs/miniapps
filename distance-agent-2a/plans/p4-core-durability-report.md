# P4 Core durability and effects — consolidated report

**Date:** 2026-12-09. Mandate: autonomous P4 execution per
`distance-agent-2a/plans/prompt2.md` (owner GO 2026-12-09) on branch
`distance/p4-core-durability` from Miniapps `main` @ `7f9e8a1`,
ending in a review-ready PR and STOP at human approval. Predecessor:
role-ownership audit per `prompt3.md` + `rule.md` (verdict PASS WITH
REMEDIATIONS; placement ruled R-0 option (a) `distance/`; R-1a/R-2/R-3
executed, R-4 relocation NOT authorized). No P5. No production,
credentials, provisioning, model spend, or deploys. No `--admin`,
no self-approvals, no force-push.

## Verdict: PASS (review-ready; merge awaits human approval)

| Fact | Value |
|---|---|
| Base | Miniapps `main` @ `7f9e8a1` (PR #5 merge) |
| Branch | `distance/p4-core-durability` (from verified `7f9e8a1`) |
| Commits | C1 placement remediation (R-0..R-3) + C2 P4 implementation |
| Studio pin | stays at `fed0cc0` (no advance authorized) |
| PR #3 | still open, independent, non-blocking |

## What P4 built (Role 2b only)

| Card | Content | Evidence |
|---|---|---|
| D-P4-01 | Transaction-boundary proof; ADR-0001 split-tx protocol (K6 claims pool-bound, provider calls never under row locks) | `plans/evidence/d-p4-01/boundary-proof.json` |
| D-P4-02 | Transactional intake + outbox; migration 000013 run leases; Kernel tables in `Migrate`; store extensions | `plans/evidence/d-p4-02/intake-proof.json` |
| D-P4-03 | Six River workers + runner + replay + wake fakes via t1 adapter | `plans/evidence/d-p4-03/worker-proof.json` |
| D-P4-04 | Idempotent callbacks + reconciler; migration 000014; adopt-path fix | `plans/evidence/d-p4-04/callbacks-proof.json` |
| D-P4-05 | Authorizer + generation fencing; forced-takeover race green | `plans/evidence/d-p4-05/fencing-proof.json` |
| D-P4-06 | Multi-scope atomic spend, gate, raise/resume; EnsureLedger tx-abort fix | `plans/evidence/d-p4-06/budgets-proof.json` |
| D-P4-07 | Booking + webhook adapters; migration 000015 effect subjects | `plans/evidence/d-p4-07/adapters-proof.json` |
| D-P4-08 | Acceptance matrix + boundary audit + this report + PR | `plans/evidence/d-p4-08/acceptance-proof.json` |

Supporting records: R-0 ruling in
`distance-agent-2a/plans/adr/0002-distance-canonical-tree.md`, OQ3
amendment in `plan4.md`, six audit reports in
`plans/role-ownership-audit/`, ownership classification in
`plans/evidence/d-p4-08/boundary-audit.md`.

## Acceptance evidence (all observed in-session, PG18)

| Gate | Result |
|---|---|
| `task test:build` | PASS |
| `task test:unit` (hermetic `-race`) | PASS, 34 packages |
| `task test:integration` (disposable Docker PG18) | PASS, 20 packages, 0 skips, container reaped |
| `task test:lifecycle` (kill/restart + supervisor) | PASS, container reaped |
| Named matrix pass (29 cases → 101 tests, `-v`) | 101 PASS, 0 fail, 0 skip |
| CI guard job replicated locally (allowlist, replaces, third_party, internal-imports, vendor-drift all IDENTICAL, dsn-guard, spec-guard, role-guard, taskfile wiring) | all zero |
| `task evidence:collect` | PASS, 36 cards + structure |
| Secret scan (CI form) | clean |
| Fresh-checkout validation at tested SHA | PASS (see below) |
| PR CI (build/guard/unit/policy/evidence) | (watched; recorded in review packet) |

PG18 proof: pinned digest `postgres@sha256:0115…` in
`scripts/runtime/test-db.sh` + `dbctl` major-`18` refusal; every DB
leg ran against it. P2/P3 regression: all P2/P3 suites green
unmodified in the same runs; no weakened tests, no new skips.

Defects found and fixed inside the phase (not waived): tx-abort
poisoning via in-tx duplicate keys → conflict-free `EnsureLedger`;
global inbox-dedup PK collisions → unique test event IDs; data race
on fake counters → atomics; and in D-P4-08, production `booking.go`
importing the P2 calendar fake → Core-owned `Calendar` seam
interface with the fake behind a test-only shim
(`TestCalendarSeamVocabulary` pins the vocabulary).

## Boundaries held

- Ownership: every changed production file classified Role 2b /
  Shared / Test fixture; zero Role 2a implementation files;
  `distance/agent/` absent; v1 contract untouched (stdlib-only).
- No P5–P13 symbols: the strings appear only in `//` comments
  declaring non-ownership.
- River only via the t1 adapter for enqueue/runner/claims/fencing;
  direct `riverqueue` surface confined to handle types and the
  Worker/Job vocabulary.
- Left uncommitted deliberately: the worktree `AGENTS.md` rewrite
  (canonical checkout holds the owner's own uncommitted workflow
  section — owner reconciles), `AGENTS_ROLE_BOUNDARIES.md`,
  `roadmap.md`, `codebase.md`.

## Residuals and deferred work

- Refused-after-execution provider orphans need a future audit sweep.
- Live provider adapters + real notification bodies/attestations
  arrive with later phases (P4 seams are fake-only by design).
- Neon/model legs untouched (owner-terminal only).
- PR #3 (go-floor comment) still open and non-blocking.

## Durable paths

Implementation: `distance/core/{auth,intake,jobs,worker,callbacks,
reconcile,authorize,budgets,adapters}/`,
`distance/core/migrations/000013..15`,
`distance/db/{db.go,store/core.go,store/{runs,effects}.go,
machine/machine.go}` (Δ). Guards: `scripts/ci/role-guard.sh`,
`.github/workflows/ci.yml` (Δ). Cards + tracker: `plans/cards/
D-P4-0[1-8].md`, `plans/tracker.md` (Δ). Evidence:
`plans/evidence/d-p4-0[1-8]/`. Audit + ADRs:
`plans/role-ownership-audit/`,
`distance-agent-2a/plans/adr/000[12]*`. Prompts + rule:
`distance-agent-2a/plans/{prompt2,prompt3,rule}.md`.
