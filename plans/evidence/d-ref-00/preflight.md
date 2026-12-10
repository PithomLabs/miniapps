# WP0 preflight record (D-REF-00)

Base: miniapps `main` @ `dc88df8` (PR #7 merged 2026-12-09T23:26:05Z).
Branch: `distance/ref-miniapp-poc` in durable worktree
`~/Documents/go/worktrees/miniapps-ref-poc` (clean tree at branch).
Owner GO: WP0–WP8 autonomous, one PR, stop unmerged.

Instructions read: `AGENTS.md` (full) + `AGENTS_ROLE_BOUNDARIES.md`
(full, exists — no ambiguity). R-0 governs placement.

## 1. P5 prerequisite: SATISFIED

`gh pr view 7`: state=MERGED, mergeCommit=`dc88df8`;
`origin/main` == `dc88df8`. Implementation builds on merged main,
never on the old P5 branch (which is now historical).

## 2. API v3 dependency consumption: PROVEN (hard test PASS)

Pins (all immutable, zero replaces):

- `miniapp-studio/sdk v0.1.3` (tag)
- `miniapp-studio/runtime v0.1.4` (tag)
- `miniapp-studio/kernel v0.1.4` (tag; already required by root)
- `miniapp-studio/t1 v0.1.4` (tag; already required by root)
- `miniapp-studio v0.1.4-0.20261208193149-2b1b3c79ad46`
  (pseudo-version at the G7 commit — runtime v0.1.4's own tagged
  commit. No bare `v0.1.4` root tag exists; the pseudo pins
  exactly what runtime v0.1.4 was tested against. Required
  because runtime imports root `flowtranslate/wireschema/
  secretspan`; replaces in runtime's go.mod are ignored by
  consumers, and its `v0.0.0`/zero requires are overridden by
  these explicit pins via MVS.)

Proof: clean scratch module importing execa/execb/fx/ingress/
sdk surfaces; cold empty module cache; 5 proxy downloads;
`go mod tidy`, `go build`, `go vet` all exit 0; `grep -c
replace go.mod` == 0. Transcript:
`plans/evidence/d-ref-00/probe-cold-v1.log`; probe source:
`probe-main.go.txt`; verdicts: `probe-proof.json`.

Consequence for the POC root `go.mod`: add direct requires for
sdk v0.1.3 + runtime v0.1.4 (+ explicit root pseudo pin);
kernel/t1 already present. No replaces (the `./third_party/`
path-pin form is approved only inside allowlisted nested
modules, and is unnecessary — proxy consumption works).

## 3. API v3 class consumability (tagged source, not docs)

- Class A: `execa.New(Config{Pool,Pol,App,Auth})` +
  `CommandOp`/`QueryOp{Ref,Spec,Handler}` +
  `ingress.HandleCommand/HandleQuery`. Precedent:
  `mom-n-pop/host/main.go` (3 ops, green). POC: `request.create`
  (+ tx-scoped Job start) / `request.get`.
- Class B: `execb.NewHost/NewWorker/BindJob/BindCapability` +
  `fx` driver (`NewDriver/NewConn`, `RetryableError`) + River.
  Precedent: `mom-n-pop/host/jobs.go` (followup Job + mailer
  capability + nightly trigger). POC: `request.acknowledge`
  with a userland fake-notification capability adapter over a
  configured HTTP endpoint (stub server in tests only —
  no `distance/fakes` import in production paths).
- Class C: `execb.BindBatch(BatchBinding{Ref,Spec,Source,
  QueryOf,Handler})` + `NewBatchWorker`; source contract is
  `sdk.Source[Q,T]` (+ `SourceContext`/`Cursor`). Public API
  verified in tagged source; POC is the first external
  consumer. POC: fixed 3-record in-memory source.
- Class D: `execb.BindFlow(FlowBinding{Ref,Spec,Manifest,
  Handler})` + `BindSignal` + `Host.Invoke` (start) +
  `DeliverHookFor(...).DeliverSignal` + `NewFlowWorker`;
  manifests via `flowtranslate.TranslateSource` (pure Go API,
  no CLI needed). Public API verified; POC first external
  consumer. POC: one Wait site, Approve/Reject signals.
- Schema: `migrate.NewRegistry` (fx → execa → execb order) +
  `migrate.Migrate` in test/demo setup (mom host-test
  precedent: "test setup uses release tooling"); the POC host
  itself `Verify`s at start and refuses stale schema (mom
  `schema.go` precedent — never self-migrates).

## 4. AP1 status resolution (code + ADRs + evidence win)

Studio `plans/vision/todo.md`: AP1-0/A/B1/B/C/D-01..04/OP/ACC
all agent-complete with named evidence logs; SG-1 (ADR-0018),
OD-1/OD-2 (ADR-0020), B1 linearization (ADR-0021) decided.
The acceptance declaration was WITHDRAWN by adversarial review
(F-01..F-05/M-01..M-18) and AP1 COMPLETE was then RESTORED by
P7-REM-ACC (2026-12-07). Carried caveats (branch vacation, RLS
deferral, product/live NOT RUN) do not block a local POC.
Stale C/D gate text in `v3_implementation_plan.md` does not
govern; the tagged bind APIs above do.

## 5. Distance seams inventory

- `distance/ui/`: ABSENT (audit-confirmed) — WP1 creates it.
- Durable inbound path: `distance/core/intake/` (WP1 reads it).
- Agent runtime: `distance/agent/` + `distance/core/agentapi/`
  + agent binary (P5, merged) — WP1/WP2 wire, not modify.
- Persistence: `distance/db/` stores + `distance/core/
  migrations/` (000001–000018) + dbctl; POC demo-domain tables
  extend the Distance migration tree (new 000019+).
- Fakes: `distance/fakes/` (test + approved local tooling
  only — the demo Effect stub follows the mom HTTP-stub
  pattern, not a fakes import).
- Local runtime: `distance/local/` serve roles (ui/core/agent)
  — WP1/WP2/WP7 extend; Taskfiles per-area (`task --list`
  governs; WP7 adds the demo surface).

## 6. Ownership table (AGENTS.md §13)

| Work item / behavior | Owner | Destination path | Shared contract/API | Prohibited dependencies | Acceptance tests |
|---|---|---|---|---|---|
| Demo domain ops (specs, refs, handlers, batch source, flow handler, notify adapter) | Role 2b | `distance/core/demo/` (new) | Studio sdk/execa/execb/fx (pinned, §2) | Role 2a privates; `distance/fakes` in prod; Studio `internal` | D-REF-03..06 class batteries |
| v3 host wiring (executors, workers, River, ingress mounts, schema verify) | Role 2b | `distance/core/demo/` (same pkg; no role split) | Same as above | Same as above | Host start/refuse tests |
| Demo-domain tables | Role 2b | `distance/core/migrations/000019+` | — | — | Migration conformance |
| UI page + handlers + SSE projection | UI/Edge | `distance/ui/` (new) | Core uiapi (WP1) + v1 read shapes | Direct DB; agent API tokens; business authz | D-REF-01 UI battery (session, CSRF, escape, resume) |
| Narrow UI↔Core API (reads, message submit, demo commands) | Role 2b | `distance/core/uiapi/` (new; WP1 design confirms) | HTTP wire (new, versioned) | Role 2a privates | Auth/isolation/contract tests |
| Sprite wake client + demo topology | Role 2b | `distance/core/demo/` or `distance/local/` (WP2 design confirms) | P5 agentapi (existing) | Browser→Sprite; agent DB | D-REF-02 wake/rehydrate tests |
| Agent wake listener (if needed) | Role 2a | `distance/agent/` (existing; changes unlikely) | `distance-agent-runtime/v1` (frozen) | DB; Core privates | P5 suites stay green |
| Demo tasks + scripts | Infrastructure | `scripts/demo/` + `Taskfile.demo.yml` (new) | `task --list` surface | Secrets in args/logs | D-REF-07 reproducibility |
| Cards/tracker/evidence/report | Shared (governance) | `plans/` | Card schema + tracker-check | — | `evidence:collect` green |

Provisional placements (marked above) are confirmed in their
WP's design step before the first edit of that WP. No shared
contract changes: v1 frozen; the new uiapi wire is a Role 2b
API, not a cross-role contract change.
