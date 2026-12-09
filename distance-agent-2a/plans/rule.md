**P4 belongs to Role 2b — Distance Core. It is not Role 2a work.**

The distinction is explicit in the architecture:

- **Role 2a (**`distance-agent`**)** is the bounded conversational-agent runtime. It interprets the conversation, uses the model, selects declared tools, and proposes actions. Its runtime is stateless per turn and has no authoritative business-state storage.
- **Role 2b (**`distance-core`**)** is the deterministic authority. It owns durable conversation and run state, business records, tool-call/effect records, queues, policies, idempotency, budgets, generation fencing, provider execution, and receipts.

Plan 3 describes this division in §§3, 6 and 7. Plan 4 makes the phase boundary especially clear: **P4 is “Core durability and effects”; P5 is “Role 2a agent runtime.”**

## **Where P4 code belongs**

| P4 responsibility                                                | Ownership            |
| ---------------------------------------------------------------- | -------------------- |
| Transactional inbound acceptance, deduplication and outbox       | Role 2b              |
| River workers, dispatch, leases, retries and dead-letter/replay  | Role 2b              |
| Run and tool-call callback persistence                           | Role 2b              |
| Idempotency and UNKNOWN reconciliation                           | Role 2b              |
| Generation fencing and human-takeover enforcement                | Role 2b              |
| Budget accounting and hard-stop enforcement                      | Role 2b              |
| Booking and webhook authorization/execution                      | Role 2b              |
| Agent wake/dispatch interface                                    | Role 2b              |
| Fake agent/Sprite implementations used in P4 tests               | Test fixtures only   |
| Actual model loop, prompt orchestration and Sprite agent service | Role 2a — P5, not P4 |

The important distinction is that **the agent may propose an effect, but Core decides whether it is permitted and executes it**. For example, the `book`, `escalate`, and `respond` tools are effect proposals. Core verifies policy, tenant, generation, idempotency and budget before authorizing the consequential operation. The shared `distance-agent-runtime/v1` contract describes the interaction; it does not transfer authority to Role 2a.

## **How we enforce the boundary**

I would make this a hard architectural gate, not just a coding convention.

**1. Enforce package ownership and dependency direction.**

The intended separation in plan 3 is:

**Role 2a — Agent**

`distance/agent`

Model loop, tool selection, bounded reasoning, customer response and proposals.

Versioned contracts and scoped API

**Role 2b — Core**

`distance/core` and Core-owned persistence/adapters

Durable state, authorization, River workers, effects, budgets, fencing and receipts.

**Shared contracts**

Versioned request/response schemas and typed errors only. No database access, provider execution or independent policy authority.

Role 2a must not import Core persistence, River, database or effect-execution packages. Core must not depend on the agent implementation, prompts or model loop. Both can depend on the versioned contract.

Use the actual package names already present in the P3 implementation rather than forcing a directory rename during P4.

**2. Enforce authority at runtime.**

Role 2a must never receive a direct PostgreSQL connection or unrestricted business-provider credentials. Every consequential request must reach Core through a tenant- and run-scoped interface. Core independently checks authorization at the point of execution. A decision made by the model is never treated as authorization.

**3. Add automated architectural tests.**

P4 should add or extend tests that fail when:

- Role 2a imports Core's database, River or effect-execution packages.
- Role 2a gains direct database or business-provider access.
- Core imports the Role 2a implementation or relies on model-generated policy decisions.
- A tool proposal can execute without Core authorization.
- A stale generation, invalid tenant or exhausted budget can produce an external effect.
- UI code accesses Core's database directly.

These checks should run in CI, not depend on a reviewer remembering to inspect every import.

**4. Require role classification in the P4 review packet.**

Every changed production file should be classified as `Role 2b`, `Shared contract`, or `Test fixture`. Anything classified as Role 2a implementation is outside P4 scope. The boundary audit should inspect both imports and actual authority, since a package can be named correctly while still implementing the wrong responsibility.

## **One important instruction for the coding agent**

I would add this binding rule to the P4 execution instructions:

> **P4 ownership invariant:** P4 implements Role 2b Core durability and effects only. The only permitted Role 2a references are versioned protocol contracts, narrow dispatch/callback interfaces, and deterministic test doubles. Do not implement or expand the Role 2a agent loop, model adapter, prompts, Sprite service, or agent-side business-effect execution. Role 2a may propose actions; Role 2b remains the sole authority for durable state, authorization, budgets, fencing and consequential effects. Add automated dependency-direction and authority-boundary tests. Any boundary violation is a P4 blocker, not a deferred cleanup.

One naming detail is worth calling out: the planning files live under `distance-agent-2a/plans/`, but that folder name does **not** make every phase in those plans Role 2a work. The architecture and phase definitions establish ownership.

Sources: [Plan 3 — architecture, Role 2a and Role 2b responsibilities](https://github.com/PithomLabs/miniapps/blob/main/distance-agent-2a/plans/plan3.md?utm_source=chatgpt.com) · [Plan 4 — P4/P5 phase boundaries](https://github.com/PithomLabs/miniapps/blob/main/distance-agent-2a/plans/plan4.md?utm_source=chatgpt.com).

**My recommendation:** keep P4 entirely on the Core side, enforce the boundary with compile-time dependency checks and runtime authorization tests, and do not let the coding agent pull P5 work forward under the guise of completing P4.


**P4 belongs to Role 2b — not Role 2a.** I have cross-checked the Miniapp Studio 4 context against the Distance technical handbook, Plan v3, Plan v4, and the P0-8 inventory.

There is a clear architectural distinction, and we should enforce it throughout implementation.

## **1. The correct role assignment**

The project has three distinct responsibilities:

| Role    | Responsibility                                                       | Where it belongs        |
| ------- | -------------------------------------------------------------------- | ----------------------- |
| Role 1  | Miniapp Studio authoring, governance, approval and deployment        | Miniapp Studio          |
| Role 2a | Bounded AI conversational-agent runtime                              | `distance-agent-2a/`    |
| Role 2b | Deterministic business authority, persistence and workflow execution | `distance-agent-2b-ui/` |

Role 2a is the intelligence that understands customers and proposes actions.

Role 2b is the authority that decides whether those actions are permitted, executes them, and guarantees that their outcomes remain correct.

This separation is a fundamental architectural invariant, not merely a directory organization preference.&#x20;

distance-miniapps-technical-handbook.md



## **2. Where P4 belongs**

Your P4 scope is explicitly titled **Core durability and effects**.

The Plan v4 defines it as follows:

| P4 responsibility                         | Owner   |
| ----------------------------------------- | ------- |
| Transactional inbox/outbox                | Role 2b |
| River worker lifecycle                    | Role 2b |
| Stable run IDs and dispatch               | Role 2b |
| Idempotent callback reception             | Role 2b |
| Leases, attempts and deadlines            | Role 2b |
| Dead-letter, replay and reconciliation    | Role 2b |
| UNKNOWN outcome handling                  | Role 2b |
| Booking hold/confirm/expiry               | Role 2b |
| Signed CRM webhook execution              | Role 2b |
| Atomic generation fencing                 | Role 2b |
| Race-safe budget enforcement              | Role 2b |
| Crash/replay/concurrency acceptance tests | Role 2b |

plan4(20261208-094257).md

Notice the sequencing:

- P3: Contracts and Role 2b data model.
- P4: Core durability and effects.
- P5: Role 2a agent runtime.
- P6: Two-way Slack.
- P7: Minimal UI.

This is deliberate. P4 establishes the durable authority that P5's agent runtime will depend on.

plan4(20261208-094257).md

## **3. How we prevent code from going into the wrong role**

I recommend enforcing the following boundaries before and during implementation.

**Role 2a — Agent runtime**

Bounded intelligence

- LLM/model integration.
- Conversational loop.
- Customer-language interpretation.
- Tool selection and arguments.
- Knowledge retrieval.
- Structured action proposals.
- Agent-side callback client.
- Per-turn execution and usage reporting.

Explicit prohibitions:

- No direct PostgreSQL access.
- No direct CRM/calendar credentials.
- No unrestricted external effects.
- No authoritative business state on Sprite storage.

  **Role 2b — Core**

Business authority

- Database and domain models.
- Transactional inbox/outbox.
- Workflow workers.
- Durable run lifecycle.
- Callback reception and deduplication.
- Effect authorization.
- Booking and webhook execution.
- Generation fencing.
- Budget enforcement.
- Audit receipts and reconciliation.

  **Shared contracts**

Neither role owns the shared contract exclusively

- Versioned runtime contracts.
- Tool schemas.
- Run-start and completion messages.
- Callback payloads.
- Idempotency identities.
- Generation/fencing semantics.
- Error and UNKNOWN definitions.

Shared contracts belong in the root `contracts/` area. Both roles consume them through stable public interfaces, not private package imports.

One important distinction: Role 2a can send a callback, but Role 2b owns callback acceptance, deduplication, persistence and the resulting business state.

Similarly, Role 2a can propose a booking, but Role 2b authorizes and executes it.

This is consistent with the technical handbook's explicit authority model.&#x20;

distance-miniapps-technical-handbook.md



## **4. How I would enforce this during coding**

For P4, I would impose six implementation rules.

**Rule 1 — Explicit file ownership**

Before editing, classify every work unit by:

- Owning role.
- Exact destination package/directory.
- Public contract consumed or produced.
- Dependencies allowed.
- Dependencies prohibited.
- Acceptance tests.

No ambiguous ownership.

**Rule 2 — Contract first**

Role 2a and Role 2b must communicate through versioned contracts.

Neither role gets to import the other's private implementation packages.

**Rule 3 — Separate implementation ownership**

P4 Core implementation goes into the Core portion of `distance-agent-2b-ui/`, not the Role 2a runtime.

Role 2a's implementation belongs in `distance-agent-2a/`.

**Rule 4 — Enforce boundaries in tests**

Examples:

- Role 2a must not have a database connection.
- Role 2a must not possess booking-provider credentials.
- Role 2b must reject unauthorized effects even when proposed by a valid agent run.
- Duplicate callbacks must not produce duplicate business effects.
- Stale generations must not execute effects.
- Budget checks must remain correct under concurrent requests.

**Rule 5 — Test the roles together**

Use a fake Role 2a client when testing P4.

The Core should demonstrate correct behavior even when its agent is duplicated, delayed, restarted, or unavailable.

**Rule 6 — Independent acceptance evidence**

P4 must produce its own crash, replay, idempotency, concurrency and PostgreSQL 18 test evidence. Passing Role 2a tests must never compensate for a failing Core invariant.

The handbook also explicitly requires separate ownership, disjoint file ownership, frozen interfaces and cross-lane regression gates.&#x20;

distance-miniapps-technical-handbook.md



## **5. One existing ambiguity we should resolve**

I found something important in Plan v4.

The sibling directory `distance-agent-2b-ui/` was recorded as empty in the P0-8 inventory. Plan v4's OQ3 explicitly leaves open whether P3, P4, P6 and P7 planning units should move into that directory.

The inventory establishes the safe default: keep the existing consolidated plan until an explicit split is made, and never duplicate planning content.&#x20;

plan4(20261208-094257).md

p0-8-inventory.md



This is a documentation and planning-location question. It does not change the architectural fact that P4 is Role 2b's responsibility.

## **6. My operating interpretation of Miniapp Studio 4**

I want to establish this as the working interpretation for the continuing P4 execution:

1. **Target:** `PithomLabs/miniapps`, main branch at the specified baseline `7f9e8a1`.
2. **Objective:** Execute Distance P4 — Core durability and effects.
3. **Primary ownership:** Role 2b.
4. **Role 2a:** Remains a separate bounded conversational runtime. Do not move Core responsibilities into it.
5. **Studio:** Remains the Role 1 governance and deployment authority. Do not turn P4 into an unrelated Studio refactoring exercise.
6. **Interfaces:** Shared, versioned contracts. No private imports or duplicated authority.
7. **Acceptance:** PostgreSQL 18 failure/concurrency testing, durability, fencing, idempotency, recovery and evidence.
8. **Implementation discipline:** Preserve existing valid work, honor the approved architecture, and do not expand scope without justification.

**The most important distinction:** The coding agent performing P4 is not itself Role 2a or Role 2b. It is implementing the Role 2b subsystem. The resulting deployed application must preserve the separation between the two runtime roles.

I will use that distinction when interpreting subsequent implementation reports, reviewing changed files, identifying architectural violations, and determining whether P4 is actually complete.

That is how we avoid accidentally building a powerful agent that also becomes its own database, authorization engine and business-effects executor. That would defeat the entire architecture.