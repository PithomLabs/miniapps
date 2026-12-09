# P0-0 — Studio Baseline Revalidation Record

**Date:** 2026-12-08 (P0 agent-side execution, plan4 GO)
**Method:** read-only `git`/`gh` probes against `/home/chaschel/Documents/go/miniapp-studio` + `origin`.

## Resolved facts

| Item | Value |
|---|---|
| Origin `v0.1.3` tag object | `a9764b7bf928f2b481c94eda3b36ac9d3d04ceec` (annotated) |
| Origin `v0.1.3` peels to | `e3710849b7bf1f294a7c67d348a5dbf3467211c6` |
| Local `v0.1.3` | annotated, peels to `e3710849` — **AGREES with origin** |
| `origin/main` | `3b92290ce91742c3e2ceb7e08f94382a7699eb3e` = **Merge PR #8** (`vision-v2.2` → `main`) |
| `origin/main` vs `v0.1.0` (6679486) | fast-forward (no rewrite) |
| `origin/main` tree vs `v0.1.3` tree | **identical** (`git diff e3710849 3b92290` empty — merge added no content) |
| `origin/vision-v2.2` | **absent** — branch merged via PR #8 then deleted from origin; local remote-tracking ref `origin/vision-v2.2 @ e3710849` is stale |
| Origin branches | `main` only (plus tags `v0.1.0`–`v0.1.3`, all annotated, peels verified) |
| PRs #3–#8 | all **MERGED** (#8: "test-suite green (PG16 removal), prompt80 delivery, peer worktree publish") |
| `1239434` (review's reference) | = `v0.1.1` (PR #5 head) — superseded, kept for provenance only |

## Divergence disposition (plan4 Decision 2)

The review's expectation ("verify v0.1.3 resolves to `origin/vision-v2.2 @ 1239434`")
is **recorded as diverged, not an error**: `1239434` is v0.1.1-era; the branch has
since been merged to `main` and deleted. No silent substitution was made.

## Canonical baseline (Addendum D)

- **Tagged baseline:** `PithomLabs/miniapp-studio@v0.1.3` → `e3710849`. Immutable; never moved.
- **Live baseline:** `origin/main @ 3b92290`, content-identical to `v0.1.3`.
- P1–P13 resolve dependencies against `v0.1.3`; the live `main` pointer is re-checked
  at each phase gate. Any future main/v0.1.3 content divergence is recorded before use.

## W0 / Phase 0–5 revalidation (plan3 §16 sequencing rule)

- `plans/vision/todo.md` (2026-12-06 reconciliation): Phase 0 = **AGENT-COMPLETE +
  TECH-PROVEN (12/12), OWNER-GATED (V2P0-13 pending); overall NOT complete** —
  V2P0-13 = owner edits own agent's MCP config (owner-terminal, still open).
- Consequence for Distance: agent-side Studio convergence is proven; **no Distance
  phase may assume owner gates (V2P0-13 or any P0 owner item) are closed**.
  Distance P0 proceeds in parallel without destabilizing the Studio track; shared
  files stay untouched.

## Evidence

Commands (all read-only; one `git fetch` of remote refs only, no branch/tag writes):
`git ls-remote origin` (full), `git fetch origin refs/tags/v0.1.3` + `FETCH_HEAD`
peel, `git fetch origin refs/heads/main` + `merge-base --is-ancestor`,
`git diff --stat e3710849 3b92290`, `gh pr list --state all`, `git reflog` of
tracking refs, `plans/vision/todo.md` lines 10–84.

## Revalidation (2026-12-08 post-G7; original above retained as history)

| Item | Value |
|---|---|
| `v0.1.3` tag object / peel | `a9764b7…` / `e3710849…` — UNCHANGED (immutable ✓) |
| `origin/main` | `601ea2ac` = **Merge PR #12** (G7 rename). Parents `9cb87065` (Merge PR #11) + `2b1b3c79` (G7); merged tree == G7 tree |
| Since `3b92290` | PR #10 merged (`7b14d5c`, golden-compat rewire), PR #11 merged (`9cb8706`, miniapps pin), PR #12 merged (`601ea2ac`, G7) |
| `v0.1.4` tags | `kernel/t1/runtime/v0.1.4` present, all annotated, all peel to `2b1b3c79` (see `p0-g5-tag-record.md`) |
| Origin branches | `main` + `distance/amendment-02` (PR #9, open) only; `g7-module-rename`, `distance/a29-miniapps-pin` deleted post-merge; `vision-v2.2` still absent |
| Studio PR #9 | OPEN, no reviews (amendment text claims owner approval-as-drafted; merge unauthoritized) |
| Canonical baseline | Tagged `v0.1.3` immutable; live `origin/main @ 601ea2ac`. P1+ pins: kernel/t1/runtime @ v0.1.4, sdk @ v0.1.3 |
