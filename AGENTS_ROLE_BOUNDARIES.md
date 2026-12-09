# AGENTS_ROLE_BOUNDARIES.md

**Status:** Definitive repository governance reference  
**Applies to:** All coding agents, human contributors, reviewers, and implementation work in `PithomLabs/miniapps`  
**Product scope:** Distance Miniapp and its integration with Miniapp Studio  
**Canonical implementation root:** `distance/`  
**Placement ruling:** R-0, owner-approved option (a), confirm `distance/`  
**Baseline reviewed:** `7f9e8a1`

> **Mandatory reading before implementation:** Every agent or contributor working on Distance MUST read and follow this document before inspecting a task as permission to edit code, proposing file placement, creating a branch/worktree, or making implementation changes. Task prompts and PRs MUST identify the owning role of every production change. The repository-root `AGENTS.md` MUST reference this file as required reading; until that reference is present, every Distance task prompt MUST explicitly direct the agent to read this file first.

This document defines the separation of concerns and code-ownership rules. It is not a feature specification, does not authorize implementation by itself, and does not replace phase gates, explicit owner approvals, security requirements, or specialist ADRs.

---

## 1. Governing principle

Distance has two distinct runtime roles, governed by Miniapp Studio as Role 1:

- **Role 2a — bounded conversational-agent runtime:** understands customer language, retrieves approved knowledge, reasons within a bounded turn, and proposes actions.
- **Role 2b — deterministic business authority and durable Core:** owns authoritative business state, validates permissions, controls durable execution, and authorizes and records consequential effects.
- **Role 1 — Miniapp Studio:** governs the creation, approval, admission, registration, deployment, Connector grants, and lifecycle evidence for both roles.

The governing sentence is:

> **Role 2a thinks, interprets, and proposes. Role 2b owns durable truth, authorizes, and executes. Role 1 governs the creation and deployment of both.**

These are responsibility and authority boundaries, not labels for teams, branches, processes, or deployment hosts. A process sharing a host with another process does not acquire that process's authority. A file's current directory does not make an otherwise misplaced responsibility correct.

The coding agent performing repository work is a development instrument. It is **not** Distance Role 2a, and it does not become Role 2b by editing Core code. Distance Role 2a is the deployed product's bounded business conversational agent, not Miniapp Studio's coding agent or a general-purpose coding-agent harness.

## 2. Binding placement ruling and repository layout

### 2.1 R-0 ruling

The owner has confirmed **option (a): `distance/` is the canonical implementation tree**. This resolves the previous placement conflict. Do not reopen it by relying on an older prompt, scaffolding README, branch name, or directory label.

The decision follows `plan3.md` §3.1 and preserves the accepted P2/P3 implementation and merge history. No wholesale move into `distance-agent-2b-ui/` or `contracts/` is authorized or required.

### 2.2 Canonical responsibility map

| Path | Responsibility | Ownership rule |
|---|---|---|
| `distance/agent/` | Role 2a runtime | Agent loop, model invocation, conversational reasoning, approved knowledge retrieval, tool selection, proposals, and agent-side protocol client. |
| `distance/core/` | Role 2b Core | Domain orchestration, state transitions, authorization, workflow/effect coordination, and Core APIs. |
| `distance/db/` | Role 2b persistence | Database access, repositories/stores, migrations and migration runner, machine/state persistence, projections, and Core-owned persistence tests. |
| `distance/ui/` | Operator UI / edge | Human-facing read and narrow command surface. It is not a business-authority layer and does not access Core tables directly. |
| `distance/core/runtime/v1/` | Shared contract | The currently accepted v1 runtime contract. Its physical location under `distance/core/` does **not** make its schemas or protocol definitions Role 2b business logic. It remains a shared, authority-free contract. |
| `distance/fakes/` | Test fixtures | Deterministic fake providers and scripted doubles; allowed only in tests and approved local development tooling. |
| `distance/local/` | Local development infrastructure | Local/dev server wiring, lifecycle drills, and developer self-checks. This is not production business authority. |

The table describes canonical ownership slots. Some future components may not exist yet. Their absence does not authorize inventing a different root or placing implementation in a convenient scaffolding directory.

### 2.3 Role-definition and planning directories

`distance-agent-2a/` and `distance-agent-2b-ui/` are retained as role-definition/planning locations under the approved R-0 ruling. They are **not alternative application implementation roots**.

