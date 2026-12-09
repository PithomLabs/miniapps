# Plan4 execution progress (common tracker)

Owner GO received 2026-12-08 (P0 agent-side scope). P0 agent-side work is complete
and **APPROVED with no structural blockers**; P0 **FORMALLY EXITED 2026-12-08**
(owner ruling D1–D8, `p0/p0-exit-report.md`). P1-later and P2+ stay locked
behind separate phased GOs — P1-now-complete authorizes nothing further.

| ID | Item | State | Evidence / note |
|---|---|---|---|
| P0-0 | Studio baseline revalidation | APPROVED + REVALIDATED post-G7 | `p0/p0-0-baseline.md`: v0.1.3 intact; origin/main = PR #12 merge `601ea2ac`; v0.1.4 tags live |
| P0-1 | Role 2a amendment draft | APPROVED AS DRAFTED + FILED (D1) | Studio PR #9 merged `08ccb9c`; text live at `plans/vision/roadmap-amendment-02-distance-role2a.md` on Studio `main` |
| P0-2 | Dependency map | APPROVED + RECONCILED post-G7 | `p0/p0-2-dependency-map.md`: River = `t1/river` v0.51.2; kernel/t1/runtime @ v0.1.4 + sdk @ v0.1.3 published, proxy-proven |
| P0-3 | Migration matrix | APPROVED AS RECONCILED (D2) | row 3 executed; rows 1–2 + D2 exception confirmed for P1-later on phased GO |
| P0-4 | Fly6PN installer audit | APPROVED | `p0/p0-4-fly6pn-audit.md`: no license; /48 confirmed; custom-network input exists; HTTPS fallback stays default |
| P0-5 | Connector verification | PARAMETERIZED ACCEPTED (D3); live facts → G3b aftercare | inspection recorded; dashboard paste mandatory before P5/P6/P10 live legs |
| P0-6 | mTLS issuer + CI provider | CONFIRMED (D6) | in-plan scope, GitHub Actions, Core ephemeral CA |
| P0-7 | Budget authority | CONFIRMED (D4) | Role 2b owns cap; Gate 1/2 human; recorded in `p0/p0-7-budget-authority.md` |
| P0-8 | Inventory | APPROVED | `p0/p0-8-inventory.md`: greenfield (no prior distance/ code); studio-ui present; sibling 2b-ui empty → OWNBLOCK-G6(a) |
| P0-EXIT | Formal P0 exit | **FORMALLY EXITED 2026-12-08 (ruling D1–D8)** | G1–G6 resolved, five records accepted, PR #9 merged `08ccb9c`; G3b aftercare open; packet + ruling in `p0/p0-exit-report.md` |
| P1-now | skeleton + CI + tracker + golden + golden-compat | **COMPLETE + MERGED** (`69ea316`) | miniapps PR #1 merged; Studio PR #10 merged; golden builds green, pins sdk v0.1.3 via drift-gated D2 mirror (fork verified byte-identical subset; deletion would regress offline builds — see D-P1-11) |
| P1-later | lane/host migration + mompop CI rewire + specbuild guard | COMPLETE (uncommitted, /tmp/mm) | D-P1-06..11 done: lanes migrated (D2 + drift), tasks/guards moved, Studio rewired + trees removed, all gates green; golden fork retained per D2 (deletion rejected) |
| P2–P13 | Later phases | P2 COMPLETE uncommitted (`/tmp/mm`); P3+ LOCKED | P2 gate green (zero-cred loop, 0 external dials); P3 needs its GO |

