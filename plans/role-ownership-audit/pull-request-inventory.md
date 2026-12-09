# Role Ownership Audit — Pull Request Inventory

**Baseline:** `7f9e8a1`. **History shape:** 1 initial commit + 5 PRs, all true merges (2 parents each; no squash, no cherry-picks, no rewrites). No closed-unmerged PRs, no drafts. Author of all PRs: `ibmendoza`.

## PR #1 — P1-now: monorepo skeleton + golden-summarizer migration + CI

- URL: `https://github.com/PithomLabs/miniapps/pull/1` · State: MERGED @ 2026-12-08T14:35:30Z
- Branch: `p1/skeleton-golden` → `main` · Head `41329db` · Merge `69ea316` (parents `f468a8f` + `41329db`)
- Commits: 13 · Files introduced: 115 (59 `distance-agent-2a/` plans, 22 `plans/`, 17 `golden-summarizer/`, 7 `scripts/`, Taskfiles, CI, root docs, `contracts/README.md`, `distance-agent-2b-ui/README.md`, `AGENTS.md`)
- In baseline: yes. Responsibility: repo skeleton, CI/guards, golden example (D2 module + sdk mirror), Distance planning tree, role/contract **scaffolding READMEs** (aspirational placement claims — see `boundary-violations.md` V-01/V-02).

## PR #2 — P1-later: lane/host migration as D2 modules + P0 record reconciliation

- URL: `https://github.com/PithomLabs/miniapps/pull/2` · State: MERGED @ 2026-12-09T01:34:07Z
- Branch: `distance/p1-migration` → `main` · Head `208db76` · Merge `fed0cc0` (parents `69ea316` + `208db76`)
- Commits: 3 · Files introduced: 405 net (192 `mom-n-pop/`, 183 `mom_n_pop/` — overwhelmingly `third_party/` byte-pinned mirrors — plus scripts, 17 P0-record updates, 13 `plans/`, specbuild, Taskfiles, CI touch)
- In baseline: yes. Responsibility: mom-and-pop example lane/host as self-contained D2 modules, P0 reconciliation records, guard relocations. No Distance role implementation.

## PR #3 — Docs: correct Go-floor comments to mirror-forced 1.27.3 reality

- URL: `https://github.com/PithomLabs/miniapps/pull/3` · State: OPEN (CI green at head `4ed9232`; MERGEABLE, awaiting human review)
- Branch: `distance/go-floor-comments` → `main` · Original head `bfe426b`; refreshed `4ed9232` = merge of current `main` (`7f9e8a1`) + comment updates
- Files vs baseline: exactly 3 (`mom-n-pop/go.mod`, `mom_n_pop/go.mod` comment-only; `plans/tracker.md` 1 footer line)
- In baseline: no (pending). Responsibility: documentation corrections only; no role impact. Independent and non-blocking.

## PR #4 — Publish accepted Distance P2 + P3: local-first foundation and Core data model

- URL: `https://github.com/PithomLabs/miniapps/pull/4` · State: MERGED @ 2026-12-09T03:54:10Z
- Branch: `distance/p2-p3-core-data-model` → `main` · Head `1992f1f` · Merge `76920c2` (parents `fed0cc0` + `1992f1f`; tree-SHA-proven identical to head)
- Commits: 4 (`1a07ab0` P2 foundation, `05140d8` P3 implementation, `b75df27` P3 acceptance, `1992f1f` dsn-guard audit fix)
- Files introduced: 106 net (62 `distance/`, 35 `plans/`, 9 `scripts/`, 2 reports, Taskfiles, `go.mod`/`go.sum`, `.gitignore`)
- In baseline: yes. Responsibility: **the entire Distance Role 2b implementation** (P2 local-first infra + P3 Core data model: migrations, stores, machine, v1 contract, projector, seed, fakes, local servers), all under `distance/` with paths documented in the accepted P3 report and PR description.

## PR #5 — Docs: P3 publication addendum for PR #4

- URL: `https://github.com/PithomLabs/miniapps/pull/5` · State: MERGED @ 2026-12-09T04:05:56Z
- Branch: `distance/p3-publication-addendum` → `main` · Head `b20727c` · Merge `7f9e8a1` (parents `76920c2` + `b20727c`)
- Commits: 1 · Files: 1 modified (`distance-agent-2a/plans/studio-integration-p3-report.md`, pure append)
- In baseline: yes (it IS the baseline tip). Responsibility: publication record only.

## Pre-history

- `f468a8f` "Initial commit" (sole pre-PR commit; contributes `LICENSE` to the baseline).
