# A-21 — P1 work package (execution-ready spec; runs after P0-EXIT + phased GO)

**Date:** 2026-12-08. Composes: P0-3 matrix + A-02/A-03 + A-18/A-19/A-20. This spec is
complete preparation — executing any step is P1 implementation (phase-gated, NOT done here).

## Step 1 — Initialize the monorepo (needs: P0-EXIT)

Create `PithomLabs/miniapps` content per plan3 §3.1: root `go.mod`
(`module github.com/PithomLabs/miniapps`), `Taskfile.yml` + includes (A-20),
`AGENTS.md`, `README.md`, `plans/tracker.md` + `plans/cards/` (A-18),
`.github/workflows/ci.yml` (A-19). One module; no nested `go.mod` except G2-approved
exceptions. First commit: skeleton + CI green on empty tree (proves the gate before content).

## Step 2 — Migrate example 1: `mom_n_pop` (needs: G2 + G5 tags published)

`git mv`-style history-preserving move to `mom_n_pop/`; drop the absolute
`miniapp-studio` replace → root pseudo-pin (A-02); drop estimator's relative
kernel/t1 replaces → `kernel/v0.1.3` + `t1/v0.1.3` pins; flatten estimator into the
root module (or file the G2 exception with justification); update `Taskfile.mompop.yml`
refs (Studio side, same change window). Prove: example suite green in new home.

## SUPERSESSION (2026-12-08, proven by FullLoop failure on the flattened tree)

Step 3's "flatten into the root module" is SUPERSEDED by the D2 pattern: each
deployable example is a self-contained nested module (repo-prefixed path) with a
path-pinned SDK mirror proven byte-identical to its pinned upstream by
`vendor-drift.sh`. Rationale: Studio sandbox validation builds each tree standalone
with `GOPROXY=off` + `GOFLAGS=-mod=mod` (go1.24.13, GOTOOLCHAIN=local) — flattened
members cannot build there and `vendor/` is ignored under `-mod=mod`. Requires the
plan3 §3.1 exception (requested merge-gated on miniapps PR #1). Lane/host follow D2
after G7. Original step text retained below for provenance.

## Step 3 — Migrate examples 2–3: `mom-n-pop`, `golden-summarizer` (needs: G2 + G5)

Move + rename `example.local/…` → `github.com/PithomLabs/miniapps/…`; delete both
`third_party/sdk` forks after byte-diff re-verify (A-03) and pin `sdk/v0.1.3`;
drop all relative replaces → published pins (`kernel`, `t1`, `runtime`, root pseudo);
flatten `host/` or exception it. Prove: both suites green.

## Step 4 — Rewire Studio references (same window as steps 2–3)

`server/golden_test.go` (scratch-copy → pinned new-location ref),
`store/provision_guard_test.go` (specbuild paths), `policy/endpoint.go:219,227`
(allowlist keys), Taskfile + doc refs (P0-3 table). Prove: full Studio build + test +
CI green against the pinned new location.

## Step 5 — Remove old Studio example content (needs: step 4 green)

Delete ONLY after step-4 proof is filed. `templates/`, `testdata/golden-intent/`,
`apps/` stay untouched (P0-3 "stay" list). Final: P1 gate evidence pack
(matrix rows × content-diffs × green runs) + tracker cards closed with proof.

## Rollback

Every step is a separate commit; any red step reverts its commit without touching
other steps. Old Studio content is the fallback until step 5 lands.

## Reconciliation (2026-12-08 post-G7; steps above retained, statuses corrected)

- **Step 1 EXECUTED:** miniapps PR #1 merged (`69ea316`): root module,
  Taskfiles, AGENTS.md/README, `plans/tracker.md` + cards, CI — all on main.
- **Step 2 PENDING (P1-later):** pins are now `kernel/t1/v0.1.4` (v0.1.3
  kernel/t1 are inert — never pin them). The "absolute
  `miniapp-studio` replace" is already gone (current estimator
  go.mod carries only relative `../../../t1|kernel` replaces with
  post-G7 paths — verified on Studio `main`); drop those for the
  v0.1.4 pins. Flatten-vs-D2 follows the SUPERSESSION above.
- **Step 3 SPLIT:** golden half EXECUTED (moved, renamed, builds green);
  residual: drop golden's `third_party/sdk` replace (fork proven a
  byte-identical subset of published `sdk/v0.1.3` — safe one-line
  P1-later item). mom-n-pop half PENDING with v0.1.4 pins.
- **Step 4 PARTIAL:** `server/golden_test.go` row DONE (Studio PR #10,
  merged); specbuild/guard/allowlist/Taskfile rows PENDING with the
  lane/host moves. `sdk/v0.1.3` pin unchanged throughout.
- **Step 5 PENDING** (needs step-4 green on the moved rows).
- **§3.1 exception:** D2 nested-module shape proven by golden FullLoop;
  formal exception grant rides with the G2 ruling (see exit report).
