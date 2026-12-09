# Role Ownership Audit — File Ownership Matrix

**Baseline:** `7f9e8a1` (627 tracked files, all covered below).
**Grouping rule (stated, not hidden):** homogeneous sets share one row with exact counts (mirrors per module, migrations, cards/evidence per phase, tests beside their package); everything with a distinct responsibility gets its own row. A coverage script verified every baseline path matches exactly one row.
**Placement standard:** `plan3.md` §3.1 (architecture authority: `distance/{contracts,agent,core,ui,…}`, Role 2b = `distance/core`) governs ownership; prompt3 §2's competing `distance-agent-2b-ui/` + `contracts/` placement is flagged per-row as CONTESTED wherever the two disagree — see `boundary-violations.md` V-01/V-02 and the required owner ruling in `remediation-plan.md`.

## Root, CI, and process infrastructure

| File path | Origin | Current responsibility | Correct owner | Current placement | Evidence | Dependencies | Recommended action | Priority |
|---|---|---|---|---|---|---|---|---|
| `LICENSE` | init `f468a8f` | License text | Infrastructure | Correct | No code | None | Retain | Low |
| `.gitignore`, `README.md`, `AGENTS.md` | PR #1 | Repo docs and agent instructions | Infrastructure | Correct | Docs only (note: canonical checkout holds an uncommitted AGENTS.md workflow section; not in baseline) | None | Retain | Low |
| `go.mod`, `go.sum` | PR #1, extended PR #4 | Single root module `miniapps`; P2/P3 deps (t1, pgx, migrate, river) | Infrastructure | Correct | `structure-check.sh` pins module path; plan3 §3.1 single-module rule | Pinned Studio/upstream modules | Retain | Low |
| `Taskfile.yml`, `Taskfile.{test,evidence,mompop,dev,db}.yml` | PR #1 (root/test/evidence/mompop), PR #2 (mompop), PR #4 (dev/db/test legs) | Task-first operator surface; local vs owner-gated live tiers | Infrastructure | Correct | Orchestration only; audited by CI wiring check | `scripts/` | Retain | Low |
| `.github/workflows/ci.yml` | PR #1, touched PR #2 | build/guard/unit/policy/evidence jobs | Infrastructure | Correct | Green on baseline; guard enforces allowlists, drift, dsn/spec guards | Taskfiles, scripts/ci | Retain | Low |
| `scripts/ci/*` (9 files: guards, countcheck, tracker/structure checks, test-all, allowlists) | PR #1, extended PR #2/#4 | CI gates and repo integrity checks | Infrastructure | Correct | Executed by CI; `dsn-guard.sh` gained audited P2 pool sites via PR #4 fix commit | Repo tree (read-only) | Retain | Low |
| `scripts/dev/*` (5), `scripts/runtime/test-db.sh`, `scripts/mompop/*` | PR #2 (mompop/runtime), PR #4 (dev/, test-db.sh legs) | Dev lifecycle, disposable PG18 harness, mompop ops | Infrastructure | Correct | Local/dev/test tooling; test-db reaps containers (no sprawl) | Docker, task | Retain | Low |
| `scripts/emit_test.go` | PR #2 | Harness test | Infrastructure | Correct | Tests scripts, no business logic | scripts | Retain | Low |
| `plans/tracker.md`, `plans/cards/*` (28: 11 P1 + 9 P2 + 8 P3), `plans/evidence/**` | PR #1–#4 per phase | Work tracking, cards, proof manifests | Infrastructure | Correct | A-18 schema; `tracker-check.py` green (28 done at baseline) | Referenced code SHAs | Retain | Low |

Note: P4 cards, the ADR-0001 draft, and prompt/rule working inputs exist only as uncommitted P4-branch work, not in baseline `7f9e8a1`. They are out of audit scope except as noted pending work.

## Role directories and contracts area (docs only at baseline)

