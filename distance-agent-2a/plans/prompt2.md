# OWNER AUTHORIZATION: Execute Distance P4 — Core Durability and Effects

**Authorization date:** 2026-12-09  
**Repository:** `PithomLabs/miniapps`  
**Current main:** `7f9e8a181dd8ff8e338eb70d8d76b7b25c5d8d51`  
**Accepted foundation:** P2 + P3, merged through PR #4; publication record merged through PR #5.  
**Architecture authority:** `distance-agent-2a/plans/plan3.md`  
**Implementation plan:** `distance-agent-2a/plans/plan4.md`  
**P4 inputs:** A-04, A-09, A-10, A-13, and A-24/A-25 test catalog and failure model.

## 1. Explicit owner authorization

I authorize the coding agent to execute **P4 — Core durability and effects** autonomously.

This authorization supersedes the planning-only restriction in the original plan4 document for P4 implementation.

P3 is accepted and merged. Do not reopen P3 design or repeat its acceptance review. Use the merged P2/P3 implementation as the foundation.

The agent is authorized to:

- Inspect the current repository and all relevant architecture, ADR, and contract files.
- Create and sequence P4 implementation cards.
- Make ordinary reversible implementation and design decisions consistent with the approved architecture.
- Implement database migrations, stores, Core integration, durable workers, idempotency, fencing, budgets, and reconciliation.
- Add regression, integration, concurrency, failure-injection, and adversarial tests.
- Fix root causes, including issues discovered while implementing P4.
- Update Taskfiles, tracker, documentation, ADRs, and evidence.
- Commit and push P4 implementation branches and open pull requests.
- Run the complete local acceptance matrix and CI.
- Continue through the P4 acceptance criteria without requesting routine approval.

Do not stop after each card to ask what to do next. Continue through the phase until acceptance or a genuine blocker.

**P4 is authorized. P5–P13 are not authorized by this instruction.**

## 2. Initial repository reconciliation

Before implementation, establish the actual current state.

Expected starting point:

- Miniapps main: `7f9e8a181dd8ff8e338eb70d8d76b7b25c5d8d51`.
- Studio main: `b50ae1650fd5989e7ea39fe2fbf1263d934e8b7c`.
- PR #4: P2 + P3 implementation merged.
- PR #5: P3 publication addendum merged.
- PR #3: independent Go-floor documentation correction remains open and based on the previous Miniapps main.

Revalidate these facts before acting.

### Roadmap reconciliation

`distance-agent-2a/plans/plan4-progress.md` contains historical statements that P2 is uncommitted and P3 is locked. Those statements are obsolete.

Update the progress record to reflect:

- P0 formally exited.
- P1-now and P1-later merged.
- P2 merged through PR #4.
- P3 accepted and merged through PR #4.
- P3 publication addendum merged through PR #5.
- P4 owner authorization received on 2026-12-09.
- P4 implementation is now active.

Preserve the historical record. Do not erase earlier decisions or rewrite the original acceptance evidence. Add a dated reconciliation/authorization record and make the current status unambiguous.

### PR #3 cleanup

PR #3 is separate from P4.

Update its branch against current Miniapps main if the change remains a clean documentation-only correction. Verify the three-file scope, run its required checks, and produce a review packet.

Do not let PR #3 delay P4. Do not mix its changes into the P4 implementation commits. Do not self-approve or bypass its human review requirement.

## 3. Durable workspace

Use a new named worktree:

`~/Documents/go/worktrees/miniapps-p4-core-durability/`

Base it on the freshly verified current `main`.

Preserve existing worktrees, including:

- `miniapps-p2-stack`
- `studio-p1-rewire`
- `studio-g7-followup`
- `miniapps-main-verify`
- `studio-main-verify`

Do not repurpose or delete them.

Standing filesystem rules:

- Canonical repositories live under `~/Documents/go/`.
- Durable source, cards, plans, reports, and evidence belong in canonical repositories or named durable worktrees.
- `/tmp` is disposable scratch space only. Never use it as a durable workspace or source of truth.
- Preserve owner changes and dirty checkouts.
- Never use destructive cleanup, reset, force checkout, or broad deletion to simplify the task.

## 4. P4 objective

Implement the deterministic Core durability and effects layer described in plan3 §7.2–§7.4 and plan4 §P4.

The finished Core must reliably accept work, persist it, dispatch it, track attempts, prevent duplicate effects, enforce current conversation generation and budgets, handle failures, and reconcile ambiguous outcomes.

Use the existing P2/P3 architecture and approved River infrastructure. Do not introduce a second workflow engine or unrelated queue technology.

## 5. Work packages

Create stable P4 cards with dependencies, acceptance criteria, owners, and evidence paths. The following work packages are the minimum scope; refine their breakdown after inspecting the implementation.

### D-P4-01 — Architecture and transaction-boundary proof

