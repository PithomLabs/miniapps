# P1-later + P2 consolidated report (executed uncommitted)

**Date:** 2026-12-08. Mandate: owner GO (sequential P1-later → P2).
Worktrees: miniapps `/tmp/mm` @ `69ea316` + uncommitted P1/P2 work;
Studio `/tmp/p1studio` @ `08ccb9c` + uncommitted rewire/removal.
No commits, pushes, merges, tags, credentials, model spend, deploys.
P3 NOT started (GO required).

## P1-later verdict: PASS (acceptance gate met)

| Card | Scope | Result |
|---|---|---|
| D-P1-06 | Lane `mom_n_pop` → D2 module + mirrors | done: 103/15/0 pins hold exactly; Docker 11 pkgs; drift 2/2; byte-diff pure (22 rewrite-only files) |
| D-P1-07 | Host `mom-n-pop` → D2 module + mirrors | done: hermetic + Docker green; drift 4/4; byte-diff pure (7 files); old fork kept as sdk mirror (0 diffs) |
| D-P1-08 | Task surface move + Studio CI rewire | done: 11 tasks moved + green; 8 scripts ported; CI cross-invocation proven (`task --dir`, 103/15/0); Taskfile.mompop.yml deleted |
| D-P1-09 | Guard relocation | done: dsn-guard + spec-guard red-then-green + CI-wired; Studio entries removed; rem-m3 appended; emit test ported (no coverage loss) |
| D-P1-10 | Old-tree removal | done: 109 deletions inventoried; Studio build/vet/dev:test 1187/0/22/hermetic-dual/policy green; stay-list intact |
| D-P1-11 | Golden mirror verification | done: drift green; fork == sdk/v0.1.3; deletion rejected (would regress D2 offline builds) |

Key findings during execution (all resolved in-scope):
- `go 1.24` floor REQUIRED for loop-validated `mom-n-pop` (sandbox
  toolchain is go1.24.13); flattening pulled host code into validation
  scope for the first time (pre-move host/ was invisible to it).
- `server/momnpop_test.go` retired with mechanism proof: the flattened
  graph (mirror go.mods @ 1.27.3) cannot satisfy the 1.24 sandbox, and
  network deps can't resolve offline — loud failures, never silent.
  Restoration path: E-followup (cache seeding + toolchain upgrade).
- `indep-probe.sh` check 1 was inverted by G7 (bare Studio-path
  exclusion matches kernel/t1 now); fixed with the D2 carve-out.
- Export excludes `third_party/` (vendor/ is the single dep mechanism).
- CI rewire verified by mechanism; full CI green lands at merge CI
  (pin cannot cite uncommitted work). Merge order: miniapps migration
  PR → Studio rewire PR → pin advance past the merge.
- Hermetic: 0 failures; 7 unclassified = the pre-existing separate
  allowlist follow-up (dual-verdict proof: clean 449/0 with them).
- Neon legs moved as definitions; live proof stays NOT RUN (stale DSN,
  owner-deferred — unchanged).

## P2 verdict: PASS (acceptance gate met)

| Card | Scope | Result |
|---|---|---|
| D-P2-01 | PG18 lifecycle | done: up/down/status/reset-proof; unique names; file-owned records; kill drill; zero residue |
| D-P2-02 | Migrations + runner | done: tenants/projects/users + river; idempotent + concurrent; db:migrate/check green |
| D-P2-03 | File secrets | done: generated 0600, hygiene (no-logging) proven, idempotent; OpenBao deferred (no implementation exists) |
| D-P2-04 | Seed | done: converges 1/1/1/1; row + payload assertions |
| D-P2-05 | Fakes (slack/model/calendar) | done: 4 pkgs green -race; A-05 exact; 0 socket calls (import audit + strace) |
| D-P2-06 | Setup/doctor | done: fresh 7/7; rerun converges; doctor 6/6 + fault red + redaction proven |
| D-P2-07 | Serve + lifecycle | done: 3 roles healthy; kill/restart converges; supervisor clean; Ctrl-C clean; reset scoped |
| D-P2-08 | Zero-credential gate | done: full loop under empty HOME + GOPROXY=off; 162 connects, 0 external |

Design decisions (agent-owned, within boundaries):
- No new go.mod for foundation (root-module packages; F-STRUCT-01
  untouched, no exception needed). No role-dir code.
- Dev containers carry descriptive labels only (pid-ownership would
  read dead instantly and invite cross-repo reaping — safety-critical).
- t1's `kernel@pseudo-zero` require worked around via explicit kernel
  v0.1.4 pin (MVS override); upstream hygiene needs owner tag auth.
- Full domain tables stay P3; P2 ships tenancy root + river only.

## Residual risks

1. Merge sequencing: miniapps migration PR must land before the Studio
   rewire PR; pin must advance past the migration merge, else Studio CI
   tests golden-era content (mechanism proven; order matters).
2. Separate allowlist follow-up still owns hermetic's 7 skips (needs a
   trivial 407→414 rebase at merge from D-P1-10's stale cleanup).
3. E-followup (sandbox cache seeding + toolchain upgrade) gates any
   future sandbox validation of network-dependent trees.
4. Golden `replace` + D2 mirrors: any sdk/kernel/t1/runtime re-tag
   requires mirror refresh + drift re-proof (mechanical).
5. t1 go.mod `kernel@pseudo-zero` wart (see above).

## Test results index

- Miniapps: test:build/unit, drift, evidence:collect, full CI-check
  replication, mompop tasks (test/spec/host/export), integration (7
  pkgs), lifecycle drills — ALL PASS.
- Studio: build/vet, store/policy/scripts suites, policy:check,
  hermetic dual-verdict, dev:test 1187/0/22, golden 3/3 via migrated
  tree — ALL PASS (7 pre-existing skips excepted, owned elsewhere).
- Proofs: `plans/evidence/d-p1-*/`, `plans/evidence/d-p2-*/` (14 cards).

## Next recommended phase: P3 (needs GO)

Scope per plan4/A-12: full domain schema + Core data model on the P2
foundation (migrations extend 000003+, seed grows, tenancy enforced).
Requires: P1/P2 review + merge sequencing above. Explicitly NOT
started. P3 GO request: authorize P3 data-model implementation per
A-12 (migrations + stores + conformance tests), same autonomy +
restrictions (no credentials/prod/push without separate approval).
