# P5 Role 2a agent runtime — implementation report

- Base: `main` @ `980a95918683dec109d044e509e40cbff614476b` (PR #6 merge, verified live at GO).
- Branch: `distance/p5-agent-runtime` (7 work commits + D-P5-08 acceptance).
- Review: PR #7 https://github.com/PithomLabs/miniapps/pull/7 (opened from
  `0eb9b41`; this report is in-PR).
- Verdict: all 8 cards PASS; all gates green; STOP unmerged, no P6.

P5 delivers the bounded Role 2a agent runtime: a DB-free agent
process (model → tools → turn loop) driven exclusively through a
new Core HTTP agent-service API (claims, checkpoints, proposals,
digests, availability, finish). No Studio changes, no migrations
outside 000016–18, no new dependencies, v1 contract byte-identical,
live model legs explicitly NOT RUN (OWNER ACTION after G3b).

## 1. Card status

| Card | Title | State | Evidence |
|------|-------|-------|----------|
| D-P5-01 | Architecture, cards, ownership, guards | done | `plans/evidence/d-p5-01/arch-proof.json` |
| D-P5-02 | Core agent-service API (Role 2b) | done | `plans/evidence/d-p5-02/api-proof.json` |
| D-P5-03 | Model adapter + fake | done | `plans/evidence/d-p5-03/model-proof.json` |
| D-P5-04 | Pinned knowledge loads | done | `plans/evidence/d-p5-04/knowledge-proof.json` |
| D-P5-05 | Six tools + boundary | done | `plans/evidence/d-p5-05/tools-proof.json` |
| D-P5-06 | Turn loop + statelessness + lifecycle | done | `plans/evidence/d-p5-06/turn-proof.json` |
| D-P5-07 | Budgets/usage + eval + adversarial | done | `plans/evidence/d-p5-07/eval-proof.json` |
| D-P5-08 | Acceptance + report + PR | done | `plans/evidence/d-p5-08/acceptance-proof.json` |

Tracker: `plans/tracker.md` (D-P5-01..08 done). Cards: `plans/cards/D-P5-*.md`
(decision logs + residuals each). Architecture: `distance-agent-2a/plans/p5-architecture.md`
(incl. the D-P5-06 run-completion section).

## 2. Ownership classification (rule.md invariant)

Every production file classified; test/evidence/plan files follow
their area. No file falls outside the four roles.

**Role 2a** (`distance/agent/**`, 63 files): `client/` (HTTP client,
DTOs, seam adapters, Beat), `cmd/agent/` (entrypoint: flags/env,
script runner, exit codes), `eval/` (harness + 26-case corpus v1 +
frozen G3b request), `internal/simcore/` (shared scripted-Core
harness), `knowledge/` (pin verifier), `model/` (provider
interface, scripted fake, keyless Connector stub), `tools/` (six
v1 tools + Core seams), `turn/` (bounded loop, prompt, replay,
budgets intake).

**Role 2b** (39 files): `distance/core/agentapi/` (drain, context,
availability, turns, callbacks, progress, heartbeat, proposals,
finish — 14 files), `distance/core/digests/` (resolver, 3 files),
`distance/core/callbacks/callbacks.go` (additive key exports),
`distance/core/intake/intake.go` (digest pin at creation),
`distance/core/worker/runner.go` (digest snapshot on replay),
`distance/core/migrations/000016–18` (claims, run digests, turn
checkpoint), `distance/db/store/{claims,checkpoint,digests,
converge}.go` (new) + `conversations/packs/runs.go` (additive
methods/columns), `distance/db/seed/knowledge/` (single-sourced
corpus v1 + manifest + pins).

**Shared** (governance/tooling): `scripts/ci/role-guard.sh` (P5
flip: 2a confined to `distance/agent/` + agent import-direction
rule), `scripts/roleguard_test.go` (hermetic negatives),
`Taskfile.agent.yml` + root include (`agent:eval`), tracker,
cards, evidence, plans/roadmap/progress.

