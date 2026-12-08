# A-03 — `third_party/sdk` fork analysis (sharpens P0-3 rows 2–3)

**Date:** 2026-12-08. Method: `diff -rq sdk/ <fork>` + `go.mod` reads, Studio @ v0.1.3.

## What the forks are

- `miniapps/golden-summarizer/third_party/sdk/` and `miniapps/mom-n-pop/third_party/sdk/`
  both declare `module github.com/PithomLabs/miniapp-studio/sdk` (go 1.24).
- `diff -rq` vs live `sdk/` shows **only deletions**: test files (`db_test.go`,
  `refs_test.go`, `run_test.go`, `sdk_test.go`, `signals_test.go`, `task_test.go`,
  `policy/profile_test.go`) and `policy/DESIGN.md`. **Zero production `.go` drift** —
  the forks are byte-identical snapshots of current `sdk/` production sources.
- Wired via `replace miniapp-studio/sdk => ./third_party/sdk` in both example roots.

## SUPERSESSION (2026-12-08): mirrors retained in pinned+drift-gated form

The "delete forks, require published sdk" target is SUPERSEDED by FullLoop evidence:
offline sandbox builds (`GOPROXY=off`, `-mod=mod`) cannot resolve network pins, so
each deployable tree keeps a path-pinned `./third_party/` mirror. The mirror is no
longer a shadow fork: it is proven byte-identical to its pinned upstream version by
`vendor-drift.sh` (version single-sourced from the module's require; canary-tested),
which is strictly stronger provenance than the old sibling-diff gate. Original
dedup design retained below for provenance.

## Dedup target (P1 executes; design fixed here)

1. Delete both `third_party/sdk/` trees at migration time (after content-diff re-verify).
2. Drop both `replace` lines; require published `sdk/v0.1.3` (G5) at the pinned version.
3. Re-run each example's suite; any failure is a publish/packaging defect, not a code
   change — fix by correcting the tag/pin, never by re-forking.
4. P1 CI import-guard forbids future `third_party/<studio-module>` shadow forks
   (allowlist: genuinely third-party code only, with provenance headers).

No license/provenance risk: same-repo snapshot, no foreign code. The risk being retired
is silent future drift, which step 4 prevents structurally.
