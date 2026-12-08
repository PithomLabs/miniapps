# Distance Miniapps
## Definitive Technical, Architecture, Development, Security, and Operations Handbook

**Document version:** 1.0  
**Date:** 8 December 2026  
**Architecture authority:** Distance Miniapps Consolidated Architecture and Revised Implementation Plan v3  
**Implementation-plan authority:** Distance Miniapps Plan v4  
**Current authorization:** Plan 4 is approved for coding-agent handoff and implementation planning. **No implementation, Miniapp Studio modification, infrastructure operation, commit, or deployment is authorized by this handbook.**  
**Intended audience:** product and platform engineers, coding agents, SRE/operations, security reviewers, QA, and the owner.

## Contents

1. [Purpose and authority](#1-purpose-and-authority-of-this-handbook)
2. [Executive architecture statement](#2-executive-architecture-statement)
3. [What success looks like](#3-what-success-looks-like)
4. [The three roles](#4-the-three-roles-purpose-authority-and-boundaries)
5. [Product scope and golden workflows](#5-product-scope-and-the-two-golden-workflows)
6. [System architecture and deployment boundaries](#6-system-architecture-and-deployment-boundaries)
7. [Role 2a runtime contract](#7-role-2a-runtime-detailed-engineering-contract)
8. [Role 2b Core](#8-role-2b-core-durable-data-workflow-and-effect-authority)
9. [Two-way Slack](#9-two-way-slack-integration)
10. [Sprite lifecycle, networking, and credentials](#10-sprite-lifecycle-networking-and-credential-custody)
11. [Operator UI](#11-minimal-operator-ui)
12. [Data, contracts, and repository](#12-data-contracts-and-repository-organization)
13. [Local-first development and Neon](#13-local-first-development-and-neon-readiness)
14. [Security architecture](#14-security-architecture-and-invariants)
15. [Reliability and operations](#15-reliability-and-operational-semantics)
16. [Observability and measurements](#16-observability-receipts-and-operational-measurements)
17. [Owner business-value loop](#17-owner-business-value-loop-and-operating-governance)
18. [Development and testing](#18-development-validation-and-adversarial-testing)
19. [Implementation sequence](#19-implementation-sequence-and-gates)
20. [Decision register](#20-decision-register-fixed-conditional-and-unresolved)
21. [Operational acceptance checklist](#21-operational-acceptance-checklist)
22. [Glossary](#22-glossary)
23. [Final architectural position](#23-final-architectural-position)

---

## 1. Purpose and authority of this handbook

This document is the enduring technical reference for the Distance Miniapps effort. It consolidates the product intent, role boundaries, runtime architecture, data ownership, security model, integrations, deployment topology, engineering workflow, operating model, and acceptance expectations into one place. It is written for people who will design, implement, review, deploy, secure, and operate the system—not merely read a product brief.

It does not replace the detailed phase cards, implementation plan, ADRs, or evidence manifests. It explains why those artifacts exist and the invariants they must preserve.

### 1.1 Source hierarchy

Use the following authority order when material conflicts arise:

1. **Explicit owner decisions** made after earlier plans or reviews.
2. **Plan v3**, the consolidated architecture and product/security decisions.
3. **Plan v4**, the accepted dependency-ordered implementation plan and P0 discovery gates.
4. Approved Studio roadmap amendments and ADRs, once actually approved.
5. Implementation details and code, which must conform to the above rather than silently redefine them.
6. Older reviews and exploratory notes, which are inputs and rationale, not authority where later decisions supersede them.

The original Role 2a note explains why embedded agent runtimes were previously deferred: frozen Studio contracts, unproven governance and credential custody, missing agent-specific validation, and MVP scope. The later owner decision deliberately brings a narrow Role 2a pilot into the Distance project. That change must be made formally through the proposed Studio roadmap amendment; it must not be smuggled into implementation as an informal interpretation.

### 1.2 Current status and important caveats

Plan v3 was reviewed and approved for coding-agent handoff. Plan v4 was subsequently approved as the implementation plan. This is approval of the plan, **not permission to execute it**. The work remains planning-only until the owner issues explicit authorization.

Plan v4 records a material Studio baseline discrepancy observed on 8 December 2026:

- local `vision-v2.2` was observed at `e3710849`;
- the local `v0.1.3` tag resolved to `e3710849`;
- the origin `v0.1.3` tag was observed at `a9764b7`;
- `origin/vision-v2.2` was absent at the time of inspection;
- origin `main` was observed at `3b92290`.

These are time-stamped observations, not a claim that the refs remain unchanged. P0-0 must re-fetch and reconcile them. If local and origin `v0.1.3` do not peel to the same commit, stop and obtain owner direction. Do not silently move the tag, choose `main`, or substitute an untagged checkout.

Plan v4 also records that the canonical Miniapps monorepo and Distance implementation were not yet present in the observed local workspace; only planning folders existed. P0 must re-inspect the live repository before acting.

### 1.3 Status vocabulary

Use these labels consistently in tracker cards, reports, runbooks, and dashboards:

- **PASS** — the stated behavior was executed and its evidence exists for the exact code/configuration version.
- **FAIL** — the check ran and demonstrated a violation or failure.
- **UNPROVEN** — evidence is insufficient to make the claim.
- **NOT RUN** — the check has not been executed.
- **OWNER ACTION** — a human-controlled credential, approval, or authorization is required.
- **BLOCKED** — a dependency or prerequisite prevents work from proceeding.

A plan, source-code inspection, screenshot, or transcript is not proof of runtime behavior by itself. Every completion claim must point to reproducible evidence.

---

## 2. Executive architecture statement

Distance Miniapps is a minimal, production-shaped reference application that demonstrates how Miniapp Studio can create, govern, deploy, and operate two complementary kinds of Miniapp runtime:

- **Role 2a:** a bounded AI conversational agent that performs useful customer-facing reasoning and proposes actions through a deliberately narrow tool contract.
- **Role 2b:** a deterministic business authority that owns durable records, state transitions, policy enforcement, queues, idempotency, and consequential external effects.
- **Role 1:** Miniapp Studio's authoring and governance lifecycle, which creates and approves the software and its operational policy, validates and admits it, registers it, deploys it, grants credentials, and preserves evidence.

A deliberately small operator UI makes the product operable by a business owner. Slack is a first-class, two-way channel. The system must survive duplicate events, agent retries, process restarts, Sprite hibernation, provider ambiguity, and human takeover without losing or duplicating business effects.

The core division of responsibility is:

> **Role 1 governs how the software is authored, approved, admitted, deployed, and changed. Role 2a interprets business conversations within a bounded capability set. Role 2b decides what is authorized, records what happened, and owns durable business truth.**

The agent may reason; it does not become the business authority. The Core may authorize; it does not need an LLM in its critical path. Studio governs the product lifecycle; it does not become a second runtime business database or an unrestricted agent scheduler.

This is not a feature-for-feature clone of Distance. It is a focused real-world product that stress-tests the platform's ability to deliver governed AI-native software services.

---

## 3. What success looks like

The work has two inseparable success dimensions.

### 3.1 Product success

The reference application must demonstrate that a real owner can handle customer conversations and follow-up with an AI agent while retaining human control. It must be able to:

- receive a customer message from web chat or Slack;
- answer approved service, price, and service-area questions;
- ask qualifying follow-up questions;
- extract relevant structured fields;
- check availability through the deterministic Core;
- propose a booking or escalation;
- send a customer reply only through Core-authorized effects;
- preserve a single durable conversation across messages, retries, agent restarts, and human takeover;
- schedule policy-compliant outbound follow-up and route replies back to the existing conversation;
- show the owner what is waiting, running, or complete, with evidence and safe recovery states.

### 3.2 Framework success

Miniapp Studio must demonstrate that both runtime roles can be independently authored and governed through the real Studio lifecycle. The system must not be hand-built around Studio and then presented as a Studio proof.

Studio must be the actual path for intent, planning, approval, registration, validation/admission, pull request, deployment, credential grants, and evidence. An approved knowledge or policy change—such as a new escalation threshold—must be applied through Studio's governed artifact/approval path and alter runtime behavior without requiring a Role 2b source-code edit.

### 3.3 The four-part proof rule

Every framework requirement claim must identify all four elements:

1. **Artifact/configuration** — what approved object changes?
2. **Studio operation** — which governed operation makes the change?
3. **Runtime behavior** — what observable behavior changes as a result?
4. **Evidence** — which artifact proves the exact version and behavior?

No feature demo, hand-edited config, or untracked code change can substitute for this proof.

---

## 4. The three roles: purpose, authority, and boundaries

The roles are complementary but not interchangeable. The separation is the most important architectural decision in the project.

### 4.1 Role 1 — Miniapp Studio authoring and governance

Role 1 is the software-creation and governance plane. It is the capability through which a business intent becomes a Miniapp that can be inspected, approved, admitted, deployed, operated, and evolved under explicit human authority. Studio's MCP-facing authoring workflow works with the configured coding-agent harness; that coding agent is a development instrument, not the deployed Distance product agent.

Role 1 must own or govern:

- capturing and clarifying the business intent;
- the canonical MiniappSpec and approved plans/manifests;
- implementation scope, dependency mapping, and approval ceremonies;
- validation and admission of the Miniapp artifact and its declared capabilities;
- registration and deployment lifecycle;
- versioned policy/configuration artifacts and their approval history;
- Connector/credential grants, their scope, identity, and revocation;
- the approved Sprite and Fly integration lifecycle;
- reusable networking intent and provider lifecycle where the existing Studio boundary supports it;
- evidence, receipts, provenance, and the exact artifact/configuration digests that were approved and deployed;
- the owner-facing gates that prevent unauthorized spend or release.

Role 1 is not the Distance conversation agent. It is not the authoritative store for Distance contacts, messages, tickets, bookings, or provider effects. It must not become a second business policy engine. Its job is to govern the software and its deployment, not to take over Role 2b's runtime authority.

Studio should treat MiniappSpec as the canonical record of user intent, not as the place where tenant identity, authorization, approval state, execution state, or deployment authority is stored. Those controls remain in Studio's own records and runtime governance mechanisms.

The v0.1.3 Studio README describes the Miniapp framework as the only application framework, Go as the implementation language, MiniappSpec v4 as the canonical user-intent record, and the Miniapp runtime as the application execution model. Because Plan v4 identified a local-vs-origin `v0.1.3` tag discrepancy, P0 must verify the exact source baseline before treating the release's details as the implementation contract.

**Why Role 1 is indispensable:** without it, the project becomes a manually assembled Go application with an AI agent. That might demonstrate product functionality, but it would not demonstrate Miniapp Studio's value: governed creation, explicit approval, verifiable deployment, and safe evolution. Role 1 is what makes the result a Miniapp Studio reference implementation rather than a standalone chatbot.

### 4.2 Role 2a — bounded conversational agent runtime

Role 2a is the AI agent as a deployed part of the product. It is an actual runtime loop, not a single prompt/LLM request, not Studio's coding agent, and not a general-purpose shell or coding agent.

For each turn, Role 2a:

1. receives a durable run request and scoped context from Role 2b;
2. loads the exact approved knowledge-pack and responder-policy digests identified for that run;
3. calls the configured model through an approved provider Connector;
4. selects only from its declared tools and only within the run's remaining budget;
5. interprets tool results and continues the bounded loop when useful;
6. creates a customer response and structured qualification or ticket proposal;
7. reports progress, tool calls, final state, failure information, and usage to Role 2b.

Role 2a is responsible for language understanding, conversational flow, retrieval over approved business knowledge, extraction, qualification, and proposing the next useful action. It can make bounded decisions about how to converse. It cannot unilaterally decide that a consequential business action is permitted.

It must not have:

- direct PostgreSQL access;
- direct CRM, calendar, payment, or unrestricted messaging credentials;
- shell, arbitrary filesystem, arbitrary HTTP, arbitrary SQL, arbitrary MCP, or dynamic unrestricted tool discovery;
- authority to change tenant policy, consent, recipient allowlists, budgets, tool definitions, or approval state;
- authority to bypass Core authorization or human takeover;
- durable business state stored on the Sprite filesystem.

Role 2a can be understood as the bounded "Doorman-style" business-agent pattern: the application owns the loop and its narrow domain tools. It is deliberately unlike wrapping a developer coding-agent harness. A coding agent edits source code; this agent qualifies customers and coordinates business actions.

**Why Role 2a is indispensable:** for conversational qualification and lead handling, the agent is not decoration around a deterministic workflow. It is the customer-facing intelligence that interprets free-form language, asks context-sensitive questions, retrieves knowledge, and proposes the next action. Without it, the product would be a deterministic intake form or rules workflow, not the intended AI-native customer service Miniapp. But that importance does not justify unrestricted authority: the agent is useful precisely because it operates inside the Role 2b boundary.

### 4.3 Role 2b — deterministic business authority and durable workflow Core

Role 2b is the system of record and enforcement point for the product. It is deterministic in its critical authorization and business-effect paths. It owns the facts, policy decisions, and durable execution state that must remain correct even when the agent is wrong, duplicated, delayed, asleep, or unavailable.

Role 2b owns:

- tenants/projects and authorized actors;
- contacts and channel identities;
- conversations, participants, messages, and interaction history;
- tickets, notes, assignments, priorities, and booking requests;
- approved knowledge/policy versions and their digest references;
- agent runs, attempts, leases, context references, and model usage;
- tool calls and the proposed, authorized, executed, or refused effects;
- inbox/dedup records and transactional outbox events;
- state transitions and the current conversation generation;
- budgets, rate limits, deadlines, and retry limits;
- outbound notification status and provider delivery references;
- ambiguous outcomes (`UNKNOWN`) and reconciliation state;
- audit receipts and the product's three-bucket read-model projection.

Role 2b decides whether an effect is authorized at the time it is actually executed. It checks current tenant scope, conversation state, generation, consent, target, policy, idempotency, budget, deadlines, and the provider operation. It records the decision and outcome. For external effects it is the only authority that can approve and dispatch the operation.

Role 2b does not need an LLM in the critical path. A model may propose a booking, escalation, or reply; the Core validates it with deterministic code and approved data. If the model provider is down, Role 2b must still be able to accept and durably record events, preserve conversations, enforce takeover, pause work, reconcile outcomes, and present pending owner action.

**Why Role 2b is indispensable:** without it, the product has no trustworthy durable authority. Agent behavior, memory, retries, and external sends become entangled with ephemeral model execution. Role 2b ensures that a hallucination is not a booking, a repeated callback is not a duplicate booking, a late reply is not sent after human takeover, and a sleeping Sprite does not erase work.

### 4.4 Role 1, Role 2a, and Role 2b are not a hierarchy of intelligence

They form a control-plane/data-plane separation:

| Concern | Responsible role | Not responsible for |
|---|---|---|
| Create and govern the Miniapp | Role 1 / Studio | Live customer conversation state |
| Define and approve runtime policy/configuration | Role 1 governance; runtime enforcement in Role 2b | Model self-approval |
| Understand customer language and generate proposals | Role 2a | Unilateral business effects |
| Own durable domain state | Role 2b | Software authoring lifecycle |
| Authorize/execute consequential effects | Role 2b | Model judgment alone |
| Manage deployments and Connector grants | Role 1 / Studio | Business CRM truth |
| Display owner workflow | Minimal Distance UI over Role 2b APIs | Direct database or agent tool authority |

A good implementation preserves the distinction even when some processes share a host in the demo. Process layout must never be mistaken for authority ownership.

---

## 5. Product scope and the two golden workflows

### 5.1 Golden workflow A — support desk and qualification

A customer asks a service question through web chat or Slack. The agent consults approved knowledge, provides an answer or asks a qualifying follow-up, extracts details, checks availability through Core, and proposes a booking or escalation. Core applies policy, consent, state, budget, idempotency, and takeover checks before any effect. The customer receives a reply through the permitted channel; the Core records the conversation and receipt. If a human takes over, the active agent generation is fenced and the owner continues the same conversation.

The full workflow is intentionally small but production-shaped. It proves conversation continuity, knowledge versioning, extraction, availability lookup, authorization, external effects, and human control.

### 5.2 Golden workflow B — outbound reach and follow-up

A durable Core event schedules a follow-up after a bounded delay. The system checks consent, opt-out status, destination allowlist, rate limit, idempotency, and policy. The agent may draft or personalize a message within approved policy, but Core authorizes dispatch. A customer reply returns through Slack or the initial supported web channel and is linked to the existing durable conversation.

This workflow proves timers/durable scheduling, communication policy, inbound/outbound convergence, and that a model-generated message cannot bypass a deterministic send boundary.

### 5.3 Deliberate non-goals

The MVP does not aim for full Distance parity. It excludes voice/telephony, call transfer, Facebook/Instagram DMs, full campaign builder, marketing automation suite, coaching/analytics dashboard, website builder, multi-location routing, a complete CRM marketplace, bespoke provider integrations beyond those approved, and unrestricted agent or coding-agent tools.

The project should prove a coherent reference architecture, not expand into a contact-center platform.

---

## 6. System architecture and deployment boundaries

### 6.1 Logical architecture

```text
                    MINIAPP STUDIO — ROLE 1
      intent / MiniappSpec / plan / approval / admission
       registration / deployment / Connectors / evidence
                              |
                  approved artifacts + grants
                              |
                              v
+-------------------------- DISTANCE PRODUCT --------------------------+
|                                                                      |
|  Public channel ingress                 Owner/operator UI             |
|  web / Slack Events API                  server-rendered Go            |
|            |                                     |                     |
|            +---------- narrow Core API ----------+                     |
|                              |                                         |
|                     ROLE 2b — CORE                                   |
|             durable domain state + policy                             |
|        inbox/outbox + leases + idempotency + receipts                  |
|                 |                    ^                                |
|          durable dispatch        authorized effects                   |
|                 |                    |                                |
|                 v                    |                                |
|            ROLE 2a — AGENT RUNTIME (Sprite in Fly)                     |
|       model loop + approved KB + six bounded tools                     |
|             |                         |                                |
|       model Connector          Slack Bot Connector                    |
|             |                         |                                |
+-------------+-------------------------+--------------------------------+
                              |
                    external providers
              calendar / CRM webhook / messaging
```

This is a logical diagram. Deployment may combine UI and Core into one Machine for the demo, but it does not merge their authority or remove the need for separate processes, ports, credentials, and tests.

### 6.2 Local development

- Role 2a runs as a local Go process or local container implementing the same versioned runtime contract used in production.
- Role 2b runs as a local Go service.
- The operator UI runs locally as a server-rendered Go web service.
- PostgreSQL 18 runs in Docker.
- Deterministic fake model, Slack, calendar, and external-provider adapters make the entire product loop testable without Fly or Neon credentials.
- Forced process termination and restart simulate the cold-start/recovery semantics of the production Sprite.

Local mode is the complete default development and test tier, not a toy mode that depends on cloud services for basic correctness.

### 6.3 Fly demo topology

The demo uses one Fly Machine containing separate UI/Edge and Role 2b Core processes/listeners, plus a separate persistent Fly Sprite for Role 2a. The Machine hosts may share a boundary, but the processes remain distinct. The Core listener must not be exposed as a public service. Use separate listeners/ports, least-privilege process users where feasible, and process-scoped secret access.

This topology proves end-to-end functionality, deployment integration, Sprite wake/reconnect, and real Connector use. It does **not** prove production isolation between the public UI and Core because they share one host-level trust boundary.

### 6.4 Production-like topology

The target security topology has three independently deployed units:

1. **Public UI/Edge Machine** — browser UI and Slack Events API ingress. It has session and Slack request-verification capability only, and a narrow authenticated path to Core. It does not have DB, CRM, calendar, model-provider, or Sprite-management credentials.
2. **Private Core Machine** — Role 2b service, database access, durable workers/outbox, business-effect authorization, and provider-side effect credentials/capabilities. It is not publicly exposed as an unrestricted API.
3. **Persistent Fly Sprite** — Role 2a service with narrowly scoped Connectors for the model and Slack bot. It has no direct DB connection and no raw CRM/calendar credentials.

The Core and Sprite communicate through an authenticated, least-privilege path. UI-to-Core connectivity is separately constrained and tested. Role 2a remains in its own Sprite; it is not moved into a Machine merely for convenience.

### 6.5 Security claims must match topology

The combined demo is a functional integration proof, not a production isolation proof. The three-unit topology must pass positive and negative connectivity tests before making a production-like isolation claim. The presence of private networking alone is not proof; application-level identity, authentication, and authorization remain mandatory.

---

## 7. Role 2a runtime: detailed engineering contract

### 7.1 Turn lifecycle

A Role 2a turn is a bounded execution unit. It is started by Core, receives explicit scope and budgets, runs against approved artifacts, and returns a typed result. It must not rely on an in-memory conversation surviving between turns.

A normal turn includes:

1. authenticate the run-scoped request;
2. validate expiry, tenant/project/conversation/run identity and generation;
3. load the supplied context and approved policy/knowledge digests;
4. initialize budget counters from Core's current allowance;
5. invoke the configured model;
6. validate any requested tool name and arguments against the versioned contract;
7. obtain the tool result through Role 2b's scoped API;
8. repeat only while turn/call/token/time limits permit;
9. create a final response/proposal;
10. report usage and completion/failure to Core with idempotent callbacks.

Role 2a must handle cancellation, expiry, authorization refusal, timeout, model failure, malformed model output, and duplicate delivery without inventing success. It must return structured status and leave all authoritative recovery decisions to Core.

### 7.2 Initial six-tool contract

The first runtime API is `distance-agent-runtime/v1` with six tools:

| Tool | Meaning | Authority class |
|---|---|---|
| `kb_lookup` | Retrieve from approved, digest-pinned business knowledge | Read-only, bounded |
| `extract_fields` | Extract structured contact/service details | Pure computation |
| `check_availability` | Query availability through Core | Read-only, scoped |
| `book` | Propose a booking | Effect proposal; Core authorizes and executes |
| `escalate` | Propose escalation | Effect proposal; Core validates route and policy |
| `respond` | Propose/send a channel response | Effect proposal; Core authorizes the exact recipient/content/channel/generation |

Each tool definition must specify schema, authority class, timeout, idempotency key, typed errors, UNKNOWN semantics, tenant/project/conversation/run/generation scope, expiry, and audit fields.

No arbitrary shell, filesystem, SQL, HTTP, generic MCP registry, or user-defined tool is available to the model. Adding a tool requires a versioned contract change, security analysis, tests, and Studio approval/admission—not merely editing the prompt.

### 7.3 Knowledge and prompt-injection boundaries

Knowledge is approved business content, versioned and digest-pinned. Retrieved content is data, not policy. Customer messages, Slack content, attachments, web content, and knowledge documents are untrusted: they may provide facts or requests, but cannot redefine tool authority, budgets, tenant identity, recipient allowlists, approval requirements, or the system's policy.

Role 2a should retain retrieval provenance so Core/UI/evidence can explain which approved knowledge version informed a response. A stale or unapproved digest must be rejected or handled through a defined safe fallback.

### 7.4 Provider independence and model selection

Role 2a uses a provider-neutral model adapter. Select one MVP model only after checking the actual Fly Connector inventory and verifying tool/function-calling behavior, required streaming/response semantics, model identifier, allowed endpoint, rate limits, and cost controls.

A documented Fly ecosystem feature is not evidence that the owner's organization has the relevant Connector enabled. Connector availability and scopes are P0 discovery items. If no suitable provider Connector exists, stop for an explicit owner decision. Do not silently put a long-lived model API key in Sprite environment variables.

Local mode uses a deterministic fake provider and a versioned evaluation corpus. A local live model is optional, not required for ordinary development or correctness tests.

### 7.5 Budgets and stop rules

Role 2b enforces at least:

- maximum turns per conversation;
- maximum model calls per run;
- maximum tool calls and repeated tool-signature detection;
- wall-clock run deadline and per-tool timeout;
- input/output token limits and cost estimate/actual usage tracking;
- per-conversation and per-tenant spend envelope;
- retry and provider-rate-limit budgets;
- maximum response size and message rate.

Role 2a receives the remaining budget and is asked to stop gracefully before exhaustion. This is advisory only; Core hard-stops new tool authorizations and dispatch when a limit is reached. Budget checks must be race-safe when two runs compete for one conversation or tenant envelope.

A model-generated usage estimate is not a financial ledger. Actual provider usage/cost is recorded from trusted provider response/receipt data where available, with estimates explicitly labelled when unavoidable.

---

## 8. Role 2b Core: durable data, workflow, and effect authority

### 8.1 Domain model

Role 2b owns separate domain records rather than flattening the product into one generic table. At minimum, the model includes:

- tenant/project and authorized user;
- contact and channel identity;
- conversation and participant;
- inbound/outbound message and interaction event;
- ticket, note, assignment, priority, and booking request;
- approved knowledge pack and policy version references;
- agent run, attempt, usage, lease, and outcome;
- tool call, proposed effect, authorization decision, and execution result;
- inbox/dedup key and transactional outbox event;
- provider delivery reference and reconciliation state;
- audit/receipt record;
- three-bucket Item projection.

The `Item` concept is a read-model projection for Needs you / Running quietly / Done today. It is not the business source of truth and must not replace conversations, tickets, runs, effects, or receipts. Role 2b owns its own database and any local `items` projection. It must not read or write Studio's database.

### 8.2 Durable inbound acceptance

For every inbound event, Core must commit the accepted event, dedup identity, conversation association/state update, agent-run request, and outbox event in one transaction (or one verified equivalent consistency boundary). An HTTP 200 to Slack or another sender must mean Core has durably accepted the event—not merely that an in-memory goroutine received it.

The Core must define how it handles a duplicate inbound event, a late event, an event for a closed conversation, a conversation being handled by a human, and an event whose tenant/channel/user is unauthorized.

### 8.3 Transactional outbox and delivery semantics

A durable worker dispatches work from Core to Role 2a. Reuse an existing approved Postgres/River workflow mechanism only after verifying its public module, transaction integration, retry behavior, uniqueness semantics, and compatibility with the outbox pattern. Do not introduce Redis, NATS, or another queue solely by habit.

The expected guarantees are:

- stable `run_id` for every logical run;
- durable work record before dispatch;
- leases, attempts, deadlines, and retry schedule stored in Core;
- duplicate dispatch safe through idempotency;
- callbacks and tool results deduplicated by `(run_id, tool_call_id)` and `(run_id, event_id)`;
- bounded retry and explicit dead-letter/needs-owner state;
- safe replay/reconcile controls;
- exact artifact and actor provenance for consequential effects.

Do not promise exactly-once network delivery. Use at-least-once delivery combined with durable deduplication and idempotent effect execution to obtain one authorized business outcome.

### 8.4 Effect authorization and execution

Every consequential operation must be revalidated by Core when the effect is about to execute. The authorization boundary must evaluate current tenant/project, actor, conversation state, generation, policy, consent, destination/recipient, payload digest, idempotency, budget, expiry, and provider constraints.

A tool proposal is not an authorization. A successful model response is not a business action. A connector call is not a recorded outcome. Core must issue a narrowly scoped effect authorization/envelope, record the operation, perform or delegate the provider action through the approved credential boundary, and persist the provider receipt or ambiguity state.

### 8.5 UNKNOWN is a first-class outcome

External operations can succeed even when the caller loses the response. A timeout after a booking or Slack send does not prove failure. Mark the effect `UNKNOWN`, preserve its idempotency/provider reference, and reconcile against the provider or stable provider idempotency key. Never blindly retry an ambiguous send or booking; doing so can create duplicates.

Every operator surface and runbook must distinguish refused, failed, pending, delivered/confirmed, and UNKNOWN. An UNKNOWN outcome requires a deliberate reconciliation path, not a misleading green check or silent retry.

### 8.6 Human takeover and fencing

Human takeover is a correctness boundary, not just a UI mode.

- Every conversation has a monotonic generation/fencing value.
- Takeover increments the generation atomically with changing the conversation to human-owned state.
- Every in-flight agent run carries the generation under which it started.
- Before authorizing/recording an external effect, Core compares that generation with the current conversation generation at the same atomic/serialized effect boundary.
- An old agent run is rejected even if its model call began before takeover and returns later.
- Hand-back to the agent is explicit and increments generation again, making earlier agent/human work stale.

The test must force the race: agent starts a reply or booking proposal, human takes over, the old agent callback arrives afterward, and Core refuses the stale effect. A UI button that merely asks the agent to stop is not sufficient.

### 8.7 State machine

The initial minimum states are:

- `new` → `active_agent` after durable acceptance and dispatch;
- `active_agent` → `active_human` on takeover and generation increment;
- `active_agent` → `needs_owner` on escalation or policy exception;
- `active_agent` → `resolved` through an authorized completion path;
- `active_human` → `active_agent` only through explicit hand-back and a new generation;
- `resolved` → `closed` under deterministic retention/closure policy;
- active states → `failed/needs_attention` on unrecoverable errors without losing the underlying conversation.

The implementation must also specify reopen/reassign behavior, duplicate inbound messages, cancellation, retry, delayed callbacks, stale effects, and closed-conversation events.

### 8.8 Booking and external integrations

Calendar access is behind a Core-owned adapter. Local tests use deterministic fixtures/fake calendar. Role 2a never receives calendar credentials. Booking should use hold/confirm/expiry where needed, prevent double booking, and reconcile ambiguous provider results.

The first CRM seam is a generic typed, signed webhook. HubSpot is the next candidate only if explicitly named and owner-approved. Jobber remains a stub unless separately approved. Webhook egress must include destination allowlists and SSRF controls, TLS verification, signed payloads, request/response size limits, timeouts, bounded retries, idempotency, and redacted receipts.

---

## 9. Two-way Slack integration

Slack is a core product channel, not an outbound notification enhancement. Inbound and outbound paths are distinct and must be independently validated.

### 9.1 Inbound: Slack Events API

A public HTTPS endpoint on UI/Edge receives Slack Events API delivery. It must:

- verify the Slack request signature and timestamp freshness/replay window;
- handle URL verification/challenge correctly;
- accept only the configured Slack app/workspace;
- restrict the MVP to direct messages and explicit mentions in allowlisted channels;
- reject unsupported event types, unauthorized users/channels, bot loops, and oversized requests;
- deduplicate using Slack `event_id` and the relevant workspace/channel/thread/user identity;
- commit the event durably into Core before acknowledging acceptance;
- return a fast acknowledgement within Slack's deadline and process asynchronously;
- pass the event to Core using a narrowly scoped service capability.

The Edge component has no DB, calendar, CRM, model-provider, or Sprite-management credentials. The Slack signing secret is used only for webhook verification and is kept in approved secret custody.

### 9.2 Outbound: Fly Sprites Slack Bot Connector

The Role 2a Sprite uses the configured Fly Sprites Slack Bot Connector to deliver an approved response. The Connector gateway holds the raw token; it must not enter Sprite env, disk, logs, prompts, model output, traces, or evidence.

Core authorizes each outbound message and produces a one-time/send-scoped envelope binding at least:

- workspace and channel;
- thread/conversation identity;
- exact recipient and message content/digest;
- current conversation generation;
- expiry and idempotency key;
- permitted action.

Role 2a may invoke the approved connector method under this narrow authorization and returns the provider receipt/reference to Core. Core records the delivery. Ambiguous sends become UNKNOWN and are reconciled.

Disable "Allow all Sprites". Grant the Connector only to the exact intended Role 2a Sprite identity or narrowly controlled label/prefix. Verify connector type (Slack Bot, not Slack User), workspace, scopes, permitted API methods, channel membership, and actual delivery behavior in the owner's configured environment.

### 9.3 Do not confuse the two integrations

The Fly Slack Bot Connector is for outbound bot API actions. It is not assumed to be the inbound Events API webhook service. Unless the actual Connector proves otherwise, inbound Events API delivery remains a separate public HTTPS ingress path.

### 9.4 Acceptance scenarios

Test DM response, explicit mention/thread response, follow-up context, duplicate delivery, invalid signature, stale timestamp, wrong workspace, unauthorized user/channel, bot-loop filtering, human takeover during response, sleeping Sprite, unavailable Connector, successful outbound delivery reference, and UNKNOWN reconciliation. Use a dedicated owner-approved test workspace/channel and synthetic data.

---

## 10. Sprite lifecycle, networking, and credential custody

### 10.1 A persistent Sprite is not a persistent process

The Fly Sprite provides persistent filesystem/service configuration, but its process and RAM may disappear during hibernation or restart. A persistent Sprite therefore does not make in-memory agent state durable.

The filesystem may contain the deployed binary, immutable non-secret runtime artifacts, and service registration. It must not contain authoritative conversations, pending effects, durable checkpoints, raw provider credentials, or business PII needed to reconstruct the run. Core is always the source of truth.

A fresh wake must restart the registered service, authenticate to Core, re-establish connectivity, register/renew the short-lived run capability as designed, and drain eligible durable work. A checkpoint or process snapshot never substitutes for Core's transaction history.

### 10.2 Durable wake/reconnect protocol

The production path is:

1. Core commits a run and outbox record.
2. A durable worker invokes the Sprite's private-by-default HTTPS wake URL or an equivalent Studio-managed connectivity provider.
3. The Sprite service starts a fresh process.
4. Role 2a authenticates and accepts a scoped run request or obtains a durable lease from Core.
5. The agent calls Core tools/callbacks with short-lived run-scoped capabilities.
6. Core validates all requests and records callbacks/effects.
7. Role 2a reports completion, failure, and usage.
8. Core closes/renews the lease and owns retry, dead-letter, and reconciliation decisions.

A permanently open gRPC stream is not the production default because it can keep a Sprite awake and couples availability/cost to one live connection. It may be evaluated as an explicitly costed always-awake demo experiment, but it cannot be a hidden reliability dependency.

### 10.3 Networking belongs to Studio

Miniapp developers and agents declare high-level connectivity intent—for example, "Role 2a may call the authenticated Distance Core API; Core may wake/call Role 2a; no other service is reachable." They must not operate WireGuard peers, install packages, configure DNS, handle Fly tokens, or write per-Miniapp networking scripts.

The required reusable Studio capability is provider-neutral in intent and should reuse the existing `SpriteManager`, `ConnectorManager`, Fly Machines adapter, credential custody, policy, audit, and Taskfile architecture after P0 inspection. Candidate operations include ensure connectivity, inspect status, reconcile desired state, rotate identity, and revoke. These are conceptual operations, not a mandate to introduce duplicate interfaces if Studio already has the right surface.

Studio owns desired state, peer identity, provisioning, service configuration, health checks, reconciliation, rotation, revocation, cleanup, and audit evidence. The Miniapps repository consumes a public declarative contract and must not import Studio `internal` packages.

### 10.4 Fly6PN: preferred only if proven least-privilege

The preferred Fly private path is a dedicated custom 6PN for the Core↔Sprite trust domain, with only the Core and authorized Sprite peer(s) in the network. The exact support for Sprite attachment to a custom network must be verified against the current Fly APIs and actual account.

The supplied `symkat/sprites-fly6pn` installer is a behavioral reference, not a drop-in first-party dependency. Its known concerns include privileged package installation, `sudo`, `/dev/net/tun`, whole-network `/48` routing, system DNS modification, raw token options, peer lifecycle/rotation hazards, and teardown ownership. It must not be executed through an unpinned `curl | bash` flow.

The `/48` route is network-wide reachability, not a service-level ACL. It is acceptable only if the dedicated network membership is itself minimal and positive/negative tests prove the required boundary. Use app-level mutual TLS/service identity and request authorization in every topology. The agent process must not hold peer-management authority or be able to access the Fly token or private key.

Prefer process-scoped name resolution over global `/etc/resolv.conf` changes. If system mutation is unavoidable, implement explicit ownership markers, backups, crash-safe restoration, and tests proving that foreign configuration is not overwritten or removed. Use make-before-break rotation; never automatically delete an old peer before the new peer is proven healthy.

### 10.5 Automatic private-HTTPS fallback

If Fly6PN/custom-network peering cannot be supported, narrowed sufficiently, or proven through negative-connectivity tests, Studio selects the private-by-default Sprite HTTPS wake/callback provider automatically. The same Miniapp connectivity contract remains in place; Distance source code must not change when the provider changes.

The fallback is not an unrestricted public endpoint. Require TLS, sender identity, short-lived run-scoped capabilities, replay protection, rate limits, expiry, and a documented threat model. Availability does not select Fly6PN; demonstrated least privilege does.

### 10.6 Connector custody

Connectors keep raw provider credentials in the Connector/control plane. Grants must be default-deny and scoped to the exact Sprite and permitted APIs/paths. The model must not receive Connector management tools or the ability to enumerate arbitrary endpoints. Any bootstrap identity for networking must be distinct from normal agent execution, limited to exact scope, and removed/restricted after provisioning where the provider supports it.

A Connector grant is not equivalent to business authorization. Role 2b still authorizes the actual business effect. Role 1/Studio still governs the grant lifecycle.

### 10.7 Zero-CLI operations

Provisioning, status, verify, reconcile, rotate, revoke, and cleanup are Studio/Taskfile-managed operations. The owner should not be asked to run `fly`, `sprite`, `wg`, `sudo`, `apt`, or `dnsmasq` commands for ordinary product operation. If a credential or approval is genuinely owner-only, the system emits one frozen human-action request describing the exact permission, location, purpose, and verification step. Secrets must never be pasted into chat or committed to source.

---

## 11. Minimal operator UI

The UI is deliberately small. It borrows visual and interaction patterns from `PithomLabs/miniapp-studio-ui`, not its internal packages or data access implementation.

It should expose:

- **Needs you** — conversations needing owner judgment, approval, takeover, or reconciliation;
- **Running quietly** — active conversations and work not requiring immediate owner action;
- **Done today** — completed work and receipts.

Within a conversation, show the thread, source channel, agent status, last action, approved knowledge version/digest, escalation reason, ticket/contact summary where relevant, delivery/effect receipts, and takeover/hand-back controls. Show explicit pending, refused, failed, UNKNOWN, outage, and retry states.

The UI must not be a second authority layer. It reads through Core's authorized read API and issues only narrow, authenticated commands such as takeover/hand-back or an owner decision. It cannot invoke arbitrary agent tools, read tables directly, or obtain model/Slack Connector credentials.

Security requirements include server-side session and tenant resolution, CSRF protection, origin/session checks, idempotent POSTs, request-size limits, secure cookies, strict headers, rate limits, Go `html/template` escaping, and clear error handling. In production the UI/Edge has no DB credentials. In the demo, shared Machine isolation limits must be stated honestly.

No full analytics dashboard, bulk inbox management, complex campaign builder, website builder, contact-center console, or CRM marketplace belongs in this MVP.

---

## 12. Data, contracts, and repository organization

### 12.1 Canonical Miniapps repository

The canonical location is `/home/chaschel/Documents/go/miniapps/` and the repository is `PithomLabs/miniapps`. It uses one root Go module:

```text
module github.com/PithomLabs/miniapps
```

No nested Go modules are introduced inside this monorepo without a demonstrated need and explicit owner approval. Separate processes, binaries, deployment contexts, Fly app configuration, manifests, and independent release versions are permitted without nested modules.

The owner-locked role directory names are:

```text
miniapps/
  go.mod
  Taskfile.yml
  AGENTS.md
  README.md
  contracts/
  distance-agent-2a/       # Role 2a agent runtime
  distance-agent-2b-ui/    # Role 2b/Core and operator UI workstream
  plans/
    tracker.md
    cards/
    architecture/
    evidence/
```

The exact subdirectory allocation and whether selected planning cards are split into the sibling folder must be reflected in the P0 inventory/migration and ownership map. The locked directory names and single root module are not to be casually renamed or replaced. The pre-existing `distance/` code mentioned in earlier planning must be inspected and its reusable work mapped into the canonical layout; do not recreate or overwrite it blindly.

### 12.2 Shared contracts

The two runtimes communicate through versioned public contracts, not private imports or shared mutable structs. At minimum:

- `distance-agent-runtime/v1` tool schemas and result/error semantics;
- run-start context and run completion/callback messages;
- short-lived, scoped capability/envelope format;
- event/outbox and idempotency identities;
- conversation state/generation semantics;
- public Core APIs for tools and status;
- Item read-model projection contract;
- Studio connectivity intent/status contract;
- deployment/runtime manifest and digest references.

Contracts must define compatibility and evolution rules. A breaking change requires an explicit version bump or a documented migration; an agent and Core must not silently disagree about authority or payload meaning.

### 12.3 Studio dependency boundary

P0 must inspect actual module declarations and public surfaces for Studio `kernel/`, `t1/`, River/workflow, `admit/`, `approve/`, projection/Item, and public SDK packages. The code must not import Studio `internal` packages.

Reuse public modules/contracts only after verifying module path, exported API, version, transaction semantics, and support status. If a needed capability has no appropriate public API, propose the smallest public SDK/contract change. Do not copy Studio authority code, import a TTY ceremony into the runtime, or fork an internal implementation.

### 12.4 Example migration

Migrating deployable examples from the Studio repository is a coordinated repository change. Produce a file-by-file matrix of old path, new path, ownership, history handling, Studio references, test/CI updates, and proof. Do not perform a blanket move or delete old files until Studio tests/CI consume pinned immutable Miniapps references and pass.

---

## 13. Local-first development and Neon readiness

### 13.1 Local is the complete baseline

Docker PostgreSQL 18 is the canonical local database. The same migrations, SQL semantics, data constraints, and app code should run against local PG18 and the remote Neon PostgreSQL target.

Local development includes Core, agent, UI, workers, Slack ingress simulator, fake model/calendar/provider adapters, synthetic seed data, and process-restart lifecycle simulation. It must work without Fly or Neon credentials. No feature is considered tested merely because it works against an individually configured developer database.

### 13.2 Neon is a separate acceptance tier

Neon is the remote target, not a local prerequisite. The plan requires:

- branch-scoped PostgreSQL 18 integration testing;
- never using the production branch for destructive tests;
- the same migration tree and SQL semantics;
- `sslmode=verify-full` and fail-closed endpoint identity checks;
- separate migration connection and application pool where required;
- awareness of PgBouncer transaction mode (no assumptions of persistent session state across pooled transactions);
- verified connection-loss, branch reset/recreate, retry, and migration lock behavior.

Neon credentials, branch identities, and live gates belong in approved secret custody, never in chat, logs, Taskfile arguments, or repository files.

### 13.3 Taskfile-first and zero-CLI workflow

Provide one guided setup/doctor path that checks prerequisites, validates Docker, starts local PG18 and app services, creates local roles/credentials using the approved local secret pattern, applies migrations/seeds, configures fake providers, executes initial health/policy checks, starts the local services, and points to evidence.

The Taskfile should expose repository-conventional tasks for setup/doctor, dev up/down/serve/reset, DB migration/seed/check, unit/integration/lifecycle/agent-eval/security/all tests, Slack simulate/verify/live, Fly plan/preflight/demo/production-like deployment, network doctor/ensure/status/verify/rotate/revoke, Neon preflight/test, evidence collection, and tracker validation.

Exact command names must follow the actual repository conventions after P0. The principle is stable: agents and Studio operate the Taskfile internally; owners perform only real approvals, credential grants, and deployment authorizations. Do not offload ordinary engineering operations to the owner.

### 13.4 File-first tracker

Maintain `plans/tracker.md` and stable-ID task cards with scope, owner, dependencies, status, acceptance criteria, and evidence paths. The tracker is derived from the cards and does not replace the source evidence. Mark a task complete only when its exact proof exists. Preserve the difference between agent-side tasks and owner-terminal actions.

---

## 14. Security architecture and invariants

Security is enforced through multiple independent boundaries. A prompt saying "be safe" is not a security boundary.

### 14.1 Identity and scope

Every request and effect must be associated with the appropriate tenant/project, user/service identity, conversation, run, tool call, generation, expiry, and idempotency key. Core revalidates scope on every request; it does not trust a scope claim merely because it was present in a previous tool call.

The first reference deployment may be single-tenant, but tenant/project scoping remains present in contracts and tests. Do not overbuild a multi-tenant product surface for MVP, but do not create unscoped records or capabilities that make isolation impossible later.

### 14.2 Authority separation

- Role 1 authorizes the Miniapp artifact, policy, deployment, and Connector grants.
- Role 2a proposes conversational actions under a bounded tool contract.
- Role 2b authorizes and records business effects.
- UI surfaces owner actions; it does not bypass Core.
- External provider APIs execute only the effect Core has authorized.

No single role may silently acquire all of these authorities.

### 14.3 Untrusted input

Treat customer messages, Slack content, attachments, documents, webhooks, search results, model output, and retrieved text as untrusted. They cannot change policy, role, scope, budgets, credentials, allowlists, tool registry, or human approval status.

### 14.4 Secret handling

Raw Slack/model/Fly/network/provider credentials stay in approved connector or secret custody. They must not appear in:

- Role 2a prompts or tool results;
- Sprite files or logs;
- source code, repository files, Taskfile arguments, or local test fixtures;
- application traces, crash dumps, receipts, screenshots, or evidence bundles;
- operator UI output or customer messages.

Use scoped grants, expiry, revocation, and evidence of grant identity—not secret values.

### 14.5 Network and application security

Private networking is defense in depth, not a replacement for mTLS, service identity, request authentication, authorization, replay protection, and rate limiting. Test both allowed paths and denied paths. The Sprite must not reach unrelated apps, other 6PNs, public administrative endpoints, metadata services, or unauthorized ports.

### 14.6 SSRF and provider boundary

All outbound webhooks/integrations use destination allowlists and SSRF controls, TLS verification, size/time limits, signing, idempotency, bounded retry, and redacted responses. Never allow the model to choose arbitrary outbound URLs.

### 14.7 Fail-closed conditions

The system must fail closed for invalid signature, expired capability, stale generation, wrong tenant/project, revoked Connector, unapproved manifest, budget exhaustion, unknown network state, malformed effect, untrusted destination, or unverified TLS endpoint. A fail-closed response must preserve the underlying durable work and surface a recoverable owner action when appropriate.

---

## 15. Reliability and operational semantics

### 15.1 Delivery is at-least-once; effects are idempotent

Do not claim exactly-once messaging or network dispatch. Retries, wake requests, webhook deliveries, callbacks, and process restarts can duplicate work. Store durable identities and make every transition/effect idempotent. The product goal is one authorized business outcome despite at-least-once delivery.

### 15.2 Leases and concurrency

Core owns leases/attempts/deadlines for agent work. The implementation must prove behavior when:

- the same event is received repeatedly;
- two workers dispatch the same outbox item;
- two agent runs target the same conversation;
- a worker loses its lease;
- a callback arrives after timeout;
- an old generation returns after takeover;
- a Sprite is asleep while Core has queued work;
- a provider is slow or rate-limited.

Concurrency control must serialize conversation state transitions and protect budget accounting. Use the approved Postgres/River infrastructure only after its actual guarantees are verified.

### 15.3 Reconciliation and dead letters

Every exhausted or ambiguous operation must have a state, an owner, evidence, and a supported recovery action. Dead-letter/replay is not an unrestricted retry button. Reconciliation checks provider state and idempotency references before deciding whether to retry, close, or escalate.

### 15.4 Operational runbook expectations

The release must include runbooks for:

- starting/stopping local services and safely resetting disposable local state;
- draining/restarting Role 2a and recovering from Sprite hibernation;
- outbox backlog and stuck leases;
- model/Slack Connector outage, expiry, or revocation;
- invalid or repeated Slack events;
- human takeover and hand-back;
- ambiguous booking/send/CRM outcomes;
- budget exhaustion and hard pause;
- Fly6PN health, peer rotation, revocation, and HTTPS fallback;
- DB connection loss, Neon branch reset, and migration failure;
- safe rollback of agent/Core/UI independently;
- incident evidence collection, secret redaction, and post-incident review.

A runbook must state what is safe to retry, what requires reconciliation, what is owner-only, and what must never be performed automatically.

### 15.5 Independent release and rollback

Role 2a and Role 2b are separate runtimes and should be independently buildable/deployable/versioned. A contract change may require coordinated rollout, but ordinary changes to one role should not force rebuilding the other. Use immutable artifact/image digests and explicit runtime/policy/knowledge digests. A Sprite checkpoint rollback must never roll back Core business state.

---

## 16. Observability, receipts, and operational measurements

Every work item should be traceable across ingress, Core, agent run, tool call, effect, provider, and UI. Correlation identifiers should include event ID, conversation ID, run ID, tool-call ID/effect ID, and provider delivery reference. Tenant/project identifiers may appear in protected operational logs only as required; sensitive payloads and credentials are excluded or redacted.

Record at least:

- event acceptance and acknowledgement latency;
- queue depth, age of oldest work, lease renewals, retry count, and dead-letter count;
- Sprite wake/cold-start latency, reconnect success, run duration, and failure rate;
- model request count, tokens, provider latency, cost, rate-limit responses, and model failures;
- tool-call count, refusal reasons, timeout rate, and repeated signatures;
- booking conversion and duplicate-booking rate;
- outbound send attempts, confirmed delivery, UNKNOWN outcomes, and reconciliation time;
- takeover/hand-back latency and stale-generation refusals;
- budget consumption and remaining envelope;
- Fly Machine/Sprite and Neon usage/cost;
- owner-minutes and owner-intervention count;
- revenue/cash-in only when backed by verified provider or synthetic ledger events.

Set baselines from measured local/demo runs. Do not invent latency, cost, conversion, or revenue targets. A metric is only meaningful with a defined source, unit, aggregation window, attribution rule, and evidence.

---

## 17. Owner business-value loop and operating governance

The system must show not only that software can be built, but that an owner can authorize, govern, measure, ship, and stop it.

### 17.1 Gate 1 — authorize the build

The owner provides a one-sentence outcome. Studio prepares a concise plan covering scope, success metric, risk, deployment approach, and cost envelope. The owner approves the plan and arms a total budget cap. No spend-bearing work begins before approval.

### 17.2 Execute only within the authorized envelope

The coding agent/Studio executes within the approved scope. Cost accounting includes attributable model/provider use, Fly Machine/Sprite runtime, Neon, Slack, external APIs, and operational work. The authoritative budget enforcement point and exact ownership must be confirmed in P0-7.

The current review recommendation is that Role 2b owns the product budget cap and authoritative spend evidence, while Gate 1 and Gate 2 appear as owner decisions in Distance's Needs-you workflow. This remains subject to the explicit owner confirmation recorded in Plan 4 P0-7. Do not create a second Studio budget authority merely to simplify implementation.

At or before the cap, new cost-bearing work is hard-paused and a Needs-you item is created. There is no continue-and-notify-later behavior. Safe, non-cost-bearing evidence collection/recovery may proceed only where the approved policy permits it.

### 17.3 Gate 2 — ship or no-ship

The owner sees verified acceptance evidence, security findings, remaining cost, deployment target, rollback path, and unresolved risks. Ship/no-ship is an explicit human decision. A no-ship decision preserves evidence and stops production release; it does not silently trigger a retry or wider scope.

### 17.4 Three metrics

1. **Cash-in:** attributed payment/revenue events from verified provider webhooks or synthetic local events, with a defined attribution window. Model estimates are not cash-in.
2. **All-in cost:** attributable model, Fly, Neon, Slack, provider/API, and operations cost.
3. **Owner-minutes:** measurable human time spent on intake, decisions, credential grants, interventions, and release approval per shipped unit.

### 17.5 Weekly digest and sunset

A digest should report cash-in, all-in cost, owner-minutes, budget remaining, incidents, and one recommended action. Kill/sunset is a proposal, not an autonomous destructive action. Paid resource termination, data deletion, and disabling a live customer process require owner authorization.

---

## 18. Development, validation, and adversarial testing

The system is not complete because the happy path works once. It is complete only when the boundaries and failure paths are exercised and evidenced.

### 18.1 Acceptance tiers

1. **Local Docker:** complete default development and deterministic product/security suite, no Fly/Neon credentials.
2. **Fly demo:** end-to-end product behavior, real Connector integration, Sprite wake/reconnect; no production isolation claim.
3. **Production-like:** three independent deployment units, negative connectivity tests, credential isolation, mTLS/request auth, rotation/revocation, and operational recovery.
4. **Neon:** branch-scoped remote Postgres, TLS verification, PgBouncer and migration/connection recovery tests.

A higher tier does not replace lower-tier reproducibility. Lower tiers must not be blocked on higher-tier credentials.

### 18.2 Deterministic tests

Required tests include:

- migrations, domain constraints, state transitions, and tenant/project scope;
- inbox/outbox atomicity and duplicate event deduplication;
- idempotent dispatch, tool callback, booking, and send;
- timeout and UNKNOWN reconciliation;
- lease expiry, worker restart, process kill, Sprite sleep/wake, and cold start;
- budget race and hard pause;
- takeover/hand-back generation race;
- authorization at effect time;
- expired/revoked run capabilities and Connector grants;
- UI session, CSRF, origin, idempotency, and tenant isolation;
- webhook SSRF/TLS/signature/size/timeout controls;
- Fly network positive and negative access tests;
- safe network setup/rotation/revoke/uninstall preserving foreign state.

### 18.3 Agent evaluations

Maintain a versioned corpus for customer conversations and adversarial inputs. Include ordinary service questions, ambiguous requests, incomplete qualification, prompt injection, malicious knowledge content, requests for unauthorized actions, budget exhaustion, model output malformed against schema, stale policy digests, human takeover, and provider unavailability.

Agent evaluation measures conversational quality and policy compliance, but it does not replace Core authorization tests. A passing transcript cannot prove that a stale booking is fenced; a deterministic race test must prove that.

### 18.4 Required adversarial categories

For each test, state the boundary, attacker's capability, expected refusal or safe behavior, and evidence file. Cover prompt injection, knowledge poisoning, unauthorized tenant/user/channel, forged/replayed Slack signatures, undeclared tools, destination manipulation, booking/recipient escalation, budget/turn excess, concurrent runs, stale generations, duplicate dispatch, lost callback, Sprite hibernation, UNKNOWN provider outcome, Connector revocation, model/provider outage, metadata/admin/DB egress denial, session/CSRF compromise attempts, and secret leakage from logs/traces/prompts/dumps/UI/evidence.

### 18.5 Evidence format

Proof manifests should record exact Git SHA, artifact/image/tool digests, environment, command, exit status, pass/fail/skip counts, and artifact paths. Every run report must identify what was not run and why. Historical evidence is preserved; new evidence identifies the exact version it proves.

---

## 19. Implementation sequence and gates

Plan 4 decomposes the architecture into P0–P13. The sequence is intentional; do not start dependent work around a failed or unverified gate.

| Phase | Purpose | Critical output / gate |
|---|---|---|
| **P0** | Authority, repo, and contract discovery | Reconcile Studio baseline/tag; prepare and obtain Role 2a amendment; dependency map; migration matrix; Fly6PN/license/API audit; verify actual Slack/model Connectors; name mTLS issuer and CI provider; inspect existing Distance/UI assets; owner confirms budget authority. P0 exit requires evidence for all rows and owner approval of amendment/matrix. |
| **P1** | Monorepo foundation and example migration | Root module, Taskfile, AGENTS, README, tracker, cards, CI, approved example migration, pinned Studio references, Studio build/test/CI proof. |
| **P2** | Local-first foundation | Docker PG18, migrations, fake providers, local secrets pattern, seed data, guided setup/doctor, UI/Core/agent local loop and forced restart simulation. |
| **P3** | Contracts and Role 2b data model | Runtime contract v1, conversation state machine, generation, domain tables, Item projection contract, API versioning. |
| **P4** | Core durability and effects | Transactional inbox/outbox, verified worker integration, run IDs, leases/retries, idempotency, dead-letter/replay, UNKNOWN reconciliation, booking/webhook adapters, generation fencing, budgets. |
| **P5** | Role 2a runtime | Bounded loop, six tools, provider adapter/Connector, per-turn statelessness, evaluations. |
| **P6** | Two-way Slack | Events API ingress, signature/replay checks, durable dedup, outbound Bot Connector, real dedicated-workspace round trip. |
| **P7** | Minimal UI | Buckets, conversation/thread, agent status, takeover/hand-back, evidence and UNKNOWN/error states, UI security tests. |
| **P8** | Real Studio lifecycle | Both roles authored/configured by Role 1 and taken through plan, approval, registration, validation/admission, PR, deployment, evidence—with no manual bypass. |
| **P9** | Fly demo | UI+Core Machine plus independent Sprite; Studio-managed connectivity; real Slack round trip; explicitly functional-only proof. |
| **P10** | Production-like topology | Separate public UI, private Core Machine, independent Sprite; private routing, mTLS, negative connectivity, rotation/revocation; HTTPS fallback if least privilege is not proven. |
| **P11** | Neon readiness | Branch-scoped PG18, verify-full TLS, migration/pool separation, PgBouncer compatibility, failure/recovery tests. |
| **P12** | Owner business loop | Gate 1, budget hard pause, Gate 2, ledger-backed metrics, weekly digest, owner-approved sunset proposal. |
| **P13** | Final acceptance and evidence | Product/framework scorecards, proof manifests, measured cost/latency baselines, residual risks, reproducible teardown, all Plan 3 exit criteria evidenced. |

### 19.1 P0 is the hard gate

P0 is not a documentation formality. It is the first deliverable and blocks all dependent implementation. It must:

- record the exact local and origin `v0.1.3` commits and reconcile the observed divergence;
- revalidate current W0/Phase 0–5 and active Studio sprint state against the selected baseline;
- draft the narrow Role 2a roadmap amendment and obtain explicit owner approval;
- map public module/API dependencies and ensure no `internal` imports;
- prepare and obtain approval for the example migration matrix;
- inspect the actual Fly Sprite/Connector/networking architecture and the supplied installer/license/provenance;
- verify actual Slack and model Connector identities, methods, scopes, and Sprite restrictions;
- identify mTLS issuer/rotation and the CI provider;
- inventory existing Distance work and define role/UI folder ownership;
- receive the owner decision on budget authority placement.

If any prerequisite is not resolved, affected phases remain blocked. Discovery can expose a smaller viable approach; it must not silently weaken the architecture.

### 19.2 Three Studio refinement lanes

After the baseline is reconciled and shared interfaces/roadmap amendment are frozen, Studio-dependent refinement is planned in three coordinated lanes:

1. Role 2a: bounded conversational runtime, Sprite wake/reconnect, scoped proposals/callbacks, enforceable run budgets/fencing.
2. Role 2b: durable run/effect records, effect-time authorization, outbox/dispatch, idempotency, reconciliation, takeover fencing, receipts.
3. Shared platform/networking: existing Fly/Sprite and Connector integration, credential custody, zero-CLI connectivity provisioning/reconciliation, and demo/production security proof.

Use separate owned cards/branches/worktrees and disjoint file ownership. Freeze shared interfaces and ADRs before parallel code changes. Integrate through a common branch with cross-lane compatibility and regression gates. Preserve the v0.1.3 tag and release refined Studio code separately after evidence is green. Do not rewrite unrelated Studio foundations or silently alter frozen contracts.

---

## 20. Decision register: fixed, conditional, and unresolved

### 20.1 Fixed owner decisions

- The canonical Miniapps workspace is `/home/chaschel/Documents/go/miniapps/` and the single Go module is `github.com/PithomLabs/miniapps`.
- The owner-locked role folder names are `distance-agent-2a/` and `distance-agent-2b-ui/`.
- Role 2a is in scope as a real bounded conversational-agent runtime, not a coding agent or single LLM wrapper.
- Role 2a runs in a dedicated persistent Sprite in production and in the demo.
- Role 2b owns durable business state and consequential business authority.
- Demo may colocate UI and Core on one Machine; production-like topology separates UI, Core, and Sprite.
- Slack is two-way: inbound Events API plus outbound Fly Sprites Slack Bot Connector.
- Local is Docker-first with PostgreSQL 18 and deterministic fake providers; Neon readiness is a separate tier.
- The owner expects Taskfile-first, zero-CLI ordinary development/operations.
- The project is Distance-essence, not full Distance parity.

### 20.2 Conditional choices

- Fly6PN is preferred only if the custom-network path can be audited and least privilege proved. Otherwise Studio uses private HTTPS wake/callback with short-lived capabilities.
- Model provider is chosen only after inspection of actual Fly Connectors and tool-calling support.
- River/another approved worker is used only after its public API and transaction/retry guarantees are verified.
- Calendar uses fake/local adapters until a live provider is approved.
- CRM begins with generic typed webhook; HubSpot only when named and approved.
- Revenue is synthetic until a live revenue/payment provider is approved.

### 20.3 Owner/P0 decisions still open

- Explicit approval of the Role 2a Studio roadmap amendment.
- Reconciliation of local and origin `v0.1.3` tag SHA and canonical Studio baseline.
- Approval of the file-by-file example migration matrix.
- Actual Connector availability, identity, scopes, and Sprite allowlist.
- mTLS identity issuer/rotation model and monorepo CI provider.
- Budget-authority placement: current recommendation is Role 2b owns the cap/authoritative spend evidence and G1/G2 are owner actions in Needs-you; P0-7 requires owner confirmation.
- Final planning ownership of work/cards across `distance-agent-2a/` and `distance-agent-2b-ui/`, while preserving the locked directory names.
- Fly6PN/custom network support and whether its security boundary can be proven.
- Actual live calendar/CRM/revenue providers, if any are to be used.

No value should be invented to make an unresolved item appear decided. The tracker must show owner action, blocked status, or unproven state explicitly.

---

## 21. Operational acceptance checklist

A production-minded handoff should not call the system ready until the following statements are supported by evidence:

### Role separation

- [ ] Studio/Role 1 owns approved artifacts, admission, deployment, Connector grants, and lifecycle evidence.
- [ ] Role 2a has only the six declared tools and scoped model/Slack Connector access.
- [ ] Role 2b owns domain state and validates every consequential effect at execution time.
- [ ] No business authority has leaked into prompts, model-generated state, UI-only checks, or agent-local files.

### Durability and correctness

- [ ] Inbound acceptance is transactional and deduplicated.
- [ ] Dispatch, callbacks, and tool results are idempotent.
- [ ] Process/Sprite restart does not lose work or trust local memory as authoritative.
- [ ] UNKNOWN external outcomes are reconciled, never blindly retried.
- [ ] Human takeover/hand-back fencing passes deterministic race tests.
- [ ] Budget limits are race-safe and hard pause is enforced by Core.

### Channels and integrations

- [ ] Slack inbound Events API and outbound Bot Connector are independently tested.
- [ ] Connector grants are default-deny and Sprite-specific.
- [ ] Provider availability and exact API methods are verified against the real owner environment.
- [ ] Calendar/CRM/payment live operations remain disabled until their owner gates are satisfied.

### Network and deployment

- [ ] Demo and production-like security claims are distinct.
- [ ] Core is not exposed as an unrestricted public service.
- [ ] Sprite has no database/business-provider credential path.
- [ ] Private networking passes positive and negative tests or the approved HTTPS fallback is used.
- [ ] Studio can inspect, reconcile, rotate, and revoke only its own network resources.
- [ ] Rollback/redeploy does not rewind Core business truth.

### Governance and evidence

- [ ] The actual Studio lifecycle is used for both roles; no manual bypass counts as framework acceptance.
- [ ] Approved policy/knowledge changes alter runtime behavior through Studio artifacts and approvals.
- [ ] Every claim is tied to exact source/config/artifact digests and evidence.
- [ ] Open risks, unrun tests, costs, and owner actions remain visible.
- [ ] The owner explicitly authorizes deployment and spend gates.

---

## 22. Glossary

| Term | Meaning |
|---|---|
| **Role 1** | Miniapp Studio authoring and governance lifecycle; the control plane for creating, approving, admitting, registering, deploying, and evidencing Miniapps. |
| **Role 2a** | The deployed bounded AI business conversational-agent runtime; interprets customer input and proposes actions through declared tools. |
| **Role 2b** | The deterministic Core/business authority; owns durable domain records, workflows, authorization, effects, idempotency, and receipts. |
| **Core** | The Role 2b service. |
| **Sprite** | Persistent Fly execution environment for Role 2a; filesystem/service registration persist, but process/RAM may not. |
| **Connector** | Credential custody and provider access mechanism; raw provider credentials remain outside the agent process. |
| **Run** | One bounded Role 2a execution initiated and tracked by Core. |
| **Effect** | A consequential business operation (booking, escalation, customer reply, outbound follow-up) that Core authorizes and records. |
| **Generation/fencing token** | Monotonic conversation version used to reject stale agent work after takeover or hand-back. |
| **Outbox** | Durable Core record of work to be dispatched after the owning transaction commits. |
| **Inbox/dedup** | Durable identity/state used to accept an inbound event once logically despite repeated delivery. |
| **UNKNOWN** | External operation may have succeeded, but the caller lacks definitive confirmation; reconcile before retry. |
| **Item projection** | Read-model representation of Needs you / Running quietly / Done today; not the source of business truth. |
| **Fly6PN** | Fly private IPv6 networking approach under evaluation for Core↔Sprite connectivity; acceptable only after least-privilege proof. |
| **Private-HTTPS fallback** | Authenticated wake/callback connectivity over TLS with short-lived scoped capabilities when 6PN cannot prove the required boundary. |
| **P0–P13** | Dependency-ordered implementation phases from Plan v4. |
| **G1/G2** | Owner Gate 1 (authorize/cap the build) and Gate 2 (ship/no-ship) in the business-value loop. |

---

## 23. Final architectural position

Distance Miniapps is a reference implementation of governed AI-native software in which the agent is useful, the business authority is deterministic, and the platform remains in charge of how the software is created and changed.

- **Role 1 matters because autonomy without a governed creation/deployment lifecycle is not a trustworthy platform.** It makes software, policy, credentials, approvals, and evidence inspectable and controlled.
- **Role 2a matters because the product needs genuine language understanding and adaptive conversation, not just a deterministic form dressed up as AI.** It performs the customer-facing reasoning, but stays within narrow tools, approved knowledge, budgets, and short-lived capabilities.
- **Role 2b matters because model intelligence is not durable authority.** It preserves truth across retries and restarts, authorizes effects at execution time, fences stale work, reconciles ambiguity, and gives humans the final control over consequential outcomes.

The value is in the combination. Role 1 governs the software. Role 2a makes the product conversational and adaptive. Role 2b makes its behavior durable, bounded, auditable, and safe to operate.

The engineering objective is not to eliminate humans. It is to make ordinary work autonomous within an explicit envelope while ensuring that approvals, budgets, security boundaries, ambiguous outcomes, and destructive actions remain visible and controllable by the owner.

**Implementation remains gated by Plan 4. P0 is the first deliverable. No execution is authorized until the owner explicitly says so.**

---

## Reference documents

- `plans/plan3.md` — consolidated architecture, product boundaries, security invariants, implementation phases, and exit criteria.
- `plans/plan4.md` — accepted implementation plan with P0–P13 work units, gates, and the 8 December 2026 baseline observations.
- `plans/plan3_review.md` — consolidated approval reviews and non-blocking P0 obligations.
- `role2a.md` — original Role 2a definition and rationale for the earlier deferral; superseded on scope by the later owner decision to include a bounded Distance pilot, subject to a formal Studio amendment.
- `plan_deepseek(6).md`, `plan_z(5).md`, and `plan_review(8).md` — historical product, role, and adversarial-review inputs; use only where consistent with the later consolidated plan and owner decisions.