**Fixture**: none added or touched (`distance/fakes/**`
byte-identical; the HTTP-serving harness lives under
`agent/internal/` precisely because fakes are nonets-pinned).

## 3. What was built (per card)

- **D-P5-01**: architecture record, 8 cards, ownership table,
  role-guard P5 flip with hermetic negative tests (incl. a
  single-line-import regex gap the new tests caught red).
- **D-P5-02**: Core agent-service API — claim protocol (epoch +
  opaque token + expiry), conversation-generation fencing on
  every op (locked for writes), durable turn checkpoints with
  Core-assigned stable IDs, atomic proposals (effect-first book,
  escalate transition, pending-undelivered respond), tx-safe
  convergent writes (`ON CONFLICT DO NOTHING` + read-back: tolerated
  unique violations abort explicit txs — found red, fixed, proven
  by resubmit + 8-way race tests), digest-pinned resolver, scoped
  availability reads. Critical proof: commit → lost response →
  kill → replay returns the ORIGINAL effect + receipt with exactly
  one booking and one provider Confirm.
- **D-P5-03**: provider-neutral model interface (ctx-honoring,
  typed outage/rate-limit/refusal sentinels), deterministic
  scripted fake (Resp-or-Err + real timer-or-cancel latency,
  shape-only journals), keyless Connector stub (typed G3b refusal
  naming unverified dims; struct + imports pinned against quiet
  live-enablement). Journal-canary anti-secret proofs.
- **D-P5-04**: agent pin verifier (presence → ref approval →
  digest form → pin agreement → content hash; provenance on every
  load; no fetch API, no net imports) + corpus single-sourced to
  `distance/db/seed/knowledge/v1/` (git mv, history kept) with
  manifest/determinism/no-copies pins; resolver rewired
  behavior-identically.
- **D-P5-05**: six v1 tools — kb_lookup over verified content,
  pure extract_fields, check_availability via scoped read seam
  (P5 `RFC3339/RFC3339` window rule), book/escalate/respond via
  envelope construction + write seam with required-checked
  receipts. Strict v1-mirror inputs pinned behaviorally against
  `v1.DecodeInput` in both directions (v1 untouched); shape-only
  journals; claim-expiring fail-fast; banned-capability source pin
  (no shell/fs/HTTP/SQL/MCP/dynamic).
- **D-P5-06**: bounded turn loop (drain → verify → replay →
  model→validate→checkpoint→execute→record→report; progress every
  turn; beat cancels in-flight work on renewal failure),
  loopback HTTP client (all endpoints + seam adapters + Beat),
  DB-free entrypoint (script/stub models, launch contract, exit
  codes), shared corresim harness, two real-process SIGKILL
  drills (pre-commit kill + post-commit lost-response kill →
  identical-identity resubmit, exactly one effect, original
  receipt). Core additions the loop required: `POST .../finish`
  (reuses P4 `succeeded` + `stop_reason`; locked fencing;
  first-wins idempotent), per-turn `attempt_key` + `project_id`
  in context (additive, no migration).
- **D-P5-07**: cooperative budgets (Core-ledger intake at start +
  per-turn refetch; graceful pause on exhaustion — resumable
  after top-up; corrupt ledgers persistent-loud; exact cumulative
  usage posts; no second ledger — hard enforcement stays P4:
  dispatch gate + SpendTx at execution, verified shared by P5
  effects), stop/pause split (per-process bounds/wall/budget/
  cancel pause; token breaker/model stops/done/persistent
  finish), 26-case pinned eval corpus (`agent:eval`), frozen G3b
  request (L1–L3 defined, NOT RUN).
- **D-P5-08** (this card): acceptance battery, fresh-checkout
  per-commit validation, live end-to-end loop test (real loop →
  real API → real PG18, proving the shared EffectKey live),
  this report + §14 packet, review-ready PR, STOP unmerged.

## 4. API v3 map + gaps (honest)