| File path | Origin | Current responsibility | Correct owner | Current placement | Evidence | Dependencies | Recommended action | Priority |
|---|---|---|---|---|---|---|---|---|
| `contracts/README.md` | PR #1 | Scaffolding doc claiming v1 contract will live under `contracts/` | Shared Contract (doc) | CONTESTED (stale + contradicted) | Zero `.go` files under `contracts/`; v1 actually merged at `distance/core/runtime/v1/`; "no contract files exist" now false; plan3 §3.1 sketches `distance/contracts/` | None | Remediate: owner ruling + amend doc (V-01) | High |
| `distance-agent-2b-ui/README.md` | PR #1 | Scaffolding doc claiming Core implementation belongs in this dir | Role 2b (doc) | CONTESTED (aspiration vs reality) | Dir holds only this README; all 2b implementation merged under `distance/` per plan3 §3.1; OQ3 still open (planning-split only) | None | Remediate: owner ruling + amend doc (V-02) | High |
| `distance-agent-2a/README.md`, `distance-agent-2a/plans/**` (~60 files) | PR #1, extended PR #2/#4 | Role 2a definition + all Distance planning (plan3/4, handbook, P0 records, A-## designs, reports) | Role 2a (definition) + Infrastructure (planning) | Correct | Zero `.go` files; plans are phase docs, not role implementation (rule.md itself: folder name ≠ role assignment) | None (docs) | Retain; do not mistake plans for 2a code | Low |

## Distance Core (Role 2b implementation — merged via PR #4)

| File path | Origin | Current responsibility | Correct owner | Current placement | Evidence | Dependencies | Recommended action | Priority |
|---|---|---|---|---|---|---|---|---|
| `distance/core/migrations/000001–000012.sql` + `migrations.go` (13) | PR #4 C1 (000001–2, P2) + C2 (000003–12) | A-12 domain schema; Core-owned SQL, embed FS only | Role 2b | Correct per plan3 §3.1 (`distance/core/`); CONTESTED per prompt3 §2 (see ruling) | Schema + FK/index discipline; no Go logic; applied by `db.Migrate`, tested conformance | None (SQL) | Retain | Low |
| `distance/core/runtime/v1/*` (6: doc, envelope, tools, outcomes, receipts, budgets + compat_test) | PR #4 C2 (D-P3-04) | Versioned six-tool runtime contract, strict validation, golden compat vectors | Shared Contract | Correct in responsibility; location CONTESTED (`distance/core/runtime/v1/` vs `contracts/` vs plan3 `distance/contracts/`) | **Proven:** imports stdlib only (`bytes,encoding/json,errors,fmt,time`); no DB/River/provider/execution surface; exactly 6 tools asserted; unknown-field/version/expiry refusal tested | None internal | Retain; location folds into owner ruling (V-03, low) | Medium |
| `distance/db/{db.go,doc.go,db_test.go,schema_test.go,cmd/dbctl/main.go}` | PR #4 C1 (P2) + C2 (P3 repoint) | Migrate runner (SQL+river), schema conformance tests, dbctl CLI | Role 2b | Correct per plan3 §3.1 + owner-approved P3 boundary (`db/store` accepted; Core imports stores in P4) | Runner only; DSN hygiene (host-only output); dsn-guard-audited `db.go` pool site | `core/migrations` FS, t1/river | Retain | Low |
| `distance/db/store/*` (11 impl + 3 test) | PR #4 C2 (D-P3-02/07) | Tenant-first repositories, OCC debit, pack immutability, dedup/effect convergence, tx/concurrency proofs | Role 2b | Correct (same basis as above) | Every statement tenant-scoped; isolation matrix + storm tests green | pgx, `core/migrations` (tests) | Retain | Low |
| `distance/db/machine/*` (3) | PR #4 C2 (D-P3-03) | A-10 serialized transitions, generation fencing counter, closed-read-only | Role 2b | Correct (same basis) | Single-tx transitions, FOR UPDATE, race-serialization tests | store | Retain | Low |
| `distance/db/projector/*` (3) | PR #4 C2 (D-P3-05) | Item read-model derivation (A-15 buckets) | Role 2b | Correct (same basis) | Read-only both directions proven (import-graph + lie-overwrite tests) | store | Retain | Low |
| `distance/db/seed/*` (2) | PR #4 C1→C2 (P2 seed, P3 v2 + package split) | Versioned deterministic fixtures + mismatch refusal | Role 2b | Correct (same basis) | Seed v2 graph + stamp tests; dsn-guard-audited pool site | store, machine, projector, river (P2 smoke) | Retain | Low |
| `distance/fakes/{model,slack,calendar}/*` + `nonets_test.go` (12) | PR #4 C1 (D-P2-05) | Scripted deterministic doubles (turns, events, slots); zero network | Test Fixture | Correct | Canned scripts + journals; secrets never journaled; slack/calendar have **zero** importers outside own tests (P4 will wire them) | None (stdlib+sync) | Retain | Low |
| `distance/local/*` (4: server, doc, lifecycle_test, cmd/serve) | PR #4 C1 (D-P2-07) | Dev slice servers (health/readiness) + lifecycle drills | Infrastructure (dev tooling) | Correct | `serve --role ui\|core\|agent` dev spins; static health strings; dsn-guard-audited pool site; `fakes/model` used for startup selfcheck only (canned "ready" turn, no authority) | db, fakes/model (selfcheck) | Retain; recommend pinning "fakes importable only by tests + dev tooling" in CI guards | Low |