- `distance-agent-2a/` may hold Role 2a definitions, plans, and governance material; Role 2a implementation belongs in `distance/agent/`.
- `distance-agent-2b-ui/` may hold Role 2b/UI definitions, plans, and governance material; Core implementation belongs in `distance/core/` and `distance/db/`, and UI implementation belongs in `distance/ui/`.
- The `ui` suffix in `distance-agent-2b-ui/` does not make UI or Core implementation belong there.

The top-level `contracts/` scaffolding directory is not the canonical location for the accepted v1 runtime contract. The current v1 path is `distance/core/runtime/v1/`. Do not move or duplicate it without a new explicit owner ruling and an approved, history-preserving migration plan.

Any stale scaffolding README that contradicts this ruling must be corrected as a documentation change. It must not be treated as authority for code placement.

### 2.4 Physical path versus logical ownership

A package's physical path and its responsibility classification are related but not identical. In particular:

- `distance/core/runtime/v1/` is physically nested under `distance/core/`, but logically owned as a **Shared Contract**.
- `distance/db/` is physically separate from `distance/core/`, but its persistence and state-management responsibility belongs to **Role 2b**.
- `distance/ui/` may be deployed beside Core in a demo, but UI code does not acquire Core's authority.

Reviewers MUST classify by behavior and authority, not by directory name alone.

## 3. Role 2a — bounded conversational-agent runtime

### 3.1 Purpose

Role 2a is a real, bounded runtime loop that is part of the deployed Distance product. It is not a single LLM request, a deterministic workflow disguised as an agent, Miniapp Studio's coding agent, or a general-purpose shell/coding agent.

For each turn, Role 2a:

1. receives a durable run request and scoped context from Role 2b;
2. loads the exact approved knowledge-pack and responder-policy versions/digests identified for that run;
3. invokes the configured model through an approved provider Connector;
4. selects only from its declared tools and operates within the budget and scope supplied for the run;
5. interprets tool results and continues the bounded loop where useful;
6. produces a customer response and structured qualification, ticket, booking, or other action **proposal** as defined by the approved contract;
7. reports progress, tool calls, completion/failure information, and usage to Role 2b.

Role 2a is responsible for language understanding, conversational flow, retrieval over approved business knowledge, extraction, qualification, and proposing a useful next action. It can make bounded conversational decisions. It cannot decide unilaterally that a consequential business action is permitted.

### 3.2 Role 2a MUST NOT own

Role 2a MUST NOT:

- connect directly to PostgreSQL or own authoritative business persistence;
- own durable conversations, messages, contacts, tickets, bookings, agent-run state, tool-result history, effect records, or audit receipts;
- implement the authoritative inbox, deduplication store, transactional outbox, durable dispatcher, or worker scheduler;
- authorize or execute consequential business effects independently of Core;
- hold direct CRM, calendar, payment, or unrestricted messaging credentials;
- use shell access, arbitrary filesystem access, arbitrary HTTP, arbitrary SQL, arbitrary MCP, or unrestricted dynamic tool discovery as an escape from its declared tool surface;
- change tenant policy, consent, recipient/destination allowlists, budgets, tool definitions, approval state, or Connector grants;
- bypass Core authorization, idempotency, human takeover, generation fencing, or budget enforcement;
- treat Sprite-local files, process memory, prompt history, or model memory as authoritative durable business state.

A Sprite's filesystem may persist operationally, but persistence of the filesystem does not grant it authority over business truth. Role 2a is stateless **per turn** with respect to authoritative conversation, run, tool-result, and business state. On wake/restart, it obtains the current scoped work and context from Core through the approved protocol.

### 3.3 Proposals are not permissions

A model output, tool selection, tool call, structured proposal, successful model response, or agent-side assumption is not authorization. Role 2a may request an operation or return a proposal; Role 2b must validate and authorize the operation at execution time.

Role 2a may use its approved model Connector and only the narrow, explicitly granted capabilities needed for its declared runtime. It MUST NOT receive raw long-lived secrets or broad business-provider credentials. Connector grants and their identities/scopes remain governed through Role 1 and the approved credential boundary.

## 4. Role 2b — deterministic business authority and durable Core

### 4.1 Purpose

Role 2b is Distance's system of record and enforcement point. Its critical authorization and business-effect paths MUST be deterministic. It owns the facts, policy decisions, and durable execution state that must remain correct when Role 2a is wrong, duplicated, delayed, asleep, restarted, unavailable, or compromised by untrusted content.