P5 introduces **no API v3 surface changes**. The new HTTP API
(`distance/core/agentapi`, `/v1/drain` + `/v1/t/...` run
endpoints) is the internal Role 2a/2b boundary (loopback-only,
claim-fenced), not a Miniapp external API — it neither extends
nor contradicts the v3 direction. The v1 runtime contract
(`distance/core/runtime/v1/`) is byte-identical (empty diff,
proven below); the agent consumes it by import + behavioral
mirrors, never by modification.

Carried gaps (unchanged by P5, not re-litigated): the AP1-B1
Gate 1 booking-state gap stands — no v3 booking
persistence/readback exists (`plans/evidence/d-p4-08/`,
accepted). G3b live Connector facts remain owner-controlled
prerequisites (`distance/agent/eval/g3b-request-v1.md`, all legs
NOT RUN). No P5 evidence substitutes fakes for live legs (see
§8 honesty).

## 5. Tests + evals inventory

130 P5 test functions + 26 pinned scenarios + 2 kill drills,
all green (counts are `^func Test` per package):

| Area | Tests | Proves (selected) |
|------|-------|-------------------|
| agentapi | 25 | fencing/takeover/expiry matrix; turns/checkpoint; callbacks; availability scope; proposals (validation, 8 cross-checks, idempotent + 8-way race, respond-pending, escalate); critical lost-response replay (1 booking, 1 Confirm); finish (done/stopped/fenced/never-redrain); checkpoint serving |
| store (P5-new) | 13 | claims (happy/eligibility/concurrent winner/renew); OpenTurn stable IDs + intent/calls conflicts; digest snapshot; response messages; pack-by-digest; 4 convergent writers + first-wins |
| digests + seed/knowledge | 6 | manifest↔bytes pins; defaults/resolve/ref round-trip; disk verify; embed==disk; single-source |
| model | 11 | happy/exhausted/failure scripts; real timeout+cancel; latency success; journal canaries; connector refusal + keyless + no-net pins; concurrency; script parser |
| knowledge (agent) | 6 | happy + provenance; missing/unapproved(ref/path/URL)/mismatch/malformed/pin-drift; real corpus bytes; no-net pin |
| tools | 15 | per-tool happy/refusal matrices; real ctx timeout; envelope shape via v1.DecodeEnvelope; receipts incl. malformed; claim-expiring (writer untouched); no-effect-agent-side; exec guards; v1 behavioral alignment; banned-capability pin |
| client | 16 | loopback pin; all 10 endpoints happy; error mapping (401/403/404/409/400/5xx + detail); malformed responses; timeout-vs-cancel; seam mapping; Beat; DB-free pin |
| turn | 22 | done happy; bounds (hostile-model text holds); model mapping incl. RetryAfter timing; availability; budgets (start/mid-run/corrupt/unfound); usage-post accuracy; pause/resume across processes; fencing (beat + proposal, cancel propagation timed); replay recovery; duplicate convergence; refused-continues; persistent-finish; report canaries; prompt determinism; no-work; disk audit; lib no-OS pin; **live end-to-end vs real Core/PG18** |
| cmd/agent | 14 | run() done/no-work/fenced/error/connector/config/canceled; flag/env/file-write pins; go-list DB-free proof; **2 SIGKILL drills** (pre-commit kill, post-commit lost response) |
| eval | 2 + 26 | corpus gate (26/26) + loader refusal matrix (9 shapes) |
| guards | — | role-guard, dsn-guard, evidence:collect, structure-check: PASS |

P2/P3/P4 suites: green unweakened (full gates below). Modified
test files carry only count bumps (migrations 15→18), inventory
extensions, one detector-arithmetic correction proven both
directions, and additive P5 guard tests — zero skips added, zero
assertions deleted (see §9).

## 6. Evidence index

Per-card proofs + batteries under `plans/evidence/d-p5-0{1..8}/`
(each with command, base SHA, date, exit code; first-free
versioning, never overwritten): arch-proof, api-proof (+3
batteries), model-proof, knowledge-proof, tools-proof,
turn-proof (+finish legs + gates), eval-proof (+corpus/budget/
gates), acceptance-proof (this card). Corpus digest
`sha256:60c85b4ed8d91b0f03fef44c7c0cdbf1157207dd6444d88ac6d1cf8266668703`
(26 files, v1 manifest). G3b request:
`distance/agent/eval/g3b-request-v1.md` (frozen, OPEN).

