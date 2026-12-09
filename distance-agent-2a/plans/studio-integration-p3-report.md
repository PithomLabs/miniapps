# Studio-integration → P3 consolidated report

**Date:** 2026-12-09. Mandate: autonomous Studio-integration → P3
(miniapps PR #2 merged first; Studio rewire PR second; P3 on green).
P1-later/P2 stayed uncommitted until their authorized merges; P3 stays
uncommitted (no P3 merge authorized). No P4. No production, credentials,
provisioning, model spend, or deploys. No `--admin`, no self-approvals.

## Integration verdict: PASS (both mains verified together)

| Fact | Value |
|---|---|
| Miniapps main | `fed0cc0cf85b747060ff91eca3329cdfb2b00642` (PR #2 merge) |
| Studio main | `b50ae1650fd5989e7ea39fe2fbf1263d934e8b7c` (PR #13 merge) |
| Studio branch tip | `8ec49b03946396dc095c3d55fbe160b5f3b3cd2d` |
| Pin (`.miniapps-pin`) | `sha=fed0cc0…` (exact; `resolve.sh` → cache HEAD verified equal) |

Merge fidelity: `git diff 208db76 fed0cc0` empty (Miniapps);
`git diff 8ec49b0 b50ae165` empty (Studio) — merges byte-identical to
the verified branch tips. Miniapps PR #3 (go-floor comment fixup) open,
owner review pending, blocks nothing.

Cross-repo verification ran on fresh detached worktrees at the two
merge SHAs (no reuse of pre-merge trees):

| Gate | Result |
|---|---|
| Miniapps main: build + test:build + test:unit (17 pkgs) | PASS |
| Miniapps main: mompop 103/15/0, host:test, spec, build, export | PASS |
| Miniapps main: tracker (11 cards) + structure | PASS |
| Miniapps PR #2 CI: build/guard/unit/policy/evidence/GitGuardian | SUCCESS |
| Studio main: `policy:check` | PASS |
| Studio main: `dev:test` full local gate | 1187/0/22 PASS |
| Studio main: `TestGoldenFullLoop` via verified cache (no `miniapps/` dir left, so the leg provably consumed `MINIAPPS_DIR`) | PASS |
| Studio main: `scripts` TestMiniapps\* machinery suite | PASS |
| Studio PR #13 checks | GitGuardian SUCCESS (main workflows dormant — pre-existing) |

One load flake, resolved as flake with evidence: the first post-merge
`dev:test` showed 1186/1/22 (`TestPilotVersionDraining`, a 60s DBOS
drain timeout) while the Miniapps suite ran concurrently; the merged
tree is byte-identical to the branch tree that passed 1187/0/22, the
package passes solo 17/0/0, and a solo full re-run returned 1187/0/22.
No CI runs attach to either merge commit itself (both repos run CI on
PRs; Studio main workflows dormant since Nov-27 — pre-existing).

## P3 verdict: PASS (plan4 gate: schema/migration + contract-compat)

Worktree: `~/Documents/go/worktrees/miniapps-p2-stack` @ `fed0cc0` +
uncommitted P2 stack + P3 (49 changed/untracked entries, uncommitted by
design). All P3 tests run on disposable Docker PG18 (test-db.sh) or
hermetically; zero credentials, zero network beyond the module proxy.

| Card | Scope | Result |
|---|---|---|
| D-P3-01 | Migrations under `distance/core/migrations` | done: 000001–2 relocated byte-identical (sha-verified), 000003–11 new A-12 groups, 000012 seed ledger; pin v12; 22-table inventory + FK-index coverage + uniques green |
| D-P3-02 | Stores at `distance/db/store` | done: tenant-first repos, inline parent checks, OCC debit, pack immutability, inbox/effect convergence; isolation matrix green |
| D-P3-03 | A-10 machine at `distance/db/machine` | done: 12-trigger matrix, exact generation, closed-read-only, 8-way race serialization |
| D-P3-04 | `distance-agent-runtime/v1` | done: 6 tools + envelopes + outcomes + budgets + receipts + reports; golden compat vectors; hermetic |
| D-P3-05 | Item projector at `distance/db/projector` | done: A-15 buckets, pure Build, read-only both directions (import-graph + lie-overwrite) |
| D-P3-06 | Seed v2 + version gate | done: 17-field result, foreign-stamp refusal, db/seed split (test cycle) |
| D-P3-07 | Tx/concurrency proofs | done: 16-row rollback, 16-way debit storm (exact accounting), claim convergence, 64-conv interleave |
| D-P3-08 | Acceptance gate | done: this card; full matrix below |

The four explicit P3 deliverables: (1) `distance-agent-runtime/v1`
with authority classes, timeouts (call `expires_at` + run wall
deadline), idempotency, fencing tokens (generation + tool_call_id +
key), UNKNOWN-with-reconcile-ref semantics; (2) the conversation state
machine with serialized transitions + generation handling; (3) the
`Item` projection contract, read-model-only (import direction + tests);
(4) API versioning (strict v1 pin; negotiation explicitly deferred) +
contract-compatibility tests (golden vectors).

Acceptance matrix (all observed, unmasked exits):

- `test:build` PASS; `test:unit` PASS (all modules, hermetic).
- `test:integration` exit 0: 11 pkgs ok
  (migrations/v1/db/machine/projector/seed/store/fakes×4/local/scripts).
- `test:lifecycle` exit 0 (`distance/local` ok).
- mompop 103/15/0 unchanged; host:test ok; spec digest `82b0459e…`
  (identical to main); build + export ok.
- `evidence:collect`: tracker 28 cards + structure PASS.
- No-P4 audit: River surface is exactly P2's (`MigrateUp` + smoke
  `Insert`); no workers, dispatch, outbox, provider calls, or
  fence-execution paths (grep + import verified).

Key findings during execution (all resolved in-scope):

- `window` is a reserved word: migration 10 failed to parse; the A-12
  column name is kept, always double-quoted (stores + tests comply).
- `TestLatestAvailableFailsClosed` pinned v2 (P2 era); advanced to v12
  with the migration set (its fail-closed purpose intact).
- P3 keeps `distance/core/` free of store imports (data + pure schemas
  only): machine/projector live under `distance/db/` as storage
  mechanics; Core imports them in P4 (owner boundary, strictly kept).
- Closed-read-only needed a machine-only marker writer: markers-first
  broke Reopen, move-first broke SweepClose; `RecordTransitionMark`
  (single audited caller) is the principled fix.
- `db.Seed` moved to `db/seed` (package split): fixtures need
  machine/projector/store whose tests need the runner — one package
  import-cycles in test. `db` keeps the runner only.
- Never pipe gates through `tail` for verdicts (masks exits); the one
  piped re-run was re-executed bare (exit 0 observed).
- `v1` receipt shape grounded in Studio main's `envelope/receipt.go`
  (read, adapted: kinds minus `void`, digests rebound); buckets
  grounded in A-15/plan3 (read first, not invented).
- Vocabularies A-12/A-10/A-11/A-13 do not freeze (ticket/run/notify
  status, buckets, author kinds, availability window) stay open text —
  freezing them would invent contract P3 does not own.

Migration inventory (`distance/core/migrations/`): 000001 tenancy,
000002 users, 000003 contacts, 000004 conversations/messages/events,
000005 tickets, 000006 bookings, 000007 packs, 000008 runs/attempts/
toolcalls, 000009 effects/dedup, 000010 delivery/ledgers, 000011
projection/receipts, 000012 seed ledger. Up-only (lossy drops); down
files nowhere (000001 precedent + A-12).

## Residuals and deferred work (P3 exit state)

- P3 merge needs a future owner decision (mandate named only the
  migration + rewire PRs). P2 + P3 work stays uncommitted in
  `miniapps-p2-stack`.
- Miniapps PR #3 (go-floor comment) awaits owner review (non-blocking).
- `~/.config/miniapp-studio/estimator-neon.dsn` vanished (suspected
  owner cleanup); R3/R4 live legs need a fresh bind (deferred, boxes
  filed, NOT RUN by owner approval).
- Neon/model-spend/live legs untouched (outside mandate).
- t1 `kernel@pseudo-zero` go.mod wart persists (consumer-side pin
  works; upstream re-tag needs owner tag auth).
- E-followup (sandbox cache seeding + toolchain upgrade) still gates
  future sandbox validation of networked trees.
- P4 owns: workflow crash/replay, forced fencing-race execution,
  dead-letter replay op, production debit-retry policy, reopen
  caller-auth, version negotiation, open vocabularies, today-window
  filtering, pagination, deletes/retention sweep.

## Durable paths (all under ~/Documents/go/)

- P2 + P3 work (uncommitted): `worktrees/miniapps-p2-stack/`
  (base `fed0cc0`).
- P3 cards: `worktrees/miniapps-p2-stack/plans/cards/D-P3-*.md`;
  evidence: `worktrees/miniapps-p2-stack/plans/evidence/d-p3-*/`;
  tracker: `worktrees/miniapps-p2-stack/plans/tracker.md`.
- This report:
  `worktrees/miniapps-p2-stack/distance-agent-2a/plans/studio-integration-p3-report.md`.
- P3 code: `worktrees/miniapps-p2-stack/distance/{core/{migrations,runtime/v1},db/{db.go,seed,store,machine,projector}}`.
- Studio rewire branch (merged): `worktrees/studio-p1-rewire/`
  (`distance/p1-rewire` @ `8ec49b0`, PR #13).
- G7 follow-ups (separate, untouched): `worktrees/studio-g7-followup/`.
- Verification trees (detached, read-only post-verdict):
  `worktrees/miniapps-main-verify/` (@ `fed0cc0`),
  `worktrees/studio-main-verify/` (@ `b50ae165`).
- Canonical checkouts (owner-owned; report-only throughout):
  `miniapps/`, `miniapp-studio/`.

---

## Addendum — P2+P3 publication (PR #4, merged 2026-12-09)

This section appends the publication record. Everything above stands
as the original acceptance evidence.

| Fact | Value |
|---|---|
| PR | `https://github.com/PithomLabs/miniapps/pull/4` — Publish accepted Distance P2 + P3 |
| Base | `fed0cc0cf85b747060ff91eca3329cdfb2b00642` (main, unchanged at merge) |
| Validated head | `1992f1fa2403263c033d2f61bda6dc2c6ff80145` |
| Merge commit / main | `76920c2c720bbd4d42275997e897a194b2f803b0` (parents `fed0cc0` + `1992f1f`) |
| Git tree (head == merge) | `3e0f33ae2f91b8bdf1c0c870cde22753b45adc54` |

Commit breakdown on `distance/p2-p3-core-data-model`: `1a07ab0`
feat(p2) local-first foundation (58 files; P2-shared sources copied
read-only from `/tmp/mm` with hash verification) → `05140d8` feat(p3)
domain schema + Core data model, D-P3-01–07 (64 files; migrations
relocated at 100% rename similarity) → `b75df27` docs(p3) acceptance
(D-P3-08 card/evidence, tracker row, this report) → `1992f1f` fix(ci):
audit P2 pool sites in `dsn-guard.sh` (1 file, no behavior change).
Each commit was validated on its exact tree before pushing.

PR CI (head `b75df27`, then `1992f1f`): build, unit, policy, evidence,
GitGuardian SUCCESS. Two events: (1) guard failed on the P2 pool
sites the guard's exact-set allowlist did not yet cover — fixed by
auditing the three sites with verified DSN-hygiene justifications
(short-lived or lifecycle-closed pools, caller-provided DSN, host-only
output, static errors, no DSN bytes in logs); (2) a `setup-task`
GitHub API rate-limit flake on policy — green on re-run. Post-merge CI
(run `48224379508` on `76920c2c`): conclusion `success`, all five jobs
(build, guard, unit, policy, evidence) green.

Merged-tree inventory (verified on a clean checkout @ `76920c2c`):
12 migrations (`000001`–`000012`), 17 P2/P3 cards + 17 evidence dirs,
tracker (28 cards), this report. Tip-vs-source fidelity: the published
tree is byte-identical to the accepted worktree except the reverted
`built_at` regeneration timestamp (digest unchanged).

P4 boundary preserved: River surface is exactly P2's (`MigrateUp` +
smoke `Insert`); no workers, dispatch, outbox, provider calls, or
fence execution; `distance/core/` has zero store imports (re-audited
on the merged tree). Studio pin intentionally remains at Miniapps
`fed0cc0` (no Studio changes in this publication; Studio main still
`b50ae165`).

Outstanding residuals: Neon R3/R4 NOT RUN (owner-deferred); t1
`kernel@pseudo-zero` wart; E-followup deferred; Miniapps PR #3
(go-floor comment) independent and non-blocking; owner checkouts
untouched (report-only); all worktrees preserved. P4 requires a
separate authorization — not started.