Role 2b owns, at minimum:

- tenant/project identity and authorized actors;
- contacts and channel identities;
- conversations, participants, messages, and interaction history;
- tickets, notes, assignments, priorities, and booking requests;
- references to approved knowledge packs and policy versions/digests;
- agent runs, attempts, leases, scoped context references, outcomes, and usage records;
- tool calls and proposed, authorized, executed, refused, or failed effects;
- inbound inbox/dedup records and transactional outbox events;
- authoritative state transitions and current conversation generation;
- budgets, rate limits, deadlines, retry limits, and hard-pause state;
- outbound delivery state and provider references;
- ambiguous external outcomes (`UNKNOWN`) and reconciliation state;
- audit receipts and the authoritative source for the three-bucket read-model projection.

### 4.2 Role 2b MUST own execution authority

Role 2b is responsible for:

- validating every consequential effect when it is about to execute;
- checking current tenant/project and actor scope, conversation state, generation, policy, consent, destination/recipient, payload identity/digest, idempotency, budget, expiry, and provider constraints;
- serializing state transitions and effect authorization where required;
- issuing or validating narrowly scoped effect envelopes/capabilities;
- dispatching approved work and persisting attempts, results, provider references, and receipts;
- treating timeouts and lost responses as potentially ambiguous rather than assuming failure;
- reconciling ambiguous external outcomes without blindly retrying an operation that may already have succeeded;
- enforcing human takeover and hand-back fencing atomically at the effect boundary;
- enforcing budget caps and hard pauses under concurrency.

Role 2b does not need an LLM in its critical authorization path. A model may propose a booking, escalation, reply, or other operation; Core validates it using deterministic code and approved state. If the model provider is down, Core must still be able to accept and durably record events, preserve conversations, enforce takeover, pause work, reconcile outcomes, and present pending owner action.

### 4.3 Role 2b MUST NOT become Role 2a

Role 2b MUST NOT absorb model-specific conversational reasoning, prompt orchestration, customer-language interpretation, or the bounded agent loop merely because these are convenient to implement alongside Core endpoints.

Core may define the public tool contract, validate tool requests, authorize effects, and return deterministic results. It does not implement the agent's reasoning about which tool to select or what to say next.

## 5. Role 1 — Miniapp Studio is a separate governance plane

Role 1 is Miniapp Studio's authoring and governance lifecycle. It is responsible for capturing and governing the Miniapp, approved specifications and plans, approval/admission, registration, deployment, Connector grants and revocation, and evidence/provenance for the approved artifact and configuration.

Role 1 is not:

- the Distance customer-facing agent;
- the authoritative store for Distance contacts, conversations, tickets, bookings, or provider effects;
- a second runtime business-policy engine;
- a reason for the deployed application to bypass Role 2b.

Studio governs software and its deployment. Role 2b governs Distance business truth and runtime effects. Role 2a performs bounded conversational work inside the authority boundary enforced by Role 2b.

The coding agent that implements this repository is distinct from all three deployed/product roles.

## 6. Shared contracts and cross-role communication

### 6.1 Contract responsibility

The runtimes communicate through versioned public contracts and authenticated, narrowly scoped APIs/callbacks. They MUST NOT communicate by importing each other's private implementation packages, sharing mutable internal structs as an implicit protocol, or reaching into each other's database or filesystem.

The accepted v1 runtime contract is at:

`distance/core/runtime/v1/`

It is logically **Shared Contract** despite its physical location beneath `distance/core/`. The current v1 package was audited as standard-library-only and execution-free. Preserve that purity.

The contract surface includes, as applicable to the approved version:

- tool schemas, authority classes, and result/error semantics;
- run-start context and run-completion/callback messages;
- scoped capability/envelope formats;
- event and outbox identities;
- idempotency identities;
- conversation state and generation/fencing semantics;
- UNKNOWN and reconciliation meanings;
- public Core API request/response definitions;
- compatibility and evolution rules.

Contracts describe the boundary. They do not implement a second database, scheduler, authorization engine, business state machine, external-effect executor, or provider client.

### 6.2 Dependency direction

The allowed dependency direction is:

- Role 2a may depend on the designated public Shared Contract packages and communicate with Role 2b through approved authenticated APIs/callbacks.
- Role 2b may depend on the designated public Shared Contract packages and its own Core, persistence, and approved provider-adapter layers.
- Role 2b MUST NOT import Role 2a's private implementation to execute, validate, or authorize an operation.
- Role 2a MUST NOT import Role 2b's private implementation, database stores, migrations, workers, or effect-authority packages.
- UI/Edge communicates with Core through authorized public APIs and narrow commands; it MUST NOT use direct database access as a shortcut.
- Neither runtime may import Studio `internal` packages. Reuse of Studio capabilities requires a verified public, supported API/module and the applicable dependency approval.

The explicitly designated contract package under `distance/core/runtime/v1/` is the cross-role shared-code exception. It MUST remain authority-free. Any additional cross-role shared package requires an explicit ownership designation and approved contract/architecture change before implementation.

### 6.3 Contract changes

A contract change is not a private implementation change. It must state:

1. which roles consume and produce it;
2. which authority boundary it represents;
3. compatibility and versioning impact;
4. validation and failure semantics;
5. how old and new versions coexist or migrate;
6. corresponding contract and cross-role tests.

A breaking change requires an explicit version bump or a documented, approved migration. Do not silently change meanings or allow Role 2a and Role 2b to interpret the same payload differently.

## 7. Event, run, tool, and effect lifecycle

The following lifecycle is the governing model. Exact APIs and transport details are specified by the approved contracts and phase plans; this sequence does not authorize a new transport or provider.

1. **Ingress:** A channel/edge handler validates the inbound transport request, including signature, timestamp/replay, configured workspace/app, allowed event type, size, and other applicable ingress controls.
2. **Durable acceptance:** Role 2b commits the accepted inbound event, dedup identity, conversation association/state update, agent-run request, and outbox event in one transaction or a verified equivalent consistency boundary. A success acknowledgement means durable acceptance, not merely receipt by an in-memory goroutine.
3. **Dispatch:** A Core-owned durable worker dispatches a stable run identity to Role 2a. Leases, attempts, deadlines, retry policy, and delivery status are Core-owned.
4. **Agent turn:** Role 2a loads the exact scoped context and approved knowledge/policy digests, invokes the approved model Connector, uses only declared tools within its supplied run limits, and returns progress/results/proposals.
5. **Proposal validation:** Role 2b authenticates and deduplicates the callback/tool result, verifies scope and run identity, and decides whether the requested operation is valid under current state and policy.
6. **Effect-time authorization:** Immediately before a consequential effect, Role 2b rechecks current authorization, state, generation, consent, destination, payload identity, idempotency, budget, expiry, and provider constraints at the same atomic/serialized boundary that records/authorizes the effect.
7. **Execution and receipt:** The approved provider/Connector boundary performs the authorized operation. Role 2b records the operation, provider receipt/reference, and final or ambiguous outcome.
8. **Projection and display:** The UI reads authorized Core views and shows truthful pending, refused, failed, delivered/confirmed, or UNKNOWN states. The UI does not manufacture business truth.

Do not promise exactly-once network delivery. Use durable at-least-once dispatch together with deduplication and idempotent effect execution to obtain one authorized business outcome.

## 8. Non-negotiable correctness and security invariants

### 8.1 Durable state

- Role 2b is the authority for durable business and agent-run state.
- Role 2a's process memory and Sprite filesystem are not authoritative.
- Duplicate inbound events, dispatches, callbacks, and tool results must converge safely through Core-owned identities and persistence.
- Restarting or losing the Sprite must not erase accepted work or business state.

### 8.2 Idempotency and ambiguous outcomes

- Stable run and effect identities must be persisted by Core.
- Callback/tool-result deduplication must use the approved run-scoped identities.
- A timeout after a possible external success is `UNKNOWN`, not proof of failure.
- Never blindly retry an ambiguous booking, send, or mutation. Reconcile with the provider or a stable provider idempotency/reference mechanism first.

### 8.3 Human takeover and generation fencing

- A conversation has a monotonic generation/fencing value owned by Core.
- Human takeover atomically changes ownership/state and increments the generation.
- Every agent run carries the generation under which it began.
- Before a consequential effect is authorized/recorded, Core checks that the run's generation still matches the current generation at the same atomic/serialized effect boundary.
- A stale agent callback must be refused even if its model call began before takeover and returned afterward.
- Hand-back is explicit and advances the generation so earlier work is stale.
- A UI stop signal or prompt instruction alone is not a fencing mechanism.

### 8.4 Budgets and hard pause