Reinspect the actual P2/P3 code and the approved P4 inputs.

Verify:

- River public module/API and transaction integration.
- `EnqueueTx` behavior and transaction ownership.
- Retry and uniqueness semantics.
- Tenant middleware and delivery fencing.
- K6 idempotency integration.
- Store and machine transaction/lock boundaries.
- Core import direction and public package boundaries.

Use A-04 as the grounded River verification record and A-09/A-10/A-13 as implementation inputs.

Do not assume that a design document makes an implementation property true. Prove it against the actual source and tests.

Record any material correction to the design in an ADR. Do not silently weaken a guarantee.

### D-P4-02 — Transactional inbound acceptance and outbox

Implement the P4 durable acceptance path.

The required invariant is that inbound acceptance and dispatch scheduling are atomic.

Within one database transaction, persist the applicable:

- Inbound message/event.
- Deduplication identity.
- Conversation update.
- Agent-run request.
- Durable outbox/dispatch scheduling record.

Use River's transaction-aware insertion path (`EnqueueTx`) where verified suitable.

The commit must mean durable acceptance. A failed transaction must leave no partially accepted message/run/dispatch state.

Duplicate inbound events must converge to one accepted event and one logical run.

P6 will own the actual Slack Events API transport. In P4, exercise the internal intake contract using deterministic local fixtures and fakes. Do not implement the full Slack integration prematurely.

### D-P4-03 — Durable worker and dispatch lifecycle

Implement the Core worker lifecycle using the approved River integration.

At minimum:

- Stable `run_id` dispatch.
- Tenant-scoped job arguments.
- Bounded queues and concurrency.
- Durable attempts and deadlines.
- Worker lease and retry behavior.
- Safe wake/request dispatch through an interface.
- Polling and timeout handling.
- Durable failed/needs-attention state.
- Dead-letter evidence and a documented replay operation.

Use the verified job taxonomy from A-09 as the implementation baseline:

- `agent.dispatch`
- `agent.poll`
- `effect.execute`
- `notify.send`
- `sweep.stuck`
- `reconcile.unknown`

The actual Slack transport remains P6; use a generic internal inbound event contract and fakes in P4.

River uniqueness is not an incidental detail. A-04 records that `ByState` uniqueness includes completed jobs. Apply the A-09 uniqueness strategy:

- `agent.poll`: include `{run_id, attempt}`.
- `agent.dispatch`: `{run_id}` with the approved 24-hour period scope.
- Do not accidentally make legitimate redelivery permanently impossible.

Use the approved adapter's retry defaults rather than silently inheriting River's bare default retry count. Revalidate the actual implementation and tests.

The Sprite wake operation must be behind an interface. Use a deterministic fake/local wake target for P4. Real Fly Sprite operations are not authorized.

### D-P4-04 — Idempotent callbacks and reconciliation

Persist callback and tool-result outcomes idempotently using the approved identities:

- `(run_id, tool_call_id)`
- `(run_id, event_id)`

Repeated delivery must converge to the same durable outcome.

Implement:

- Callback deduplication.
- Stable idempotency keys.
- Durable delivery state.
- UNKNOWN outcome recording.
- Reconciliation records and attempts.
- Reconciliation queries through deterministic fake providers.
- Safe dead-letter/replay behavior.
- Explicit terminal states.

An ambiguous external result must become UNKNOWN.

**Never blindly retry an operation whose external effect may already have occurred.** Reconcile using a provider reference or stable provider idempotency key before deciding what to do.

A repeated callback or worker execution must not produce a second authorized business effect.

### D-P4-05 — Atomic effect authorization and generation fencing

Implement the P4 effect authorization boundary grounded in A-13.

Required invariant:

A stale generation must never authorize a new effect after human takeover or hand-back.

At the effect authorization boundary:

1. Lock or serialize the relevant conversation state.
2. Compare the effect envelope generation with the current generation.
3. Refuse stale effects with a typed `stale_generation` outcome.
4. Apply K6 idempotency/claim semantics.
5. Ensure tenant authorization and budget authorization are also enforced.
6. Persist the outcome and receipt.
7. Reconcile ambiguous provider results rather than executing blindly again.

The authorization and idempotency boundary must have deterministic transaction and concurrency semantics.

Do not assume that checking the generation at run start is sufficient. It is not.

**Critical transaction design check:** do not hold database transactions or row locks across unbounded network I/O without proving that this is safe and necessary. Preserve the required atomic authorization, fencing, idempotency, and UNKNOWN guarantees. Use durable claims/attempt state and outcome reconciliation where needed. If the approved A-09 shape would require an unsafe transaction lifetime, document the exact conflict and produce a narrow ADR before adopting a materially different design. Do not weaken the safety invariant.

Add the forced takeover race from A-13/A-24:

- An effect attempt begins.
- Delay its provider response.
- A human takeover increments generation.
- The old attempt returns.
- Core must refuse any stale subsequent authorization.
- Provider execution must not be duplicated.
- Durable outcome and reconciliation state must be correct.

### D-P4-06 — Race-safe budget enforcement

Role 2b/Core is the enforcement authority.

Implement the A-13 budget ledger and the plan3 §6.4 invariants.

At minimum enforce:

- Run envelope.
- Conversation spend envelope.
- Tenant and time-window spend cap.
- Tool-call and repeated-signature limits.
- Model-call and turn limits where usage is available.
- Wall-clock deadlines.
- Per-tool timeouts.
- Retry limits.
- Message rate and response-size limits.
- Actual usage accounting.

Budget check and debit must be atomic and race-safe.

Use the approved conditional-update/OCC strategy or an equivalent proven transaction/locking approach. Concurrent calls must never overdraft.

On exhaustion:

- Hard-stop new authorization/dispatch.
- Persist the budget-exhausted state.
- Allow already-running work to reach a safe terminal/reconciliation state.
- Surface a Needs-you/owner-required state.
- Preserve the authoritative accounting evidence.

Agent-reported remaining budget is advisory, never authoritative.

### D-P4-07 — Booking and generic webhook effect adapters

Implement the P4 adapter boundary for:

- Booking hold/confirm/expiry.
- Generic typed outbound webhook integration.

Use deterministic local fake providers for normal acceptance tests.

Security requirements for the webhook adapter:

- Destination allowlisting.
- SSRF prevention.
- TLS verification.
- Request signing.
- Response-size limits.
- Strict timeouts.
- Idempotency.
- Retry classification.
- UNKNOWN handling and reconciliation.

No provider-specific credential may reach Role 2a.

Do not implement a full integration marketplace or additional CRM vertical.

Live provider credentials, live CRM actions, real customer records, and production endpoints are outside this P4 authorization. The generic adapter must be tested against deterministic local test endpoints.

Calendar provider behavior remains fake/deterministic unless separately authorized.

### D-P4-08 — Failure, replay, concurrency, and acceptance suite

Create an acceptance matrix covering:

- Crash before and after transactional commit.
- Duplicate inbound event.
- Duplicate job insertion.
- Worker termination during dispatch.
- Repeated wake and poll.
- Lost callback.
- Duplicate callback.
- Worker lease expiry.
- Attempt/deadline exhaustion.
- Dead-letter creation and replay.
- UNKNOWN outcome and reconciliation.
- Provider timeout and connection loss.
- Duplicate effect submission.
- Concurrent effect claims.
- Concurrent budget debits.
- Budget exhaustion under contention.
- Human takeover during an in-flight effect.
- Stale generation after hand-back.
- Cross-tenant job and effect attempts.
- Unauthorized destination and malformed webhook.
- Conversation failure without loss of history.
- Database restart/recovery and migration idempotency.

Each test must identify:

1. The protected invariant.
2. The failure or attacker capability.
3. Expected behavior.
4. Exact evidence artifact.
5. Test result and exit code.

Use real PostgreSQL 18 for transaction, uniqueness, locking, and concurrency tests. Unit tests alone are not sufficient.

## 6. Architectural and security boundaries

These are binding.

- Core is the only authority for durable business state and effects.
- Role 2a never gets direct database access or provider credentials.
- Tenant fencing applies to every durable job and effect.
- All external-effect execution is idempotent and reconcilable.
- UNKNOWN is a first-class state.
- Generation checks happen at the effect authorization boundary.
- Budget enforcement happens in Core.
- Studio remains the governance/deployment control plane, not a second business authority.
- Do not import Studio `internal` packages.
- Do not add DBOS or a second queue/workflow technology.
- Do not change the published Studio tags or move version tags.
- Do not weaken existing P2/P3 tests or acceptance contracts.

P4 may integrate Core with the accepted P3 stores and machine. The accepted P3 package boundaries should remain explicit and tested.

## 7. Scope exclusions

This authorization is for P4 only.

**Not authorized:**

- P5 Role 2a model/agent runtime implementation.
- P6 actual Slack Events API and outbound Connector integration.
- P7 operator UI implementation.
- P8 Studio authoring/deploy lifecycle proof.
- P9 Fly demo deployment.
- P10 production-like Fly networking.
- P11 Neon live readiness or database operations.
- P12 live business loop or spending authorization.
- P13 final product/framework acceptance.
- Production deployment or mutation.
- Real customer data or live CRM/calendar effects.
- Fly, Slack, or Neon provisioning.
- Model spending.
- Credential creation, rotation, or modification.
- Real external provider calls.
- Destructive data operations.

P4 may define interfaces and deterministic fakes required by later phases. It may not silently implement those later phases.