## 7. G3b status

Request filed frozen; facts G3b-2..G3b-6 UNVERIFIED; dashboard
URL + spend cap OWNER-TO-FILL. Live legs L1 (read-only verify),
L2 (tool-calling proof), L3 (corpus spot-check): all NOT RUN, all
OWNER ACTION. No agent session may spend, provision, or handle
credentials under this phase.

## 8. Residuals (carried, not hidden)

- R-BOOK-ROW (P4): reconciliation-applied effects leave the
  booking row pending until executor replay; no production
  trigger yet. Unchanged by P5; blocks live booking readiness
  (separate gate required).
- AP1-B1 Gate 1 gap (P4): no v3 booking persistence/readback.
- D-P4-07 expiry behavior: preserved as accepted.
- `EffectKey` agent/Core shared format: aligned by committed
  literal + proven live end-to-end (D-P5-08 test); any future
  drift 409s loudly, never silently.
- Finish-outage redo: bounded to ~one model turn with full
  history (provider conflicts + history visibility prevent
  business duplication); always loud (error/finish).
- Supervisor rewire + redrain policy: NOT P5 (binary + launch
  contract delivered; supervisor owns backoff/caps/poison).
- USDMicro always 0 (no provider billing signal in P5).
- `proposeEscalate` receipt-converge branch: unreachable
  defense, kept deliberately.
- MaxTokens is a loop-safety breaker on claimed metering, not
  ledger enforcement (D-P5-07 documents the split).

## 9. §14 review packet

**Classification** (§2 above): 63 files Role 2a
(`distance/agent/**`), 39 Role 2b (Core API/resolver/stores/
migrations/corpus), shared governance/tooling/docs, zero
fixture changes. No file outside the four roles.

**Placement** (R-0 confirmed, no relocation): all P5
implementation extends the canonical `distance/` tree — new
roots `distance/agent/` (2a runtime, guard-pinned),
`distance/core/agentapi/` + `distance/core/digests/` (2b),
`distance/db/seed/knowledge/` (2b data); additive-only edits
to six P4 files. No Studio changes, no new top-level roots.

**Dependency evidence**: `go.mod`/`go.sum` byte-identical
(empty diff vs base — zero new dependencies). v1 contract
byte-identical (empty diff vs base). Agent production code:
stdlib + v1 + agent-local only (role-guard check 5, enforced
in CI + proven by the entrypoint go-list closure test).

**Authority statement**: agents never self-approve (this PR
stops unmerged for human review + merge); builders never hold
production credentials (no secrets anywhere — see credential
review); every claim/generation/takeover/finish path verified
locked + covered by fencing tests; no F1/G-01/Class-D scope
touched.

**Tests** (§5 inventory): 130 functions + 26 scenarios + 2
drills, all green; P2/P3/P4 suites green unweakened (modified
test files: count bumps, inventory extensions, one proven
detector correction, additive guard tests — verified
zero-skip/zero-deletion by diff review: 19 removed lines
total, each justified — 8 guard-flip supersessions, 2
identical delegations, 5 query/struct extensions, 2 count
bumps, 2 detector/inventory corrections).

**Credential review**: no credentials, tokens, DSNs, or keys
in code, tests (canary-labeled fakes only, asserted-absent
from journals/reports), logs, evidence, or configs.
`dsn-guard.sh` PASS; connector structurally keyless (3-field
struct pinned); journals/reports proven canary-free;
GitGuardian runs on the PR.

**Evidence honesty**: every claim labeled — `live` only for
observed disposable-PG18/loopback runs with transcripts in
`plans/evidence/d-p5-*/`; `fake` for scripted-model
machinery; `unverified` for G3b-gated live legs (L1–L3 NOT
RUN, request frozen). No fake evidence claimed as live
anywhere in this report or the packet.