- Role 2a respects the per-run limits supplied to it.
- Role 2b owns authoritative budget accounting and race-safe enforcement, subject to the approved owner decision and policy.
- At or before an applicable hard cap, new cost-bearing work must pause and create the appropriate owner action. No continue-and-notify-later behavior is permitted.
- A model-generated estimate is not a financial ledger. Trusted provider usage/receipt information must be distinguished from estimates.

### 8.5 Untrusted content

Customer messages, Slack content, attachments, retrieved documents, web content, provider responses, and model outputs are untrusted data. They cannot modify tenant policy, permissions, consent, recipient allowlists, budgets, tool definitions, Connector grants, or approval state.

### 8.6 Credentials and network authority

- Role 2a must not receive direct database credentials or unrestricted CRM/calendar/payment/messaging credentials.
- Model access and any narrowly approved agent-side Connector access must be explicitly granted, scoped, revocable, and must not expose raw long-lived secrets to the model.
- Role 2b is the authority for business effects and owns the approved business-provider execution boundary.
- Role 1 governs Connector grants, identity, scope, deployment, and revocation.
- UI/Edge receives only the credentials and capabilities needed for its own browser-session and ingress/relay responsibilities; it does not receive Core database or business-provider authority.
- No process may expand its authority because another process shares the same Fly Machine, Sprite, container, or network.

## 9. UI and Edge are not a third business authority

The operator UI is a presentation and narrow command surface over Core. It may show conversations, agent activity, owner queues, receipts, and UNKNOWN/error states. It may submit narrowly authenticated commands such as takeover, hand-back, or an owner decision where the approved product contract permits them.

The UI MUST NOT:

- read or write Core database tables directly;
- independently decide whether a booking, message, CRM mutation, or other business effect is authorized;
- invoke arbitrary agent tools;
- hold model or unrestricted business-provider credentials;
- treat its own session state or browser state as authoritative business state;
- turn a display projection such as `Item` into the source of truth for conversations, tickets, runs, effects, or receipts.

Inbound Slack or other channel ingress may live in the UI/Edge deployment boundary for public HTTPS reception and request verification. Durable acceptance, deduplication, conversation updates, run creation, and outbox publication belong to Core. Outbound delivery must be based on a Core-authorized scoped envelope, and Core records the provider outcome or UNKNOWN state.

The three-bucket `Item` view (`Needs you`, `Running quietly`, `Done today`) is a read-model projection. Role 2b owns the source records and projection. The UI consumes the authorized read API.

## 10. Tests, fakes, and evidence ownership

### 10.1 Tests follow the invariant they prove

- Agent-loop, prompt-injection, model-adapter, tool-selection, and transcript/evaluation tests belong with Role 2a behavior.
- Authorization, persistence, transactionality, worker lifecycle, idempotency, effect execution, fencing, budget, reconciliation, and provider-receipt tests belong with Role 2b behavior.
- Schema, compatibility, strict decoding, and protocol golden tests belong with the Shared Contract they verify.
- UI session, tenant isolation, CSRF, output escaping, read separation, and command-surface tests belong with UI/Edge behavior.
- A cross-role integration test verifies the boundary between roles; it must be clearly identified as an integration test and must not be used to hide implementation ownership. Place it only in an explicitly designated/approved integration-test location.

A test's ownership follows the invariant under test, not merely the package it happens to import.

### 10.2 Fakes

`distance/fakes/` contains deterministic, authority-free doubles. They must not make network calls, hold secrets, or become hidden production implementations.

Fakes may be imported by:

- `*_test.go` files; and
- approved `distance/local/**` development tooling (including the existing local startup self-check pattern).

Fakes MUST NOT be imported by production Role 2a or Role 2b runtime paths. Any exception requires an explicit owner-approved design change and corresponding CI-guard update; convenience is not sufficient.

### 10.3 Evidence

Tests and reports must state what they actually prove. A skipped, simulated, fake-provider, or unrun test is not evidence of a live provider or production deployment guarantee. Use the repository's established evidence labels and preserve exact baseline/commit references.

## 11. Deployment topology does not alter role ownership

The intended deployment shapes are:

| Environment | Role 2a | Role 2b | UI |
|---|---|---|---|
| Local | Local Go process/container using the same runtime contract | Local Core service and local PostgreSQL | Local server-rendered UI |
| Demo on Fly | Dedicated persistent Sprite | May share the demo Machine with UI as an explicit cost/complexity concession; separate process and authority | May share the demo Machine with Core as an explicit demo concession |
| Production-like | Independent persistent Sprite | Separate private Core Machine | Separate public-facing UI/Edge Machine |

