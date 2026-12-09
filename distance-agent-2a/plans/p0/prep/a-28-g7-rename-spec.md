# A-28 — G7 rename execution spec (EXECUTED 2026-12-08 as Studio PR #12)

**Date:** 2026-12-08. Goal: make `kernel`/`t1` resolvable as `miniapp-studio/kernel`
and `miniapp-studio/t1`, then cut fresh tags. Mechanical + verified; zero API change.
**Outcome:** executed as Studio commit `2b1b3c79`, merged `601ea2ac`;
tags `kernel/t1/runtime/v0.1.4` cut (all peel `2b1b3c79`), proxy-resolution
proven with no replaces (see `p0-g5-tag-record.md`). Spec body below retained
as the executed plan; authoritative inventory was Studio
`plans/prompt_g7/g7report.md` (239 files incl. R1/R2/R3 hand-edits — this
doc's pre-execution estimate differs and is not corrected retroactively).

## Scope (exact inventory @ e3710849; regenerate with the same greps at execution)

- Module lines: `kernel/go.mod`, `t1/go.mod` (`module` directives only).
- Go imports to rewrite (`miniapp-kernel/` → `miniapp-studio/kernel/`,
  `miniapp-t1/` → `miniapp-studio/t1/`): 92 prod files (kernel 29 self, t1 5, runtime 18,
  miniapps 19, admit fixtures 21) + 63 test files. Includes intra-module self-imports
  (same mechanical sed; no semantic change).
- Policy-semantic strings (NOT mechanical-only — review each): `admit/admit.go:1129`
  `kernelModule` const, `policy/deps.go:87` module allowlist entry, `allow_modules`
  manifests in `cmd/studio/appreview_test.go`, `admit/summary_test.go`,
  `admit/coverage_test.go`, `testrun/crash_test.go` (+ any mates the grep finds).
- go.mod requires/replaces: `runtime/go.mod`, `t1/go.mod`,
  `miniapps/mom_n_pop/estimator/go.mod`, `miniapps/mom-n-pop/host/go.mod`, root
  `go.mod` (replace lines), ~25 `admit/testdata/**/go.mod` (+ `.stubs/**/go.mod`).
- Docs/tasks: `AGENTS.md:84`, `kernel/README.md:4` (fulfills its "placeholder path"
  note — quote it in the commit), `api/IMPLEMENTATION_PLAN.md`, `Taskfile.t1.yml`.
  `docs/v0.1/*` release records: DO NOT rewrite (record as known-stale refs).
- Explicitly NOT in scope: `sdk`/`runtime` paths (already prefixed ✓), `kernel/v0.1.3`
  + `t1/v0.1.3` + `runtime/v0.1.3` tags (left inert; never moved/deleted).

## Procedure (single Studio branch, unmerged until owner release decision)

1. `sed` the two module paths across the inventoried `.go`/fixture files (exact
   strings above; no regex cleverness). Update the go.mod module/require/replace lines.
2. Hand-edit the policy-semantic strings (admit const, policy allowlist, manifests).
3. Update the 4 doc/task files. `go mod tidy` in root + kernel + t1 + sdk + runtime +
   estimator + host + every fixture module with a go.mod (script it; fail closed).
4. Proof: FULL Studio local gate green (`task dev:test`), both nested-module gates,
   mompop suites, hermetic + parity gates — same bar as any Studio change.
5. Tag: `kernel/v0.1.4`, `t1/v0.1.4`, `runtime/v0.1.4` (patch bump: mechanical rename,
   no API change — owner confirms the versioning as part of G7) from the rename commit;
   verify peels + `go list -m` resolution + a scratch consumer tidy (G5 proof repeated).
   Root pseudo-pin unchanged in mechanics (new SHA).

## Unlocks

P1-later lane/host migration (A-27), runtime consumption, P2+ Core builds on
`t1/durable` + `t1/river` + kernel. Closes OWNBLOCK-G7.