P0 G3b Connector dashboard facts remain required before live P5/P6/P10 legs. They are not a reason to block local P4 implementation.

## 8. Work method and autonomy

Use the repository's `AGENTS.md` and applicable coding-agent instructions as binding local rules.

Use Taskfile-first workflows.

Autonomy rules:

- Investigate root causes rather than patch symptoms.
- Add regression tests for invariants and discovered defects.
- Prefer small, reversible changes.
- Preserve historical evidence and accepted P2/P3 records.
- Update the tracker as work progresses.
- Keep one coherent active implementation card unless workstreams are genuinely independent.
- Do not stop for routine package, test, naming, migration, or implementation choices.
- Do not conduct endless review cycles. Resolve actual structural defects once, test them, then continue.
- Keep the user interruption burden low; consolidate any genuine owner decision into one precise packet.

If the agent discovers an issue that requires an owner-only action, continue all independent local work and report the blocker precisely.

Stop only for a genuine structural/security conflict, irreversible operation, external authority requirement, credentials, production boundary, or a decision that materially changes the approved architecture.

## 9. Evidence, commits, and publication

Create P4 cards, for example `D-P4-01` onward, with:

- Scope and dependencies.
- Acceptance criteria.
- Tests.
- Proof paths.
- Exact tested SHA.
- Status: PASS / FAIL / UNPROVEN / NOT RUN / OWNER ACTION.

Keep implementation and evidence under the canonical Miniapps repository.

Use a dedicated branch such as:

`distance/p4-core-durability`

Commit coherent, dependency-ordered changes. Validate each commit when practical and validate the complete P4 tree in a fresh checkout.

Run the complete relevant local acceptance battery:

- `test:build`
- `test:unit`
- `test:integration`
- `test:lifecycle`
- Mom-n-pop and host/spec/build/export compatibility checks
- Tracker and structure validation
- Secret scan
- P4 failure/concurrency matrix
- P4 boundary audit

Use disposable Docker PostgreSQL 18 and deterministic fakes. Record actual, unmasked command exits and complete logs. Never pipe a command through `tail` and infer a pass from its output.

Create a P4 acceptance report under:

`distance-agent-2a/plans/`

Open a PR against Miniapps main with the work breakdown, architecture boundaries, proof artifacts, exact tested SHA, CI, and residuals.

Normal protected-branch process remains mandatory:

- No self-approval.
- No `--admin`.
- No branch-protection bypass.
- No force-push.
- Obtain the required human review before merging.

The implementation and PR preparation are autonomously authorized. The protected-branch human approval remains a human action.

## 10. P4 acceptance criteria

P4 is complete only when all of the following are demonstrated with durable evidence:

1. Inbound acceptance and dispatch scheduling are transactionally consistent.
2. Deduplication converges under duplicate delivery.
3. Durable worker scheduling, attempts, deadlines, retry, and tenant fencing work.
4. Callbacks and effects are idempotent.
5. UNKNOWN outcomes are reconciled safely.
6. Dead-letter and replay behavior is durable and tested.
7. Generation fencing rejects stale effects at the authorization boundary.
8. Budget enforcement is race-safe and never overdrafts.
9. Booking hold/confirm/expiry mechanics work with deterministic fakes.
10. Generic webhook security properties are tested.
11. Crash/restart/replay/concurrency/failure suites pass on PostgreSQL 18.
12. Full P2/P3 regression battery remains green.
13. P4 introduces no P5–P13 implementation.
14. All P4 cards, tracker entries, ADRs, logs, and proof manifests are durable and tied to exact SHAs.
15. The PR is ready for normal human review and merge.

## 11. Final report

Deliver one consolidated P4 report containing:

- P4 branch and PR URL.
- Base, implementation, and tested SHAs.
- P4 card status and evidence links.
- Migrations and schema changes.
- Worker/queue/job inventory.
- Transaction and idempotency guarantees.
- Fencing and budget proofs.
- UNKNOWN/reconciliation and replay proofs.
- Failure and concurrency test results.
- Full P2/P3 regression results.
- CI results and post-merge results if merged.
- Security and secret-scan results.
- Explicit P4/P5 boundary.
- Remaining defects and deferred items.
- Any owner actions still required.

Do not report P4 complete based only on passing unit tests or a successful PR build. The actual PostgreSQL failure/replay/concurrency acceptance matrix is mandatory.

## Final directive

**P4 GO is granted.**

Proceed autonomously through implementation, validation, evidence, commit, push, and PR preparation.

Do not ask for another P4 design approval. Do not stop at a plan. Do not reopen accepted P3 decisions. Do not start P5.

The objective is a durable, deterministic, tenant-safe Core execution engine that survives retries, crashes, duplicate delivery, concurrency, ambiguous outcomes, and human takeover without producing duplicate or unauthorized effects.

**Complete P4 with evidence, then return one consolidated acceptance and review packet.**