## Example apps (pre-Distance program code; not role code)

| File path | Origin | Current responsibility | Correct owner | Current placement | Evidence | Dependencies | Recommended action | Priority |
|---|---|---|---|---|---|---|---|---|
| `golden-summarizer/*` own code (2 .go + tests + docs) | PR #1 | Golden example Miniapp | Example (Infrastructure) | Correct | Own `go.mod` (sdk v0.1.3 only); zero agent-runtime symbols; loop-validated | Studio sdk via drift mirror | Retain | Low |
| `mom_n_pop/estimator/**` own code (~30 .go + tests + spec + plans) | PR #2 | Estimator lane example (pricing, approval, persist, server, worker) | Example (Infrastructure) | Correct | Own module; DB/River usage is the example's own (dsn-guard-audited `persist/store.go`); zero agent-loop/model symbols (only `plans/model.md` prose) | kernel/t1 via drift mirrors | Retain; do not force into 2a/2b taxonomy | Low |
| `mom-n-pop/{host,ops}/**` own code (~6 .go + tests) | PR #2 | Executor host + ops example | Example (Infrastructure) | Correct | Own module; dsn-guard-audited `host/main.go`; zero agent symbols | kernel/t1/runtime/sdk via mirrors | Retain | Low |
| `mom_n_pop_specbuild/*` | PR #2 | Spec rebuild/validate tool module | Example tooling (Infrastructure) | Correct | Runs `mompop:spec`; digest-pinned output | None internal | Retain | Low |
| `*/third_party/*` mirrors (per module: kernel, t1, runtime, sdk) | PR #1 (golden sdk), PR #2 (lane/host sets) | Byte-pinned upstream Studio code for offline sandbox builds | Upstream mirror (Infrastructure) | Correct | `vendor-drift.sh` IDENTICAL (CI green); excluded from dsn-guard by design (audited at source) | Upstream Studio tags | Retain; never hand-edit | Low |
| `mom_n_pop/spec/*`, `mom_n_pop/plans/*`, estimator testdata | PR #2 | Example specs, fixtures, migrated planning notes | Example (Infrastructure) | Correct | Data/docs, not role implementation | None | Retain | Low |

## Coverage statement

Grouped rows above cover all 627 baseline files (mechanically verified partition: root files 6 + Taskfiles 6 + scripts/CI 25 + `contracts/` 1 + `distance-agent-2b-ui/` 1 + `distance-agent-2a/` 63 + `plans/` 68 + `distance/` 62 [36 impl + 14 test + 12 SQL] + examples own-code/tests/specs 94 + `third_party/` mirrors 301 = 627; every file matched exactly one group).
