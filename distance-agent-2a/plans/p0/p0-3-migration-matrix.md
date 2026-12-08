# P0-3 — Migration Matrix (DRAFT — owner approval required)

**Date:** 2026-12-08 (P0 agent-side execution, plan4 GO). **No move executed.**
Rule: no blanket `mv`; no old-content removal until Studio build/test/CI prove
green against the pinned new location (plan3 §3.2.4).

## Migrate → `PithomLabs/miniapps` (canonical monorepo, P1 creates it)

| # | Old path (Studio @ v0.1.3) | New path | Modules inside | History | Notes / required fixes |
|---|---|---|---|---|---|
| 1 | `miniapps/mom_n_pop/` | `mom_n_pop/` | `mom-pop-miniapps/lane` (root) + `mom-pop-miniapps/estimator` (nested) | preserve via `git mv` sequence | **Must drop absolute `replace miniapp-studio => /home/…`** → pinned published version (P0-2 decision). Flatten estimator into the single `miniapps` module per §3.1, or file the owner exception with justification |
| 2 | `miniapps/mom-n-pop/` | `mom-n-pop/` | `example.local/mom-n-pop` + `example.local/mom-n-pop-host` + `third_party/sdk` (nested) | preserve | Rename to `github.com/PithomLabs/miniapps/…`; flatten host; **deduplicate `third_party/sdk`** against the P0-2 SDK decision (no vendored fork) |
| 3 | `miniapps/golden-summarizer/` | `golden-summarizer/` | `example.local/golden-summarizer` + `third_party/sdk` (nested) | preserve | Same renames + SDK dedup as #2 |

## Stay in Studio (framework, not deployable examples)

| Path | Reason |
|---|---|
| `templates/class-a/`, `templates/class-b/` | Studio-owned authoring inputs for generation/admission |
| `testdata/golden-intent/corpus-v*.json` | hermetic fixtures for Studio tests (§3.2.5) |
| `apps/` | framework lifecycle code, not an example |

## Studio references to update (before old-path removal)

| Reference | Change |
|---|---|
| `server/golden_test.go` (copies `golden-summarizer` tree to scratch) | consume pinned immutable commit/tag of new location; prove `TestGoldenFullLoop` green |
| `store/provision_guard_test.go` (`mom_n_pop/specbuild/main.go` paths) | repoint to pinned ref; prove green |
| `policy/endpoint.go:219,227` (audit allowlist path keys) | move/update entries with the migration; allowlist stays exact |
| `Taskfile.mompop.yml` (`ESTDIR`, `test-db.sh …/mom-n-pop/host`) | repoint or relocate tasks to the miniapps repo Taskfile |
| `Taskfile.op.yml:14`, `README.md`, `docs/v0.1/*` | doc/comment updates (non-blocking for code gates) |

## Acceptance proof (P1 gate)

1. New-location content == old-location content (diff, modulo approved renames).
2. Studio `build + test + CI` green against pinned new-location ref.
3. Old Studio example content removed only after (2); fixtures in §"Stay" untouched.
4. History preserved (no squash-and-drop of example lineage).

**Owner approval of this matrix is a P0-exit item. P1 executes it.**