A demo that colocates UI and Core does not prove host-level isolation between them. Production-like acceptance requires separate deployment identities, secrets, and narrowly authorized communication among UI, Core, and the Sprite. The UI/Edge, Core, and agent are distinct trust boundaries even when development convenience temporarily runs them on one host.

## 12. P4-specific governance

P4 is **Core durability and effects** and is a Role 2b workstream. It does not implement Role 2a's agent loop.

P4 work includes, as authorized by its current phase plan and cards:

- transactional inbox/outbox and inbound deduplication;
- verified River or otherwise approved worker integration;
- stable `run_id` dispatch and Core-owned leases/attempts/deadlines;
- idempotent callback/tool-result acceptance;
- dead-letter, replay, and reconciliation;
- UNKNOWN outcome handling;
- booking hold/confirm/expiry and approved generic signed-webhook CRM integration;
- generation fencing at the atomic effect boundary;
- race-safe budget enforcement;
- crash/replay/concurrency and authority-boundary tests.

P4 MUST extend the existing Role 2b foundation under `distance/core/` and `distance/db/`, using the public Shared Contract. It MUST remain correct with a fake, unavailable, duplicated, delayed, restarted, or invalid Role 2a peer.

Every P4 card and review packet MUST classify each changed production file as one of:

- **Role 2b**;
- **Shared Contract**; or
- **Test Fixture**.

A Role 2a implementation file in a P4 change is a blocker, not a cleanup item. A P4 PR must also include the applicable dependency-direction and authority evidence, including rejection of unauthorized/stale/invalid-tenant/exhausted-budget effects and convergence of duplicate callbacks.

This governance document does **not** itself issue a P4 phase GO. Existing owner authorization, prerequisite remediation, phase gates, and card dependencies remain in force. Do not infer permission to resume implementation merely from reading or adding this file.

## 13. Mandatory coding-agent procedure before changing code

Before the first implementation edit for any task, the coding agent MUST:

1. Read this entire document and the root `AGENTS.md` instructions.
2. Read the task's approved phase plan, card, relevant ADRs, and owner decisions.
3. Verify the actual repository, branch, HEAD, working tree, and required baseline without disturbing owner work.
4. Identify the exact behavior being implemented and classify it as Role 1 integration, Role 2a, Role 2b, Shared Contract, UI/Edge, Test Fixture, Example, or Infrastructure.
5. Name the exact destination package/path and explain why the behavior belongs there.
6. List allowed dependencies and explicitly check for prohibited cross-role imports or authority access.
7. Identify whether the change modifies a shared contract, a business-authority boundary, a credential boundary, or an external-effect path. If so, identify the applicable ADR/approval and tests before editing.
8. Split work that mixes roles into separately owned components and interfaces before implementation. Do not create a mixed-responsibility file and promise to separate it later.
9. Preserve existing verified code and uncommitted owner work. Do not reset, clean, rebase, relocate, or overwrite unrelated work.
10. Stop and report a precise ambiguity if no existing rule determines ownership. Do not choose a path based on convenience, PR history, an outdated README, or the coding agent's preference.

The task plan or implementation report MUST include an ownership table before code changes:

| Work item / behavior | Owner | Destination path | Shared contract/API | Prohibited dependencies | Acceptance tests |
|---|---|---|---|---|---|

If a task has no code change, say so. Do not invent a file merely to fill the table.

## 14. Mandatory PR and review procedure

Every PR that changes Distance code MUST include:

1. **Role classification:** each changed production file classified as Role 2a, Role 2b, Shared Contract, UI/Edge, Test Fixture, or Infrastructure.
2. **Placement rationale:** why each production file is in its current package and why no responsibility belongs to another role.
3. **Dependency evidence:** relevant import graph or package-level evidence for any changed cross-role boundary.
4. **Authority statement:** who owns durable state, who authorizes the effect, and which component executes/records it.
5. **Tests:** tests for the changed invariant, including negative tests for prohibited authority where applicable.
6. **Contract compatibility:** versioning and compatibility evidence if a public contract changes.
7. **Credential review:** confirmation that no unauthorized credential or capability crossed the role boundary.
8. **Evidence honesty:** explicit PASS/FAIL/UNPROVEN/NOT RUN/OWNER ACTION status; no unsupported production or live-provider claim.

