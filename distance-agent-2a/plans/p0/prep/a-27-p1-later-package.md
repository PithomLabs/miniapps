# A-27 — P1-later work package (lane/host migration spec; executes after G7)

**Date:** 2026-12-08. Grounding: P0-3 matrix, A-02 import audit, D2 pattern (proven by
golden), G7 inventory. SPECIFICATION ONLY — OWNBLOCK-G7 is now CLOSED and
all cited merges are done (miniapps #1, Studio #10/#11/#12); execution waits
only on the P1-later phased GO. Pins updated: kernel/t1/runtime @ v0.1.4
(sdk @ v0.1.3 unchanged); see A-21 reconciliation for the per-row status.

## Module shapes (D2 applied per tree)

**mom_n_pop → ONE module `miniapps/mom_n_pop`** (flatten `estimator/go.mod`; keep
`estimator/` as a subdir — import rewrite is prefix-only:
`mom-pop-miniapps/estimator/X` → `miniapps/mom_n_pop/estimator/X`).
- Service surface: `estimator/` (main, server, worker, 8 pkgs) + `estimator/testdata`.
- Mirrors (path-pinned, drift-gated): kernel, t1, sdk — versions = post-G7 tags.
- `spec/` (4 data files, no Go) moves as files; specbuild reads it relatively —
  verify path resolution post-move.
- `specbuild/main.go` (tool importing root genbuild/geninput/spec): CANNOT mirror root
  (too big) and CANNOT take network pins inside a validated tree (offline sandbox).
  → **split into second module `miniapps/mom_n_pop_specbuild`** (tooling, network
  pins allowed, explicitly OUT of sandbox-validation scope, documented). Its `go test`
  runs in miniapps CI (online) only.
- `plans/`, `NOTE-m2-estimator.md`, `PLAN.md`: move as docs. Lane `Taskfile.yml`:
  task bodies merge into the miniapps surface (A-20 + mompop lane tasks); file deleted.
- drift-gate extension: allowlist format v2 `moddir upstream1,upstream2,…`
  (multi-mirror per module); `vendor-drift.sh` loops entries (implement at execution).

**mom-n-pop → ONE module `miniapps/mom-n-pop`** (flatten `host/go.mod`; keep `host/`
as subdir; rewrite `example.local/mom-n-pop-host` + `example.local/mom-n-pop` prefixes).
- Mains coexist legally: root `main.go` (shell) + `host/main.go` (executor); `ops/` lib stays.
- Mirrors: kernel, t1, runtime, sdk @ post-G7 tags (host imports all four).
- `miniapp.json`, root README, `ops/` move as files. Delete `third_party/` old fork
  AFTER new mirrors verified (same byte-diff discipline as golden).

## Studio-side rewiring (same window, separate reviewable commits)

1. `policy/endpoint.go:219,227` entries → relocate to a miniapps-side DSN-path guard
   (new CI check or policy file in miniapps); Studio entries removed with pointer comment.
2. `provision_guard_test.go` specbuild allowlist + positive control → remove (file left
   the repo); V4-F1 consumer record §2 updated to the new location (doc edit in the
   remediation supplement, plan-immutable).
3. `Taskfile.mompop.yml`: tasks move to miniapps; Studio CI invokes them via a pinned
   miniapps checkout (see A-29 mechanism, extended to CI with `.miniapps-pin` file).
   `task mompop:test` countcheck pins (103/15) re-verified post-move — identical
   expected; any delta investigated, never blindly updated.
4. `Taskfile.op.yml:14` comment + `README.md` + `docs/v0.1/*` non-historical refs updated
   (release records untouched).
5. Old-tree removal ONLY after: new-home suites green + Studio compat legs green
   (same A/B/C discipline as D-P1-04) + Studio CI green on the PR.

## Acceptance (extends A-21 step 5)

Per-tree: byte-diff (minus approved deltas) + new-home suite parity + sandbox FullLoop
equivalent where applicable + drift gates green + Studio compat legs green. No
adm./policy semantic change ships without its suite green (G7 already proved the base).