**Scope/gate proof**: P6 untouched (no delivery code: respond
stays pending, verified by zero-job assertions); frozen plans/
ADRs unmodified; full gates green on the tested SHA (below);
per-commit fresh-checkout validation (below); branch
protection respected (no self-approve, no force-push, no
`--admin`); merge is a separate human decision.

## 10. Acceptance record (D-P5-08)

- v1 diff: `git diff 980a959..HEAD -- distance/core/runtime/v1/` → empty.
- Deps diff: `git diff 980a959..HEAD -- go.mod go.sum` → empty.
- Full gates on HEAD: build PASS, unit PASS, integration PASS
  (30 packages ok), lifecycle PASS, `agent:eval` 26/26 PASS,
  role-guard/dsn-guard/evidence:collect/structure-check PASS.
- Fresh detached checkout: all 9 P5 commits build + unit PASS
  (see `plans/evidence/d-p5-08/acceptance-proof.json`).
- Live end-to-end: `TestLoopLiveEndToEnd` PASS on disposable
  PG18 (real loop → real API → real DB; EffectKey proven).
- PR: #7 https://github.com/PithomLabs/miniapps/pull/7 (opened from
  `0eb9b41`; URL recorded here + roadmap/progress by follow-up).
- STOP: unmerged. P6 not started (no authorization).

## 11. Remediation addendum (owner review R1–R4)

Owner found four structural blockers on PR #7 at `85325bc`
(finish authorization, replay hashing, missing runtime wiring,
drain lock order; GitHub review post refused HTTP 403, decision
recorded out-of-band). All four remediated in `50bd6b6`
(`fix(p5): remediate owner review R1-R4`), 19 files, zero new
dependencies (`git diff 85325bc..50bd6b6 -- go.mod go.sum` →
empty; v1 untouched):

- R1 (fencing): `checkFencing` gates on `RUNNING` status —
  terminal runs refuse every ordinary operation including
  reads; finish retries converge via `verifyLockedForFinish`
  (claim + generation + state, no status gate).
  Proof: `TestFinishRevokesAgency` (`remediation-r1-v1.log`).
- R2 (replay): `OpenTurn` + `CheckToolContent` hash canonical
  JSON (JSONB normalizes stored input; raw bytes
  false-conflicted). Proof: live noncanonical multi-field
  lost-response replay → original effect + receipt, exactly
  one booking + one provider Confirm
  (`remediation-r2-v1.log`).
- R3 (runtime): Core role mounts the agent API (bootstrap from
  `DISTANCE_AGENT_BOOTSTRAP`); agent role is a DB-free one-shot
  launcher (no port, no DSN, exit-code propagation); `--all`
  supervises ui + core; `local.New` refuses the agent role;
  D-P5-06 contradiction resolved (wiring IS P5; redrain policy
  stays separate). Proof: `TestLifecycleAgentRoleE2E` — real
  processes, real PG18, DSN stripped — plus rewritten
  lifecycle drills (`remediation-r3-v1.log`).
- R4 (drain): lock-free candidate selection + per-candidate
  conv → run → claim `SKIP LOCKED` transactions
  (`TryClaimCandidate`); atomic reclaim-iff-expired upsert;
  exhaustion 404s uniformly. Proof: drain battery +
  reclaim-vs-write stress + lock-order pair
  (`remediation-r4-v1.log`).

All four legs green on `50bd6b6` (disposable Docker PG18,
`-race`). v1 diff `980a959..HEAD` still empty (verified at
push). Full local gates green on `77d4b32` (build, unit,
integration 30 ok, lifecycle, agent:eval, role/dsn/evidence/
structure guards); fresh detached checkouts of `50bd6b6` +
`77d4b32` build + 29 distance packages ok, zero FAIL. PR #7
CI green on `77d4b32` (build/guard/unit/policy/evidence/
GitGuardian; run 48416924485); `gh pr edit` refused by a
stale projectCards GraphQL query (integration-side, same
family as the earlier HTTP 403s) — description updated via
REST PATCH instead. PR state: mergeable BLOCKED (awaiting
human review). Still unmerged; P6 remains unauthorized.