**Single source of blocked-state truth:** `p0/todo-owner-actions.md` (G1–G6 closed
with G3b/G7 follow-ups; P0-EXIT declared).
**Delivered this authorization:** G1 filed ([Studio PR #9](https://github.com/PithomLabs/miniapp-studio/pull/9));
G3 inspected (`p0-5-connector-record.md`, →G3b); G5 tags pushed (`p0-g5-tag-record.md`,
sdk live, →G7); G4/G6 recorded; P0-EXIT declared; P1-now executed
([miniapps PR #1](https://github.com/PithomLabs/miniapps/pull/1) CI green,
[Studio PR #10](https://github.com/PithomLabs/miniapp-studio/pull/10) local-proof green).
**Key evidence-forced corrections:** D2 nested-module+mirror pattern (supersedes A-21
flattening/A-03 deletion); §3.1 exception requested merge-gated; golden go floor 1.24.
**Next:** merges DONE (#1, #10, #12, #9); G7 closed; P0-EXIT ruled.
P1-later + P2 EXECUTED uncommitted (`/tmp/mm`: D-P1-06..11, D-P2-01..08,
all green; report: `distance-agent-2a/plans/p1-p2-report.md` in that
tree). Remaining: owner review + merge sequencing (miniapps migration
PR → Studio rewire PR → pin advance), G3b dashboard facts (mandatory
before P5/P6/P10 live legs), then a P3 GO (not requested yet).
Local checkout is behind main (`41329db` vs `69ea316`).
**Post-approval preparation (this turn):** remote state revalidated (4 tags intact,
3 PRs open, #1 mergeable); A-27 P1-later package, A-28 G7 spec (155 files + 5 doc
touchpoints inventoried), A-29 local-gate provisioning proposal with stated coverage
gap, A-30 P2 entry checklist. Backlog extended and exhausted; P2 untouched.

---

## Reconciliation + P4 authorization record (2026-12-09, append-only)

Everything above is preserved as the P0-era historical record. The
following supersedes only the stale status lines (P1-later/P2
"uncommitted", "P3+ LOCKED").

Verified current state (Miniapps `main` @
`7f9e8a181dd8ff8e338eb70d8d76b7b25c5d8d51`; Studio `main` @
`b50ae1650fd5989e7ea39fe2fbf1263d934e8b7c`):

- P0 formally exited (ruling D1–D8, unchanged).
- P1-now merged (miniapps PR #1 @ `69ea316`, Studio PR #10).
- P1-later merged (miniapps PR #2 @ `fed0cc0`; Studio rewire PR #13 @
  `b50ae165`; Studio pin at Miniapps `fed0cc0`).
- P2 merged through miniapps PR #4 (commit `1a07ab0` on that branch).
- P3 accepted and merged through miniapps PR #4 (commits `05140d8` +
  `b75df27`; guard fix `1992f1f`; merge `76920c2c`; tree-SHA-proven
  identical to validated head `1992f1f`).
- P3 publication addendum merged through miniapps PR #5 (main now
  `7f9e8a1`).
- Miniapps PR #3 (go-floor comment correction) remains open,
  independent, and non-blocking.
- P4 owner authorization received 2026-12-09 (`plans/prompt2.md`).
  P4 implementation is now active. P5–P13 are NOT authorized.

Current phase row amendments (the table above keeps its P0-era text):

| P1-later | SUPERSEDED: merged via PR #2 | `fed0cc0` |
| P2 | SUPERSEDED: merged via PR #4 | commit `1a07ab0`, merge `76920c2c` |
| P3 | SUPERSEDED: accepted + merged via PR #4, addendum via PR #5 | report + addendum in `distance-agent-2a/plans/studio-integration-p3-report.md` |
| P4 | ACTIVE (owner GO 2026-12-09) | branch `distance/p4-core-durability`; cards D-P4-01..08 |
| P4 | SUPERSEDED: merged via PR #6 | merge `980a959`; report + remediation + booking-fencing evidence in `plans/evidence/d-p4-08/` |
| P5 | ACTIVE (owner GO 2026-12-09, prompt5) | branch `distance/p5-agent-runtime`; cards D-P5-01..08; P6–P13 unauthorized |
| P5 | D-P5-01..02 done 2026-12-09 | arch + Core agent-service API green (evidence `plans/evidence/d-p5-02/`); D-P5-03 next |
| P5 | D-P5-03 done 2026-12-09 | agent model boundary green (evidence `plans/evidence/d-p5-03/`); D-P5-04 next |
| P5 | D-P5-04 done 2026-12-09 | pinned knowledge loads green (evidence `plans/evidence/d-p5-04/`); D-P5-05 next |
| P5 | D-P5-05 done 2026-12-09 | six tools + boundary green (evidence `plans/evidence/d-p5-05/`); D-P5-06 next |
| P5 | D-P5-06 done 2026-12-09 | turn loop + lifecycle green (evidence `plans/evidence/d-p5-06/`); D-P5-07 next |
| P5 | D-P5-07 done 2026-12-09 | budgets/eval/adversarial green (evidence `plans/evidence/d-p5-07/`); D-P5-08 next |
| P5 | D-P5-08 done 2026-12-09 | acceptance + report + review-ready PR, STOP unmerged (evidence `plans/evidence/d-p5-08/`); P6 unauthorized |
| P5 | PR #7 opened 2026-12-09 | https://github.com/PithomLabs/miniapps/pull/7 from `0eb9b41` onto `980a959`; merge pending owner approval |