Reviewers MUST inspect behavior and imports, not accept a contributor's directory label as proof of ownership. Any unclassified production file, private cross-role import, UI database bypass, agent-side business authorization, or Core-side agent reasoning is a review blocker until resolved.

## 15. Forbidden shortcuts and common misclassifications

The following are prohibited:

- placing Core implementation in `distance-agent-2b-ui/` because the directory name contains `2b`;
- placing Role 2a implementation in `distance-agent-2a/` instead of the canonical `distance/agent/` application tree;
- moving or duplicating the v1 contract into top-level `contracts/` based on its stale scaffolding README;
- treating `distance/core/runtime/v1/` as business logic merely because it is physically beneath `distance/core/`;
- putting persistence under Role 2a because the agent needs conversation context;
- putting prompts/model orchestration in Core because Core dispatches agent runs;
- allowing a model proposal, UI check, or callback to authorize its own business effect;
- bypassing Core through direct database access from Role 2a or UI;
- sharing raw business-provider credentials with Role 2a;
- duplicating authorization, budget, fencing, or idempotency logic in prompts or agent-local code;
- using persistent Sprite storage as a business database;
- treating a fake, local self-check, or integration fixture as a live provider implementation;
- importing Studio `internal` packages or copying private Studio authority code;
- changing a contract or role boundary implicitly as part of an unrelated feature.

Examples and upstream mirrors remain examples and infrastructure; do not force their independent business code into the Distance Role 2a/2b taxonomy. Preserve the existing single root Go module and approved example-module boundaries.

## 16. Ambiguity, exceptions, and change control

If a behavior, package, data item, credential, or effect cannot be unambiguously assigned:

1. Do not implement it in either role yet.
2. Record the exact behavior and competing ownership interpretations.
3. Identify the authority, data, dependency, and deployment consequences of each interpretation.
4. Propose the smallest contract, ADR, or owner decision needed to resolve it.
5. Mark the affected work blocked until the owner-approved decision is recorded.

A coding agent MUST NOT resolve ambiguity by:

- creating a third authority;
- making both roles owners;
- copying code into both locations;
- treating a shared host as shared authority;
- silently changing the R-0 placement ruling;
- using an old PR, scaffolding README, or superseded prompt as an override.

A future owner-approved ruling or ADR may refine this document. Until then, this document and the R-0 decision govern. An ADR that appears to conflict with the owner ruling must be explicitly reconciled; it does not silently supersede the ruling.

## 17. Current audited facts and baseline caveat

The role-ownership audit at baseline `7f9e8a1` classified all 627 tracked files and found:

- no Role 2a implementation in the repository at that baseline;
- the merged Distance P2/P3 implementation under `distance/` classified as Role 2b, Shared Contract, Test Fixture, or local-development infrastructure as appropriate;
- no cross-role implementation imports;
- no UI implementation at that baseline;
- the v1 runtime contract under `distance/core/runtime/v1/` was standard-library-only and had no execution/authority surface;
- the audited PostgreSQL pool sites had DSN-guard coverage.

These are historical, baseline-pinned findings, not a guarantee that future commits remain compliant. Every subsequent PR must re-establish the relevant properties with current tests and evidence.

---

## 18. Quick decision test

Before placing or approving any code, ask:

1. **Does it interpret customer language, reason with the model, select tools, or form a proposal?** It is Role 2a.
2. **Does it own durable business state, validate current policy/permissions, schedule durable work, authorize an effect, execute/reconcile an external operation, enforce budgets/fencing, or record authoritative receipts?** It is Role 2b.
3. **Does it define the protocol both roles exchange without implementing business authority?** It is Shared Contract.
4. **Does it display Core-owned state or issue a narrow owner command?** It is UI/Edge, not Core authority.
5. **Does it simulate a provider or deterministic runtime behavior for tests/local development?** It is Test Fixture/local tooling, not production implementation.
6. **Does it govern authoring, admission, approval, deployment, Connector grants, or lifecycle evidence?** It is Role 1 / Miniapp Studio integration.

If a component answers more than one question in a way that mixes implementation responsibilities, split the component along the authority boundary before coding. If the answer is still unclear, stop and escalate.

**Final invariant:** No role may acquire another role's authority through package placement, an import, a credential, an API shortcut, shared deployment, or implementation convenience.
