# Distance Miniapps — Consolidated Architecture and Revised Implementation Plan v3

**Revision:** Adds Studio-managed, zero-CLI Fly6PN/Sprite private networking based on the supplied `install.sh` and README review.

**Status:** Architecture proposal for coding-agent implementation planning only. **No implementation is authorized by this document.**

**Date:** 2026-12-08  
**Canonical local workspace:** `/home/chaschel/Documents/go/miniapps/`  
**Canonical Go module:** `github.com/PithomLabs/miniapps`  
**GitHub repository:** `PithomLabs/miniapps` (verified to exist; default branch `main`; no `README.md`, `go.mod`, or `Taskfile.yml` found at review time).  
**Product:** Distance-essence reference Miniapp demonstrating both Role 2a and Role 2b through the real Miniapp Studio lifecycle.

---

## 1. Executive decision

Build a minimal, production-shaped Distance clone as the flagship example in the `PithomLabs/miniapps` monorepo. It must exercise both runtime roles:

- **Role 2a — `distance-agent`:** a real, bounded AI-agent loop that handles customer conversations, consults approved knowledge, extracts qualifying information, checks availability, proposes or requests actions, and responds. In production, the agent process runs inside its own persistent Fly Sprite. The Sprite filesystem is persistent, but the process may sleep and restart; it is not the authoritative store for conversation or business state.
- **Role 2b — `distance-core`:** deterministic business authority. It owns durable conversations, contacts, tickets, interactions, booking state, agent runs, tool-call/effect records, queues, policy decisions, idempotency, and receipts. It validates and executes consequential effects.
- **Distance operator UI:** a deliberately minimal, server-rendered Go interface derived from the visual and interaction patterns of `PithomLabs/miniapp-studio-ui`. It exposes conversations, agent activity, human takeover, and the same three buckets: Needs you, Running quietly, Done today.

**Deployment topology is fixed as follows:**

| Environment | Role 2a | Role 2b | UI |
|---|---|---|---|
| Local development | Local Go agent process or local container using the same runtime contract | Local Go service | Local server-rendered Go UI |
| Demo on Fly | Dedicated persistent Fly Sprite | Combined with UI in one Fly Machine | Combined with Role 2b in that demo Machine |
| Ideal production | Dedicated persistent Fly Sprite | Separate private Fly Machine | Separate public-facing Fly Machine |

Combining UI and Role 2b is a **demo-only cost/complexity concession**. It proves functional integration, not host-level isolation between the public UI and Core. The production security proof must use three independently deployed units.

**Core product principle:** local-first and Docker-first; Fly-ready and Neon-ready. Fly and Neon are deployment targets, not prerequisites for developing and testing locally. The entire example must be built, validated, approved, deployed, and evidenced through the actual Miniapp Studio software-development lifecycle—not hand-built around Studio and then presented as a framework demonstration.

## 2. Source hierarchy and reconciliation of the reviews

The consolidated design retains the valid recommendations from the two attached reviews and resolves their conflicts using the owner’s later explicit decisions.

### 2.1 Governing owner decisions

1. All Miniapp examples are canonically housed under `/home/chaschel/Documents/go/miniapps/` in the single root Go module `github.com/PithomLabs/miniapps`.
2. The existing `distance/` codebase is the starting point for the Distance example; inspect and preserve valid work rather than recreating it blindly.
3. Role 2a is in scope and is the actual conversational-agent product, not a scaffold, a single LLM call, or a coding agent.
4. Production Role 2a runs in a dedicated persistent Fly Sprite.
5. Demo Role 2b and UI may share one Fly Machine. Ideal production uses separate Role 2b and UI Machines. Role 2a remains in its own Sprite in both topologies.
6. Slack must be genuinely **two-way**: inbound DMs and explicit mentions are handled by the agent, and the agent can reply through the configured Fly Sprites Slack Bot Connector.
7. Use the existing minimal `miniapp-studio-ui` design/patterns, not a full Distance contact-center UI.
8. Local development uses Docker PostgreSQL 18; remote readiness uses Neon PostgreSQL with the same migrations and SQL semantics.
9. The owner has a zero-CLI operating expectation. Setup, development, tests, tracking, evidence, and deployment preparation are Taskfile-first and agent/Studio-operated. Only genuinely owner-controlled credentials, approvals, and deployment authorizations may require owner action.
10. The objective is not full Distance parity. It is to demonstrate the essential behavior and production engineering of a governed AI-native Miniapp and deterministic companion service.

### 2.2 Valid review findings adopted

- Role 2b owns all durable business and agent-run state. Role 2a is stateless **per turn**: no authoritative conversation memory, run state, tool result, or business state resides on the Sprite filesystem. The agent receives the run context from Core or fetches it through a narrow, run-scoped API.
- The two-way communication model must survive Sprite sleep, cold wake, process restart, duplicate delivery, and lost responses. A permanently open gRPC stream is not the production default.
- Cross-repository dependency boundaries must be inspected and documented before implementation. No Miniapps code may depend on Studio `internal` packages.
- The demo topology cannot be presented as proof of production host/network isolation.
- Miniapp examples need a coordinated migration to the new canonical repository without silently breaking Studio tests, CI, or the approved Studio sprint.
- The `Item`/three-bucket projection is a read-model contract, not the source of truth for Distance domain data.
- Human takeover must be enforced by an atomic fencing primitive at effect execution, not merely checked when an agent run begins.
- Role 2b must enforce agent budgets, idempotency, concurrency, durable delivery, replay, and dead-letter/reconciliation semantics.
- Slack, model-provider, and Fly connector permissions must be explicit and validated against the actual configured connectors.
- Sprite private networking is a reusable Studio capability, not per-Miniapp shell scripting. Studio must automatically provision, verify, reconcile, rotate, revoke, and observe the network path; developers and coding agents express only high-level connectivity intent.
- The owner’s business-value workflow—Gate 1, approved budget cap, autonomous work within that cap, Gate 2, financial/effort metrics, weekly digest, and kill/sunset proposals—must be represented in the plan.

### 2.3 Review recommendations superseded or corrected

- The attached review's Slack outbound-only recommendation is rejected because the owner explicitly requires inbound Slack messages and agent responses. Slack inbound event delivery is a first-class acceptance requirement.
- The earlier always-open bidirectional gRPC stream is not the production default. It can be considered only as an explicitly costed always-awake demo experiment. Production uses durable dispatch plus Sprite wake/reconnect and authenticated callbacks.
- Fly6PN must be integrated as a Studio-managed networking provider. The supplied `symkat/sprites-fly6pn` installer is a behavioral reference, not something to execute with `curl | bash` or copy blindly. Its privileged setup, broad `/48` route, DNS mutation, peer lifecycle, and connector exposure require an explicit threat model. Prefer a Studio-owned, tested implementation using supported Fly APIs/CLI contracts and a pinned Sprite runtime artifact.
- A second additional business vertical is not required. The two golden workflows below provide the second product scenario. Existing examples remain separate framework examples and are migrated into the canonical monorepo.

## 3. Repository and source-of-truth model

### 3.1 Canonical Miniapps repository

Use the existing GitHub repository `PithomLabs/miniapps` and local path:

```text
/home/chaschel/Documents/go/miniapps/
  go.mod                         # module github.com/PithomLabs/miniapps
  Taskfile.yml
  AGENTS.md
  README.md
  plans/
    tracker.md                   # file-first, stable-ID tracker
    architecture/
    evidence/
  distance/
    contracts/
    agent/                        # Role 2a
    core/                         # Role 2b
    ui/                           # thin operator UI
    integrations/
    fixtures/
    evals/
    deploy/
  document-summarizer/           # existing example, migrated after inventory
  slack-notifier/                # existing example, migrated after inventory
  ...                            # every other verified Miniapp example
```

This is one Go module. Do not add nested Go modules inside `miniapps/` unless a demonstrated build/deployment requirement justifies an owner-approved exception. Separate binaries, build contexts, Fly app configs, and runtime manifests are still allowed per Miniapp.

The exact contents of `distance/` must be inventoried before moving or overwriting anything. Preserve useful existing implementation, tests, and history where practical.

### 3.2 Coordinated migration from `miniapp-studio`

The intent is one canonical home for deployable Miniapp examples. This is a cross-repository migration, not a local file move:

1. Inventory every deployable example currently stored in the Studio repository (including the current goldens and any app templates/fixtures) and classify source code versus framework test fixture.
2. Migrate the canonical deployable source into `PithomLabs/miniapps`, preserving history where practical.
3. Update Studio references and integration tests to consume an immutable commit/tag or pinned fixture reference from `PithomLabs/miniapps`.
4. Do not remove old Studio example content until all Studio build/test/CI paths have been updated and verified against the pinned new location.
5. Keep small schema/contract fixtures in Studio only when required for hermetic tests; they are not separate authoritative deployable Miniapp examples.
6. Sequence this with the current approved Studio convergence work. Revalidate the live Studio branch and W0/Phase 0–5 status; do not rely on stale commit references in older plans.

The coding agent must produce a file-by-file migration matrix showing old path, new path, ownership, history treatment, Studio references to update, and acceptance proof. No blanket `mv` or deletion of examples before that matrix is approved.

### 3.3 Studio dependency boundary

Before planning code, inspect the real module declarations and public package surfaces of Studio `kernel/`, `t1/`, River/workflow packages, `admit/`, `approve/`, projection/Item code, and any public SDK.

Rules:

- Never import Studio `internal` packages from `github.com/PithomLabs/miniapps`.
- Reuse published/public Go modules only where their module path, exported API, version, support status, and compatibility are verified.
- Use Studio HTTP/MCP/wire contracts for control-plane functions; do not import TTY ceremony or control-plane code into a runtime Miniapp.
- Do not copy or reimplement kernel authority. If a required capability has no supported public library/API, raise the smallest explicit Studio SDK/contract export proposal rather than smuggling internal imports or forking logic.
- River or another existing approved durable workflow primitive should be reused only after checking its real module path, version, transaction integration, retry/uniqueness semantics, and whether it supports the required outbox pattern. Do not add Redis/NATS merely because a plan says “queue.”

### 3.4 `Item` projection and ownership

- Role 2b owns its own database, including any `items` projection table. It never reads/writes the Studio database.
- Conversations, messages, tickets, contacts, agent runs, effects, and receipts remain domain/source-of-truth records.
- `Item` is a read-model projection for the common three-bucket shell. It must not replace or flatten the domain model.
- Inspect whether Studio has an exported projection package or stable wire contract. Import a public supported implementation if one exists and is suitable. If no such API exists, implement a thin Distance-side adapter against a documented public Item contract and propose the minimal reusable SDK/contract change separately. Do not duplicate Studio's authority engine or directly couple Distance to the Studio UI's PostgreSQL reader.

## 4. Formal Role 2a governance amendment

The frozen Studio plan previously deferred embedded Role 2a. The user's new requirement changes that product scope. The coding-agent implementation plan must not silently ignore the frozen-source conflict.

Before implementation, prepare a narrowly scoped Studio roadmap amendment (proposed `roadmap-amendment-02-distance-role2a.md`) and obtain owner approval. It must state:

- Studio still does not invoke or host the coding agent used to develop Miniapps.
- Role 2a is a Miniapp's own bounded **business conversational-agent runtime**, executed by the deployed product in a persistent Sprite.
- This is not Studio's authoring agent, not a general-purpose coding-agent harness, and not a Studio-wide arbitrary autonomous loop.
- Only the Distance pilot is authorized to validate this Role 2a pattern initially.
- Studio remains the authority for authoring, spec approval, admission, registration, deployment, credential grants, and evidence.
- Role 2b remains the sole authority for business records and consequential business effects.
- Existing exclusions remain: no new generic harness adapters, no Studio agent-dispatch scheduler, no new MCP tools without separate justification, no second policy authority, and no bypass of frozen K1–K8/class A–D controls.
- Required governance prerequisites and any contract/API amendments are named explicitly.

No Role 2a implementation begins until the amendment and any necessary prerequisite gates are approved.

## 5. Runtime topology and trust boundaries

### 5.1 Demo topology

```text
Internet / Browser / Slack Events API
              |
              v
+--------------------------------------------+
| Fly Machine: distance-demo                 |
|                                            |
| Public listener: minimal Distance UI       |
| Public ingress: Slack Events webhook       |
| Private/local listener: Role 2b Core API   |
| Role 2b process: DB, outbox, policies      |
| Shared Machine boundary (demo concession) |
+--------------------------------------------+
              |
              | authenticated Sprite wake + run request
              | authenticated tool/callback API
              v
+--------------------------------------------+
| Persistent Fly Sprite: distance-agent     |
| Role 2a service process                    |
| bounded agent loop                         |
| Fly Slack Bot Connector                   |
| Fly model-provider Connector               |
| no authoritative DB/business state         |
+--------------------------------------------+
```

The demo proves the end-to-end functional loop and connector integration. It does not prove that the public UI process is isolated from Core secrets at the host level. Use separate processes and ports, least-privilege Unix users where feasible, and process-scoped secret loading, but state clearly that one Fly Machine is one host-level trust boundary.

### 5.2 Ideal production topology

```text
Public Internet
      |
      v
+----------------------+        +-----------------------+
| Fly Machine: UI/Edge |------->| Fly Machine: Core     |
| public UI            | signed | private business API  |
| Slack event ingress  | relay  | DB + durable workflows|
| no DB/CRM/calendar   |        | sole business authority|
| credentials          |        |                       |
+----------------------+        +-----------------------+
                                           ^
                                           | authenticated tool calls,
                                           | callbacks and run completion
                                           |
                                  +-----------------------+
                                  | Persistent Fly Sprite |
                                  | Role 2a agent runtime |
                                  | scoped Connectors     |
                                  | no DB/CRM credentials |
                                  +-----------------------+
```

The three units have separate deployment identities, secrets, and narrowly authorized communication. UI/Edge holds only what it needs for browser sessions and Slack webhook verification/relay; it does not hold database, CRM, calendar, model, or Sprite-management credentials. Role 2b owns DB access and business-effect credentials. Role 2a receives only approved run context and narrow per-run capabilities; Fly Connectors keep provider credentials outside the Sprite.

### 5.3 Trust invariants

1. Role 2a never receives a direct PostgreSQL connection or unrestricted CRM/calendar/payment credential.
2. Role 2a cannot directly mutate Core domain state. It proposes tool calls/effects; Role 2b authorizes and executes them.
3. Every tool call is scoped to a tenant, project, conversation, run, generation, and expiry.
4. Role 2b validates every consequential operation at execution time, not merely at agent-run creation.
5. Human takeover increments a monotonic generation/fencing value atomically. Every external effect checks the current generation in the same transaction/serialized boundary that authorizes and records the effect. A stale agent generation is rejected with a typed error.
6. UI and Role 2b remain separate services even in the demo. In production they are separate Machines. The demo is not used as proof of host isolation.
7. Fly Connectors are granted to the exact agent Sprite only; “Allow all Sprites” is disabled. The model sees tool descriptions and results, never connector credentials.
8. Customer content, Slack messages, attachments, web content, and retrieved documents are untrusted inputs. They cannot modify policy, permissions, recipient allowlists, budgets, or tool definitions.

## 6. Role 2a: real agent runtime contract

### 6.1 Runtime behavior

Role 2a is a Miniapp whose runtime is a bounded conversational-agent loop. It is not just an LLM request wrapper. For each turn it:

1. Receives a durable run request and scoped conversation context from Role 2b.
2. Loads the exact approved knowledge-pack and responder-policy digests specified by the run.
3. Calls the selected model through the authorized provider Connector.
4. Chooses among the declared tools within a strict budget.
5. Uses tool results to continue the bounded loop.
6. Produces a final customer response and structured qualification/ticket proposal.
7. Reports progress, tool calls, completion/failure, and usage to Role 2b.

### 6.2 Six-tool initial contract

Promote the six tools from `role2a.md` into a versioned, schema-validated `distance-agent-runtime/v1` contract.

| Tool | Role | Authority |
|---|---|---|
| `kb_lookup` | Search approved business knowledge | Bounded read only; digest-pinned sources and retrieval provenance |
| `extract_fields` | Extract name, phone, address, job type, urgency, constraints | Pure computation; typed schema output |
| `check_availability` | Query calendar/availability through Core | Bounded read; tenant and resource scoped |
| `book` | Request a booking | Effect proposal only; Core verifies policy, availability, idempotency, generation and budget |
| `escalate` | Request owner/on-call escalation | Effect proposal only; Core validates urgency, destination and notification policy |
| `respond` | Request customer reply | Effect proposal only; Core validates channel, recipient, consent, takeover generation, text policy and idempotency |

The contract specifies per-tool input/output schema, authority class, timeout, idempotency key, typed errors, UNKNOWN outcome semantics, generation/fencing token, and audit fields. No shell, filesystem, arbitrary HTTP, arbitrary SQL, arbitrary MCP, or unbounded tool registry is available to the model.

### 6.3 Stateless per-turn Sprite and durable Core state

- Role 2b owns conversation history, contact/ticket state, current policy, agent-run records, model usage, tool-call status, result payloads, leases, outbox, and receipts.
- Role 2a receives the required context in `StartAgentTurn` or fetches it using a scoped run capability. The Sprite's filesystem is not a source of truth and must not store authoritative PII, conversation history, pending effects, or durable run checkpoints.
- The Sprite's durable filesystem contains the deployed agent binary, immutable non-secret runtime artifacts, and service registration only. Fly Connector credentials remain in Fly's Connector gateway.
- A cold wake starts a fresh process. The service manager must restart the agent service, and the agent must re-register/reconnect and drain work using Role 2b's durable queue.
- A Sprite checkpoint is not treated as a transaction checkpoint for business state. Core's durable records determine what must resume.

### 6.4 Budgets and stop rules

Role 2b is the enforcement point. It tracks and enforces at minimum:

- maximum agent turns per conversation;
- maximum model calls per run;
- maximum tool calls and repeated tool signatures;
- wall-clock deadline and per-tool timeout;
- input/output token budgets and cost estimate/actual usage;
- per-conversation and per-tenant spend envelope;
- retry count and provider rate-limit budget;
- maximum response size and message rate.

Each run request includes the remaining budget. Role 2a is instructed to stop gracefully when it approaches a limit. Role 2b hard-stops tool authorization and dispatch when the limit is exhausted. Budget checks must be race-safe under concurrent runs.

### 6.5 Conversation state machine

The plan must design and test a minimal explicit state machine, at minimum:

- `new` → `active_agent` after durable acceptance and run dispatch;
- `active_agent` → `active_human` on takeover, atomically incrementing generation and fencing old runs;
- `active_agent` → `needs_owner` on escalation or policy exception;
- `active_agent` → `resolved` only through an authorized completion path;
- `active_human` → `active_agent` only via explicit authorized hand-back that increments generation again;
- `resolved` → `closed` by deterministic retention/closure policy;
- all active states can become `failed/needs_attention` on unrecoverable errors without losing the conversation.

The implementation plan must specify reopen/reassign, duplicate inbound, cancellation, retry, and stale-work behavior. State transitions are serialized per conversation using Core-owned locking/leases and a generation counter.

## 7. Role 2b: deterministic authority and durable workflow

### 7.1 Core-owned records

At minimum, model separate durable entities for:

- tenants/projects and authorized users;
- contacts and channel identities;
- conversations and participants;
- inbound/outbound messages and interaction events;
- tickets, notes, assignments, priorities, and booking requests;
- approved knowledge-pack and policy versions/digests;
- agent runs, run attempts, model usage, and lifecycle state;
- tool calls and proposed/authorized/executed effects;
- transactional inbox/dedup records and outbox events;
- notification delivery and reconciliation state;
- Item projections and audit/receipt references.

Do not collapse these into one generic `items` table. `Item` is a UI projection only.

### 7.2 Durable event delivery

Use the existing approved Postgres/River workflow infrastructure where verified suitable. The intended pattern:

1. In one Core database transaction, persist the inbound event/message, dedup identity, conversation update, agent-run request, and outbox record.
2. A durable worker dispatches the run to Role 2a. Reuse River or the existing approved workflow primitive if its public module/API and transaction semantics fit; otherwise propose the smallest Postgres-backed outbox/worker implementation. Do not introduce a new queue technology without evidence.
3. The Sprite wake/request is retried safely. Every dispatch uses stable `run_id` and idempotency key.
4. Agent tool results and callbacks are recorded idempotently by `(run_id, tool_call_id)` and `(run_id, event_id)`.
5. Worker lease, attempt count, next retry, error class, and deadline are durable. Exhausted work moves to a dead-letter/needs-owner state with a documented replay/reconcile operation.
6. A lost response after an external effect produces `UNKNOWN`, not blind retry. Reconciliation queries the provider or uses a stable provider idempotency key.

Exactly-once network delivery is not assumed. The target is at-least-once delivery plus durable idempotency and one authorized effect outcome.

### 7.3 Human takeover fencing

A `conversations.generation` (or equivalent version) is incremented in the Core transaction on takeover and hand-back. Every effect envelope includes the generation. Core compares it against the current value at the atomic authorization/effect boundary. A stale effect is refused even if its model call began before takeover. Tests must force the race where an agent tool call is delayed, a human takes over, and the old call returns afterward.

### 7.4 Booking and integrations

- Calendar provider is an adapter behind the Core API. Local development uses deterministic fixtures/fake calendar. No provider-specific calendar credential reaches Role 2a.
- Booking uses hold/confirm/expiry semantics if the chosen provider requires them. Avoid double booking; use provider idempotency where possible and reconcile ambiguity.
- CRM MVP: generic typed webhook first; HubSpot second only when named and owner-approved. Jobber remains a stub unless specifically approved.
- Webhook outbound must enforce destination allowlists/SSRF protection, TLS, response-size limits, timeout, signing, retries and idempotency.
- No full integration marketplace or multi-CRM surface is required for this example.

## 8. Two-way Slack integration (mandatory)

Slack is a first-class channel, not an optional future notification.

### 8.1 Inbound path

Use Slack Events API delivery to a public HTTPS ingress endpoint on the UI/Edge service (combined UI+Core Machine in demo; UI/Edge Machine in production). That endpoint:

1. Verifies Slack request signature against the signing secret, timestamp freshness, and replay window.
2. Handles URL verification/challenge and only accepts the configured workspace/app.
3. Restricts to direct messages and explicit bot mentions in allowlisted channels for MVP; do not read all workspace history.
4. Persists/deduplicates by Slack `event_id` and relevant team/channel/thread/user identity through Role 2b before acknowledging durable acceptance.
5. Acknowledges Slack within its documented short response deadline, then processes asynchronously. Retry events converge to the same event record.
6. Rejects bot loops, unsupported event types, unauthorized users/channels, and oversized payloads.
7. Forwards the validated event to Core using a narrowly scoped service capability. The UI/Edge service has no DB/CRM/calendar/Sprite credentials.

Do not assume the Fly Slack Bot Connector itself supplies inbound Events API delivery. Validate that capability in the actual configured connector; unless proven otherwise, use the standard Slack Events API webhook for inbound events.

### 8.2 Outbound path through the existing Fly Sprites Slack Bot Connector

- Inspect the user's existing Connector configuration, connector type (Slack Bot, not Slack User), workspace, granted scopes, allowed Sprite identity/prefix/labels, and API usage examples.
- Turn off “Allow all Sprites”; allow only the Distance Role 2a Sprite identity.
- The Connector gateway holds the Slack credential; the raw token must never enter Sprite env, disk, logs, prompts, tool outputs, or evidence.
- Role 2a may formulate a reply, but outbound sends are authorized by Core. Core issues a one-time/send-scoped effect envelope binding workspace, channel, thread, exact message digest/content, conversation generation, expiry, idempotency key and allowed action. Role 2a uses the Slack Bot Connector to execute that approved send and returns the provider response/reference to Core.
- Core records delivery outcome and message reference. Ambiguous outcomes enter `UNKNOWN` and reconciliation, not blind re-send.
- The Bot Connector's available methods/scopes and limitations (including channel membership and lack of user-connector search permission) must be verified from the dashboard and live API usage sample. Do not grant broad read/history scopes just to implement inbound Events API.

### 8.3 Slack acceptance tests

- Direct message to the bot produces an agent response in the correct conversation.
- Explicit mention in an allowlisted channel produces a threaded response.
- Follow-up is tied to the correct durable conversation.
- Duplicate Events API delivery creates no duplicate turn or send.
- Invalid signature, stale timestamp, wrong workspace, unauthorized channel/user and bot-originated loops are rejected.
- Agent requests a consequential Core tool; Core policy/fencing authorizes or refuses it.
- Human takeover during a Slack response prevents the stale reply.
- Connector unavailable or Sprite asleep leaves the inbound event durable and recoverable.
- Real outbound reply uses the configured Fly Sprites Slack Bot Connector and its delivery reference is recorded.
- A dedicated test workspace/channel and cleanup procedure are used. No production channel or real customer data is a test fixture.

## 9. Model-provider and Connector strategy

Fly's current ecosystem documentation lists OpenAI and Anthropic API Connectors, while availability can vary by organization/rollout. The coding agent must inspect the user's actual dashboard rather than assume either is enabled.

- Use a provider-neutral model adapter in Role 2a.
- Select one MVP provider/model only after verifying the existing Fly Connector is available and supports the required tool/function-calling and streaming semantics. Record exact model identifier/version and connector endpoint allowlist.
- Prefer OpenAI or Anthropic Fly Connector to keep raw model API keys outside the Sprite. A Connector must be restricted to the Distance Sprite.
- If neither is available, stop and present the smallest owner decision: enable a Connector or approve a narrow alternative custody path. Do not silently put long-lived model credentials in Sprite environment variables.
- Local tests use a deterministic fake provider and a versioned conversation/evaluation corpus. Optional local model adapters are not a prerequisite for normal local testing.
- Model outputs are untrusted. Schema validation and Core authorization remain authoritative.

## 10. Fly networking and Sprite lifecycle

### 10.1 Production dispatch model

Do not use a permanently open gRPC stream as the default. Sprites can hibernate; RAM and running processes do not persist, although filesystem and service registrations persist. A request to the Sprite URL wakes it, and a registered Sprite Service restarts the process. The agent must therefore reconnect and rehydrate its work from Core after every wake.

Recommended production flow:

1. Core commits an agent run and outbox event.
2. Worker makes an authenticated request to the Sprite's private-by-default HTTPS URL, which wakes the Sprite service.
3. Sprite service starts fresh and accepts only authenticated, scoped run requests or drains a Core-issued durable work lease.
4. Sprite makes authenticated callbacks/tool requests to Core using short-lived run-scoped capabilities, not a long-lived all-powerful API key.
5. The agent completes/fails, reports usage and receipts, then exits/returns idle. Core owns all retry and recovery decisions.

The plan must account for wake latency, cold start, request timeout, retry, concurrency and dedupe.

### 10.2 Private network selection and fallback

The implementation plan must evaluate networking against the actual Fly organization and the three topologies (local, demo, production-like). Do not assume membership in an organization-wide default 6PN is an acceptable security boundary.

Preferred Fly path:

- Use a dedicated custom 6PN for the trusted Core↔Sprite trust domain where Fly supports the required Sprite peer attachment. Create the Core app in that network at app creation; Fly documents that an existing app cannot simply be moved to a different 6PN later.
- Keep the number of members in that network minimal. For production, the target is the Core app plus its authorized Sprite peer(s); do not place unrelated apps or tenants in the same network.
- The attached installer routes the entire network prefix (`AllowedIPs = <network-prefix>::/48`). Treat this as network-wide reachability, not a per-service ACL. The custom network boundary and negative-connectivity tests are therefore mandatory. Add application-level mTLS/service identity and request authorization regardless of the network route.
- For the combined demo UI+Core app, acknowledge that the Sprite can potentially reach any listener on that same Machine. The demo proves functional connectivity, not production UI/Core host isolation. Bind the Core listener only to the intended private interface/port; do not publish it through the public Fly service. The public UI remains a separate listener.
- For production, put the UI app outside the Core/Sprite trust network. Plan a narrowly scoped private Flycast route or authenticated relay from UI to Core; prove that this route does not expose the Core API to the public Internet or unrelated 6PNs.
- Do not enable split DNS for every Fly domain unless needed. Prefer resolving only the declared Core service name using a process-scoped resolver or a narrowly scoped DNS mechanism. Avoid globally replacing `/etc/resolv.conf` when a per-process resolver suffices.

Fallback:

- If custom 6PN/Sprite peering is unsupported, cannot be narrowed sufficiently, or fails negative-access tests, automatically use the private-by-default Sprite HTTPS wake URL and authenticated, short-lived run-scoped callbacks over TLS/mTLS. The same high-level Miniapp connectivity declaration must work; application code must not change when the provider falls back.
- Do not fall back to an unrestricted public endpoint or permanent bearer token. A public edge may be used only with explicit TLS, sender identity, short-lived capabilities, replay protection, rate limits, and a documented threat model.

Selection gate:

The implementation planner must compare (a) Fly6PN via the official Fly WireGuard peer API/`flyctl` capability, (b) private Sprite HTTPS wake/callback, and (c) any existing Studio-supported network primitive. Choose the simplest path that meets service identity, isolation, reliability, and zero-CLI requirements. Fly6PN is the preferred managed private-network provider only after these proofs pass; availability alone is not sufficient.

### 10.3 Studio-managed, zero-CLI Sprite networking (new mandatory platform workstream)

**Architecture rule:** private networking is infrastructure managed by Miniapp Studio, not a concern delegated to each Miniapp developer or coding agent. A Miniapp declares *which service it must reach and in which direction*; Studio chooses and reconciles the provider. Distance must not contain bespoke WireGuard installation, peer creation, DNS setup, or Fly token-handling code.

#### 10.3.1 High-level contract

Introduce or extend a reusable Studio networking capability only after inspecting the existing `SpriteManager`, `ConnectorManager`, Fly Machines adapter, deployment interfaces, and current Fly API credential custody. The capability should expose provider-neutral intent/status operations such as:

- `EnsureConnectivity(source, target, policy)`;
- `ConnectivityStatus(source, target)`;
- `ReconcileConnectivity(scope)`;
- `RotateConnectivityIdentity(scope)`;
- `RevokeConnectivity(scope)`.

Names are illustrative; the implementation plan must follow existing Studio interfaces and avoid creating a parallel control plane.

The Miniapp manifest/spec should declare only high-level intent, for example: Role 2a may call the authenticated `distance-core` agent/tool API; Core may wake/call Role 2a; no other service is reachable. The contract must capture source identity, target identity, direction, protocol/port, environment, tenant/project scope, lifecycle, and required authentication. It must not require app authors to specify WireGuard keys, peer names, IP prefixes, DNS forwarding, `wg`, `dnsmasq`, `sudo`, or installer flags.

#### 10.3.2 Ownership inside Studio

- Fold the reusable provider implementation into Studio's existing Fly/Sprite integration layer if inspection confirms that is the correct ownership boundary. Prefer an adapter/package within the existing `fly/` and Sprite integration architecture rather than a new standalone daemon or Miniapps-specific networking framework.
- Reuse existing `SpriteManager`, `ConnectorManager`, Fly Machines client, secrets/credential custody, policy, audit, and Taskfile patterns. Do not introduce a second Fly credential store, second approval authority, or new MCP tool unless a verified contract gap requires it and receives separate approval.
- Studio owns desired state, peer identity, provisioning, service configuration, health probes, reconciliation, rotation, revocation, cleanup, and audit evidence.
- The Miniapps repository consumes the published declarative connectivity contract. It must not import Studio `internal` packages or vendor the networking manager.
- If existing Studio interfaces cannot safely own this function, the planning agent must document the exact gap and propose the smallest reusable public interface/contract change before implementation. Do not duplicate the implementation inside Distance as a shortcut.

#### 10.3.3 The supplied installer is a reference, not a drop-in dependency

The attached `install.sh` (756 lines) and README describe a workable prototype with these behaviors: discover Fly Sprite Connectors; use an API token or Connector; query the Fly GraphQL API; create/remove a WireGuard peer; create a userspace WireGuard configuration; start tunnel and DNS Sprite services; support Sprites 1/2 service APIs; verify the WireGuard handshake and DNS; provide status/uninstall paths.

The plan must account for these implementation properties and risks:

1. **Privileged host changes:** it requires `sprite-env`, passwordless `sudo`, `/dev/net/tun`, apt package installation, `wireguard-go`, WireGuard tools, and optional `dnsmasq`. Do not install packages dynamically on every wake. Build or provision a versioned, pinned runtime artifact with verified checksums and compatibility tests.
2. **System DNS mutation:** it writes `dnsmasq` configuration and changes `/etc/resolv.conf`, with separate symlink and bind-mount paths. Prefer process-scoped DNS resolution. If system-level DNS modification is proven necessary, implement transactional ownership markers, backup/restore, crash recovery, and tests for both Sprite generations; never overwrite an unknown resolver configuration.
3. **Broad route:** it installs `AllowedIPs` for the whole network `/48`. Do not describe this as service-level least privilege. Use a dedicated custom network with minimal membership, then prove allowed and denied destinations. If this cannot be proven, use the HTTPS fallback.
4. **Credential boundary:** the script supports raw env/file tokens and Connector-based auth. Production must use a narrowly scoped WireGuard peer-management Connector or a trusted Studio control-plane credential path; never store an org-wide Fly token in the agent environment. The Fly WireGuard-scoped token can manage peers and read organization information, so connector identity/prefix/path policy and token expiry are material security decisions.
5. **Agent authority:** do not expose a Fly WireGuard management Connector as an LLM tool or let the model discover arbitrary connector endpoints. Investigate whether peer provisioning can be performed by Studio's trusted control plane or a separate restricted bootstrap identity. If the Connector must be available to the target Sprite during bootstrap, make the bootstrap phase separate from agent execution, restrict it to the exact Sprite identity, do not expose the capability to the model/tool registry, and remove/restrict the grant after provisioning where the platform permits. The agent runtime itself must not have peer-management authority.
6. **Peer lifecycle:** create names uniquely per Sprite/deployment and persist ownership metadata in Studio. A collision must fail closed. Never use the script's `FLY6PN_REPLACE_PEER=1` behavior as an automatic recovery path; never remove a peer unless Studio can prove it owns that peer. Rotation must create/verify the replacement before retiring the old peer, with rollback on failure.
7. **Private key:** generate per-Sprite keys, protect private material with restrictive filesystem permissions and a privileged networking service, and keep it unreadable to the agent process. Never log, render, or store the private key in repository/evidence/Taskfile arguments. Prove the agent process cannot read it.
8. **Connector/token lifecycle:** verify the actual Fly WireGuard token scope and expiry semantics. The sample setup uses a short-lived token; do not assume an expiring token stored in a Connector supports future rotation indefinitely. Define refresh/rotation, revocation, expiration alerting, and owner-action behavior. Use the narrowest available scope and shortest practical lifetime.
9. **Network policy:** the installer warns when Sprite network policy may block UDP 51820. Studio must preflight the required egress and fail with a precise owner-action request rather than silently weakening egress policy.
10. **Install/uninstall safety:** model install, status, repair, rotate, and uninstall as idempotent desired-state operations. Restore DNS and remove only Studio-owned services/routes/peers. Unknown or foreign state is preserved and reported. Avoid broad `rm -rf`, unverified peer replacement, and best-effort cleanup that reports success when teardown is incomplete.
11. **Source/license:** inspect the exact upstream commit and license before copying or adapting code. The supplied files do not establish a license grant. Prefer implementing against documented Fly APIs and the audited operational contract; if vendoring is proposed, include license/provenance and patch-maintenance analysis.
12. **Version drift:** test against the actual Sprite generation and `sprite-env` service API. Do not copy the installer's compatibility heuristics without contract tests. Pin all downloaded/build artifacts; no unpinned `curl | bash` or mutable branch dependency.

#### 10.3.4 Zero-CLI owner/developer experience

- Normal developer and coding-agent workflows require no `fly`, `sprite`, `wg`, `sudo`, `apt`, `curl`, or `dnsmasq` commands. All such operations are encapsulated by Studio's provider adapter and invoked through the existing Taskfile/Studio lifecycle internally.
- `task setup`/Studio setup detects the target Sprite, Fly organization/network, required connector grants, and runtime capabilities; it then performs an idempotent preflight and provisions/reconciles the declared connectivity.
- Add internal Taskfile/Studio operations (final names follow repository convention) for `network:doctor`, `network:ensure`, `network:status`, `network:rotate`, `network:revoke`, and `network:verify`. They are agent/Studio-operated tasks, not a checklist of commands for developers.
- Status must be machine-readable and human-readable: desired/observed network, Sprite peer identity, handshake age, route/DNS health, connector grant state/expiry, target reachability, denied-target probes, and last reconciliation receipt. Never include private keys or tokens.
- If the owner has not granted the necessary Fly WireGuard Connector/authorization, setup produces one frozen human-action request naming the exact Fly Dashboard location, minimal permission, Sprite restriction, why it is required, and how Studio will verify completion. Do not ask the owner to paste tokens into chat or source files. If Fly does not provide a non-CLI way to mint the required WireGuard-scoped token, disclose the single owner-only bootstrap command as an exception; do not make developers or coding agents run it and do not repeat it during ordinary development.
- The existing Slack Connector is separate from the Fly API/WireGuard Connector. Do not assume configuring Slack also grants private-network peer-management access. Reuse existing grants when present; request a separate narrowly scoped grant only if necessary.
- Local Docker networking uses a private Docker network with service DNS and the same high-level connectivity contract. No WireGuard, Fly Connector, or Fly6PN setup is needed locally. Neon readiness uses the same secure application/API path; do not connect the Sprite directly to Neon.
- If the Fly6PN provider is unavailable or fails its security gate, Studio automatically selects the pre-approved private HTTPS wake/callback provider and reports the selected provider. No Miniapp-specific code change is required.

#### 10.3.5 Required networking acceptance tests

- Fresh Sprite provisioned without a developer running CLI commands.
- Repeated setup is idempotent; no duplicate peers, keys, routes, DNS entries, or services.
- Sprite wakes/restarts and the networking service re-establishes the route without manual intervention.
- Core private endpoint reachable from the authorized Sprite; unrelated apps, other 6PNs, public administrative endpoints, metadata endpoints, and unauthorized ports are unreachable.
- Agent process cannot read the WireGuard private key, retrieve the Fly management token, or invoke Fly peer-management operations through its model tool surface.
- Connector is default-deny and restricted to the designated networking bootstrap/control identity; no Allow All Sprites.
- Connector expiry/revocation is detected and does not silently leave a false healthy status.
- Core address change/reboot is reconciled without stale configuration or dropped durable work.
- Rotation succeeds without losing the existing route; failure preserves the old working peer and reports failure.
- Revoke/uninstall removes only the exact Studio-owned peer/services/routes and restores any system configuration it changed.
- Malformed/unknown/foreign network state fails closed and is not deleted.
- Fallback to private HTTPS is exercised and preserves the same application contract.
- A Fly network outage or sleeping Sprite leaves agent work durable in Core and recovers on wake.

### 10.4 Service and persistent Sprite rules


- Register the agent API/worker using the Sprite service manager; do not rely on an interactive TTY/session remaining alive.
- Filesystem state is not authoritative. No durable database on Sprite local disk.
- No long-lived connection solely to prevent sleep. Always-awake mode is an optional, explicitly costed demo setting only.
- Repeated cold starts must pass the same run-level tests as warm starts.
- Sprite deployment uses immutable/pinned agent artifact and config digest. Rollback/checkpoint must not rewind Core business state.

## 11. UI: reuse minimal Studio design

Use `PithomLabs/miniapp-studio-ui` as a design and architectural reference. It is a standalone Go server-rendered app using Go templates, zero JavaScript, a narrow page layout, a Reader abstraction, inline evidence, native HTML controls, strict session handling, CSRF and idempotency for its guarded POST relay. Reuse the visual system and applicable patterns, not Studio-specific data access or authority.

### 11.1 Distance UI scope

- Three buckets: Needs you, Running quietly, Done today.
- A conversation list and a minimal thread/detail view.
- Visible agent status, last action, approved knowledge version, and reason for escalation.
- Clear human takeover / hand-back controls.
- Minimal ticket/contact summary when operationally relevant.
- Evidence/receipt disclosure for consequential actions.
- Slack source/channel/thread indication.
- Explicit service-outage, unknown-outcome, and retry states.

Avoid dashboard analytics, bulk inbox management, complex filters, custom ticket views, website builder, campaign-management UI, and other Distance bloat.

### 11.2 UI security

- UI reads only Core's authorized read API. It never reads Core tables directly.
- Session identity and tenant/project membership are resolved server-side.
- Writes are narrow POST routes with CSRF, origin/session checks, idempotency, size limits, and explicit response states.
- UI cannot invoke arbitrary Role 2a tools or obtain Slack/model connector access.
- In production UI/Edge has no DB credentials. In the demo shared Machine is acknowledged as one host trust boundary; process separation is not described as equivalent to separate Machines.
- Use Go `html/template` escaping, secure cookies, strict headers, rate limits and request-size limits.

## 12. Local-first and Neon-ready development

### 12.1 Local is the complete default

- Docker PostgreSQL 18 is the canonical local DB.
- Local UI, Core, agent process, queue worker, Slack ingress simulator, and fake connectors run without Fly or Neon credentials.
- Same migration tree, SQL, and application code as remote Neon.
- No requirement to use a cloud database to run unit/integration tests.
- Local agent process follows the exact production agent-run contract. Tests include forced process termination/restart to simulate Sprite sleep/wake.
- Docker resources use the unified ownership labels/reaper conventions established in Studio; no container sprawl.

### 12.2 Neon readiness

- Same PostgreSQL-major target (PG18), migrations, constraints, indexes, transaction semantics and SQL.
- Branch-scoped Neon DB for integration/acceptance. Production branch is never used for automated destructive tests.
- Verify TLS with `sslmode=verify-full`; fail closed on unknown endpoint identity.
- Keep migration connection separate from application pool and respect PgBouncer transaction-mode limitations; do not rely on session state or advisory locks across pooled transactions unless explicitly pinned to a direct connection.
- Explicitly test connection loss, branch reset/recreate, transaction retry and migration lock behavior.
- Neon is optional for local development; Neon readiness is a separate acceptance tier.

## 13. Zero-CLI lifecycle and local tracker

The owner must not be required to become the CLI operator. All tasks are Taskfile-first and designed for Studio/coding-agent execution.

### 13.1 Setup and developer experience

Provide one guided setup path that:

- inspects prerequisites and versions;
- validates Docker availability;
- creates/starts local PG18 and app services;
- provisions local development roles/credentials using the existing approved secrets pattern (OpenBao where applicable);
- applies migrations and synthetic seed data;
- prepares local fake Slack/model/calendar adapters;
- runs the initial health and policy checks;
- opens the minimal UI and links evidence.

If owner credentials/consent are missing, fail closed and produce one frozen human-action request with exact location, purpose, permission scope and verification step. Never ask the owner to paste a secret into chat or a source file.

### 13.2 Taskfile surface

Plan canonical tasks for at least:

- `setup` / `doctor`;
- `dev:up`, `dev:down`, `dev:serve`, `dev:reset` (safe, scoped only);
- `db:migrate`, `db:seed`, `db:check`;
- `test:unit`, `test:integration`, `test:lifecycle`, `test:agent-eval`, `test:security`, `test:all`;
- `slack:simulate`, `slack:verify`, `slack:live` (owner-approved live gate);
- `fly:plan`, `fly:preflight`, `fly:deploy:demo`, `fly:deploy:production-like`;
- Studio-managed `fly:network:doctor`, `fly:network:ensure`, `fly:network:status`, `fly:network:verify`, `fly:network:rotate`, `fly:network:revoke` (internally orchestrated; not owner CLI chores);
- `neon:preflight`, `neon:test`;
- `evidence:collect`, `tracker:check`.

Exact names should match repository conventions after inspection. The owner should invoke no individual CLI command to operate the product; agents may execute the Taskfile internally. Never include credentials in Taskfile args or logs.

### 13.3 File-first tracker

Create `plans/tracker.md` and structured cards under `plans/cards/` following the Miniapp Studio local tracker pattern. Each task has stable ID, scope, owner, dependencies, state, acceptance criteria, evidence paths, and explicit owner/peer blockers. Board status is derived from cards; evidence paths are real files. No task may be called complete without proof. Preserve the distinction between agent-side work and owner-terminal steps.

## 14. Owner business-value loop

The example must demonstrate how Studio supports the owner's business operating model, not just technical deployment.

### Gate 1 — authorize the build

- Owner provides a one-sentence outcome/intake.
- Studio produces a concise one-page plan including scope, success metric, risks, deployment plan, and cost envelope.
- Gate 1 approval arms a total budget cap and approved resource envelope. No spend-bearing build/deploy work begins before approval.

### Autonomous implementation within budget

- Studio/coding agent executes approved work autonomously within explicit scope.
- Cost accounting includes model/provider tokens, Fly Machine/Sprite compute, Neon usage, Slack and other provider/API costs, and attributable development operations.
- Role 2b or the Studio budget authority checks spend before authorizing new work. Approaching or reaching the cap pauses further cost-bearing work and emits a pending owner item; no “continue and notify later.”

### Gate 2 — ship or no-ship

- Owner sees verified acceptance evidence, deployment readiness, security findings, remaining cost, and rollback path.
- Explicit ship/no-ship decision. Ship approves release/deployment; no-ship retains evidence and stops production release.

### Three metrics

1. **Cash-in:** attributed revenue/payment events per Miniapp, using a provider-neutral verified webhook/ledger contract. Local mode uses deterministic synthetic payment events; no live payment provider is introduced without owner approval.
2. **All-in cost:** model, Fly, Neon, Slack and provider costs attributed to the Miniapp and run.
3. **Owner-minutes:** measurable owner time spent on intake, approvals, credential grants and operational intervention per shipped Miniapp.

### Weekly digest and kill/sunset proposals

- Generate a weekly one-word/status digest with cash-in, all-in cost, owner-minutes, budget remaining, incidents, and one recommended action.
- Surface automatic pause/kill/sunset **proposals**, not unapproved destructive actions. Owner authorization is required for termination of paid resources, removal of data, or disabling a live customer process.
- Slack may deliver the digest via the authorized connector, but the underlying figures come from Core/ledger evidence, not model-generated estimates.

## 15. Golden workflows and product scope

### Golden A — `golden-support-desk`

A web-chat or Slack inbound customer asks a real service question. The agent:

1. Reads the approved knowledge pack by digest.
2. Answers a service/price/area question or asks a qualifying follow-up.
3. Extracts required fields.
4. Checks availability through Core.
5. Proposes booking, escalation or additional question.
6. Core authorizes/executes approved effects under policy and generation fencing.
7. Agent responds through the correct channel; Core stores conversation, tool/effect record and receipt.
8. Human takeover interrupts/fences agent actions and lets the owner continue the same conversation.

### Golden B — `golden-outbound-reach`

A Core domain event schedules a follow-up with a bounded delay and a typed message. Recipient consent, opt-out, destination allowlist, rate limits, idempotency, and approval policy are checked. A reply returns through Slack or the initial supported web channel and is routed to the existing conversation/agent. Outbound copy is generated by the agent only within the approved policy and must pass Core authorization before dispatch.

### Explicitly omitted from MVP

- Voice/telephony and call transfers;
- Facebook/Instagram social DMs unless separately approved;
- full campaign builder and marketing automation suite;
- coaching/analytics dashboard;
- website builder;
- multi-location routing;
- full CRM marketplace and bespoke integrations;
- unrestricted agent tools or coding-agent capabilities.

The purpose is a minimal real product, not 100% Distance parity.

## 16. Implementation planning phases

The coding agent must convert the architecture into dependency-ordered work units. The following phases are the intended structure; exact task IDs and estimates should follow repository inspection.

| Phase | Workstream | Main outcomes | Gate/dependency |
|---|---|---|---|
| P0 | Authority, repo and contract discovery | Verify Studio live baseline; prepare Role 2a roadmap amendment; inventory/migration matrix; inspect public module/API boundaries; inspect existing Distance code and UI repo; inspect existing SpriteManager/ConnectorManager/Fly adapters; audit supplied Fly6PN installer, license, API/token scope, custom-network support and Sprite lifecycle | Owner approval of amendment; no frozen-contract guesswork |
| P1 | Monorepo foundation and example migration | Initialize `PithomLabs/miniapps`, root module, Taskfiles, tracker, CI; migrate canonical examples with Studio compatibility/pinned references | Migration matrix and Studio test proof |
| P2 | Local-first foundation | Docker PG18, migrations, local secrets, synthetic data, fake providers, one-guided setup, local UI/Core/agent startup | No Fly/Neon prerequisite |
| P3 | Contracts and Role 2b data model | Agent-runtime/v1, conversation state machine, domain schema, Item projection contract, API versioning | Schema/migration tests and public contract compatibility |
| P4 | Core durability and effects | Transactional inbox/outbox, River/approved worker integration, idempotency, UNKNOWN/reconciliation, booking/CRM adapters, generation fencing, budgets | Crash/replay/concurrency tests |
| P5 | Role 2a agent runtime | Bounded loop, six tools, model adapter/Connector, per-turn stateless execution, transcript eval harness | Prompt-injection/credential/tool-authority tests |
| P6 | Two-way Slack | Public Events API ingress; signature verification; durable event dedup; Fly Slack Bot Connector outbound; DM/mention round trip | Real Fly connector test in dedicated workspace/channel |
| P7 | Minimal UI | Reuse Studio UI visual patterns; three buckets; conversation/thread; takeover; evidence; safe error states | UI security and read-only separation tests |
| P8 | Real Studio lifecycle | Build both roles via Studio intent→plan→approval→register→validate→PR→deploy lifecycle; no manual bypass; tracker/evidence integration | End-to-end Studio authoring and governance proof |
| P9 | Demo Fly deployment | One UI+Core Machine plus independent persistent Sprite; Studio-managed connectivity provisioned/reconciled without developer CLI; real Slack round trip | Functional demo acceptance; explicitly not production isolation proof |
| P10 | Production-like security topology | Separate public UI Machine, private Core Machine on a dedicated custom 6PN, independent Sprite peer; separate UI-to-Core route; Studio-managed peer rotation/revocation and negative connectivity tests | Three-unit security proof; no org-wide default-network assumption |
| P11 | Neon readiness | Branch-scoped PG18, TLS/endpoint guard, same migrations, PgBouncer semantics, recovery tests | No production branch mutation |
| P12 | Owner business loop | Gate 1, armed budget, hard pause, Gate 2, three metrics, weekly digest, kill/sunset proposals | Evidence and owner approval tests |
| P13 | Final acceptance/evidence | Product + framework scorecard, on-disk evidence, known gaps, cost/latency baselines, reproducible teardown | All release criteria below |

**Sequencing rule:** P0 must confirm the current approved Studio roadmap/sprint prerequisites and complete or explicitly sequence the required Studio convergence. The older NSP plan states that Studio W0 convergence and frozen delivery-path work precede new vertical work; revalidate current repository status before assuming those prerequisites are complete. Distance must not destabilize the active Studio sprint or bypass its gates.

## 17. Security and adversarial test program

The plan must include deterministic tests plus controlled provider/Fly integration tests for:

- customer prompt injection attempting to override policy, disclose secrets, or redirect tools;
- knowledge poisoning and stale/unapproved knowledge-pack digest;
- unauthorized workspace, tenant, project, contact, channel and conversation access;
- forged/replayed Slack signatures and duplicate event IDs;
- unauthorized tool, destination, amount, booking, recipient or escalation target;
- model attempts to call undeclared tools or exceed budget/turn limits;
- stale agent run after takeover or hand-back generation increment;
- concurrent agents/runs on one conversation;
- duplicate outbox event, lost callback, worker crash, Sprite hibernation/cold start, timeout and repeated wake;
- ambiguous booking/send/CRM result (`UNKNOWN`) and safe reconciliation;
- connector revocation, provider outage, model rate limit and token exhaustion;
- DNS/egress restriction and denial of DB/metadata/admin endpoints from Role 2a;
- UI session/CSRF/tenant authorization and inability to invoke arbitrary agent tools;
- secret leakage in logs, traces, evidence, prompts, crash dumps and UI output;
- budget cap race, hard pause before exceeding the envelope, and Gate 2 no-ship behavior.

Each test must identify the security boundary, attacker capability, expected refusal, and evidence artifact. Agent transcript evaluation supplements but does not replace deterministic authorization tests.

## 18. Framework stress-test acceptance

There are two different acceptance results and they must never be conflated.

### 18.1 Product acceptance

- Both golden workflows complete locally with Docker PG18 and deterministic adapters.
- Slack inbound DM and mention work; outbound response is delivered through the configured Fly Sprites Slack Bot Connector.
- Agent can complete a bounded multi-step conversation with multiple tool calls.
- Human takeover wins every forced race.
- No duplicate book/send under retry; UNKNOWN outcomes reconcile.
- Sprite sleep/restart does not lose or duplicate business work.
- Minimal UI accurately displays conversation status, pending decision, agent activity and receipts.
- Demo Fly topology works end to end.

### 18.2 Framework acceptance

- Both Role 2a and Role 2b are authored/configured through the actual Studio Role 1 workflow.
- Studio's approved plan/spec/manifest is the source for deployment and runtime policy digests.
- Agent policy/knowledge/escalation threshold can be changed through an approved artifact/ceremony without editing Core source code.
- Studio admission checks the declared agent manifest/tool surface and the required security properties.
- Role 2a and Role 2b can deploy independently; updating one does not require rebuilding the other unless a versioned contract changes.
- Studio evidence records artifact digest, deployed version, runtime version, connector grant identity (not secret), and approval receipts.
- Revoking a Connector grant or run capability causes a tested fail-closed refusal.
- A local `go test ./...`/Taskfile suite and actual Studio gates run without relying on Neon/Fly unless explicitly categorized as live owner gates.
- The production-like three-unit topology passes negative connectivity and credential-isolation tests. The combined demo topology is not claimed to prove host isolation.

Every requirement-G claim must name: (a) the artifact/config; (b) the Studio operation that changes it; (c) the runtime behavior that changes; and (d) the evidence proving the behavior. Example: update an approved escalation threshold from one value to another through the Studio approval flow; observe the new digest in the next fixture run and prove old config remains rejected.

Do not add a third business vertical solely to prove reuse. The two roles, two golden workflows, existing migrated examples, and independent deployment/version tests form the planned proof. A third example is a later extension unless the owner explicitly adds it.

## 19. Business and operational measurements

Record baselines rather than inventing targets:

- time to first useful response (not merely automatic acknowledgement);
- qualification completeness and correction rate;
- booking conversion and duplicate-booking rate;
- escalation and human-takeover latency;
- agent run success/failure/timeout/retry rate;
- model tokens/cost and cost per resolved conversation;
- total Fly Sprite/Machine and Neon cost;
- Slack event-to-response latency;
- owner-minutes and amount of work needing owner judgment;
- revenue/cash-in attributed to the Miniapp when a verified payment/revenue source exists.

Metrics are hypotheses and operational evidence, not arbitrary release gates. Never synthesize cash-in or claim conversion lift without source-backed events and a defined attribution window.

## 20. Owner decisions and credentials

The implementation-plan author must distinguish decisions that can be recommended from those requiring owner approval.

| Decision | Default recommendation | Owner action |
|---|---|---|
| Role 2a roadmap amendment | Approve Distance-only bounded Role 2a pilot; preserve all other frozen exclusions | Required before implementation |
| Model provider | Use an existing Fly OpenAI or Anthropic Connector if visible and suitable; no raw key in Sprite | Confirm actual available connector/model and cost envelope |
| Slack Connector | Use configured Slack Bot connector; exact Sprite-only allowlist | Verify connector identity, workspace, scopes and allowed Sprite |
| Slack channel scope | DMs + explicit mentions in a dedicated test workspace/channel | Approve test workspace/channel and bot installation |
| Calendar | Local fake; provider adapter selected later | Name provider only before live booking integration |
| CRM | Generic signed webhook first | Name HubSpot/Jobber only if needed |
| Fly networking | Studio-managed Fly6PN provider on a dedicated custom 6PN if peer isolation passes; private Sprite HTTPS wake/callback as automatic fallback | One-time approval of a WireGuard-scoped Fly API Connector/custom network only if not already provisioned; any token bootstrap CLI is owner-only and exceptional |
| Production isolation | Separate UI/Core Machines + Sprite | Required before claiming production security proof |
| Revenue source | Synthetic local events, provider-neutral ledger seam | Approve live provider only if real revenue integration is required |
| Multi-tenancy | Single-tenant reference deployment, tenant/project scoping in contracts and tests | Expand only if a named use case requires live multi-tenant deployment |

Owner secrets are configured in Fly Connectors/approved secret custody flows; never paste them into chat, repo files, Taskfile args, or unredacted evidence.

## 21. Evidence, tracker, and release discipline

The final implementation plan must require:

- `plans/tracker.md` plus stable-ID cards with dependencies and evidence paths;
- architecture decisions/ADRs for Role 2a amendment, stateless Sprite, communication/wake model, connector custody, projection boundary, and demo-vs-production topology;
- local test evidence, live Docker evidence, agent evaluation corpus/results, security refusal evidence, Slack round-trip transcript, Fly deployment receipts, Neon branch proof, and cost/metrics records;
- machine-readable proof manifests with exact Git SHA, tool versions, image digests, command, exit status, pass/fail/skip counts and artifact paths;
- clear PASS / FAIL / UNPROVEN / NOT RUN / OWNER ACTION labels. No transcript claim without the underlying artifact;
- preserve historical evidence. New evidence must identify the exact code/config SHA it proves.

The final report must explicitly state residuals: Sprite wake latency, idle/cold-start behavior, any always-awake demo cost, Connector availability/permissions, Fly6PN support status if used, Neon owner gate, and any unproven cross-network isolation.

## 22. Final exit criteria

The Distance Miniapps plan is implementation-ready only when:

1. Role 2a amendment is approved and frozen conflicts are reconciled.
2. `PithomLabs/miniapps` repository boundaries and example migration matrix are approved.
3. Public Studio module/API dependency map is verified; no internal package imports are proposed.
4. Item/projection ownership and reusable contract are resolved.
5. Role 2a stateless-per-turn and Core durable-state ownership are explicit.
6. Durable outbox/worker, Sprite wake/reconnect, callback, retries and reconciliation are specified.
7. Demo and production topologies have distinct security claims and test gates.
8. Slack inbound Events API and outbound Connector paths are separately designed and accepted.
9. Model Connector/provider path is verified against the actual Fly organization.
10. Human takeover, tool authority, budgets, tenant scope and external-effect idempotency have deterministic invariants and tests.
11. Local zero-CLI setup, Docker PG18, tracker, Taskfiles, fake connectors and Neon readiness are fully specified.
12. The actual Studio lifecycle is invoked as the way to author/approve/admit/deploy both roles; no hand-built bypass is counted as framework acceptance.
13. Owner Gate 1/Gate 2, budget and business metrics are part of the example's lifecycle.
14. Every acceptance criterion has a test/evidence method and a named dependency.
15. Sprite networking is provisioned and reconciled by Studio from high-level connectivity intent; developers and coding agents do not run or reason about Fly6PN installation details.
16. The supplied installer has been audited for source/license, privilege requirements, token scope/expiry, route breadth, DNS mutation, peer ownership, version drift, and teardown; no unpinned remote script is executed.
17. Fly6PN/custom-6PN reachability is demonstrated with both positive and negative tests; if least privilege cannot be proven, the private HTTPS fallback is used without changing Miniapp code.
18. Studio can ensure, inspect, rotate, revoke, and remove only its own Sprite network peer and related resources; all actions produce evidence and never overwrite/delete foreign network state.
19. Local Docker networking implements the same logical connectivity contract without Fly credentials or Fly CLI.

**Recommended final framing:** Distance Miniapps is not a Distance feature-for-feature clone. It is the canonical Miniapp Studio reference project demonstrating how to author, govern, deploy, and operate a bounded AI agent (Role 2a) alongside a deterministic business service (Role 2b), with a minimal AI-native operator UI, two-way Slack integration, durable business effects, and a fully local-first development workflow.

---

## Appendix A — Current platform facts to revalidate during implementation planning

This is a planning-time snapshot, not a substitute for checking current Fly/Slack/Neon documentation and the user's actual dashboard immediately before implementation.

- Fly Sprites preserve filesystem and service registrations while running processes/RAM do not persist across hibernation; a request to a Sprite URL wakes it, and registered Services restart. This supports durable Core queue + wake/reconnect rather than a permanent process/stream assumption. See [Fly: Working with Sprites](https://docs.fly.io/sprites/working-with-sprites).
- Sprites Connectors keep provider credentials outside the Sprite and are grantable by Sprite identity/prefix/labels. Fly's published connector directory lists OpenAI and Anthropic API connectors (organization availability varies) and Slack Bot/Slack User variants. The Slack Bot connector's allowed methods depend on granted permissions and channel membership; Fly's page notes it does not have the User connector's search permission. See [Fly agent ecosystem](https://fly.io/sprites/ecosystem/).
- Fly's November 18, 2026 Fly6PN announcement describes WireGuard peer setup and links to the `symkat/sprites-fly6pn` implementation. The November 9 changelog describes the WireGuard-scoped token + Connector concept but calls the implementation a small Go service and says it had not yet been used for serious workloads. Do not misstate the helper as a first-party supported installer; inspect/pin it if selected. See [Fly Nov 9](https://fly.io/changelog/use-sprites-connectors-and-flyctl-to-add-sprites-to-your-6pn/) and [Fly Nov 18](https://fly.io/changelog/introducing-sprites-fly6pn-connect-your-sprite-to-the-fly/).
- Fly custom private networks isolate apps in distinct 6PNs; cross-network access requires explicit configuration. Verify whether and how Sprite peering supports a custom network before claiming network isolation. See [Fly custom private networks](https://fly.io/docs/networking/custom-private-networks/).
- Slack Events API inbound delivery is separate from the Fly Bot Connector's outbound API usage; verify Slack signature, event retry/dedup, acknowledgment and scopes against current Slack docs and the specific installed app.

## Appendix B — Sources used

1. Owner-supplied `role2a.md` — definition, six-tool starting contract, reasons and disadvantages of deferral, bounded business-agent distinction.
2. Owner-supplied `plan_deepseek(6).md` — Distance essence and prior Role 2a/Role 2b deliverables.
3. Owner-supplied `plan_z(5).md` — Distance product essence, Role 2a argument, prior role mapping.
4. Owner-supplied `plan_review(8).md` — six structural blockers, contradictions, and additional must-add requirements; selectively reconciled above.
5. `PithomLabs/miniapp-studio-ui` README, `go.mod`, `Taskfile.yml`, `internal/ui/server.go`, `internal/ui/reader.go`, and `internal/ui/templates.go`, inspected from its `main` branch. Reuse its UI design and server-rendering patterns; its internal packages are not an importable external library.
6. `PithomLabs/miniapp-studio` `plans/vision/next-sprint-implementation-plan.md`, inspected as a source for frozen-role and W0 sequencing conflicts. Revalidate the current Studio branch/status before relying on its baseline.
7. Fly Sprite lifecycle, Fly Connectors, Fly6PN and custom 6PN documentation/changelog links in Appendix A.

**Planning-only notice:** This revised plan defines the intended architecture and required planning decisions. It does not authorize changes to Miniapp Studio frozen contracts, the Studio repo, the Miniapps repo, Fly resources, Slack configuration, or Neon projects.


## Appendix C — Supplied Fly6PN installer and README review

Read /home/chaschel/Documents/go/sprites-fly6pn-main files

The owner supplied `install.sh` (756 lines) and `README(20261208-091550).md` (128 lines). They are inputs to the implementation-plan author, not automatically approved dependencies.

### C.1 Behavior to preserve where justified

- Connector discovery checks the Sprite Connector gateway, supports a custom Fly API Connector, and uses the Fly GraphQL API for organization discovery and WireGuard peer creation/removal.
- A WireGuard peer is generated per Sprite; userspace `wireguard-go` is supervised as a Sprite service.
- Optional split DNS forwards Fly domains to the organization resolver and other DNS to the Sprite resolver.
- Services are created through `sprite-env services` with compatibility handling for different Sprite service API generations.
- Readiness checks verify WireGuard handshake and DNS; status and uninstall operations are provided.
- The code supports connector, environment-token, and token-file modes. Production must use a connector/control-plane custody path; raw long-lived token modes are not accepted for the agent.

### C.2 Behaviors that must not be copied without redesign

- It requires passwordless `sudo`, `/dev/net/tun`, package installation, and host resolver manipulation.
- It adds `AllowedIPs = <prefix>::/48`, granting route reachability to the entire selected 6PN. This is acceptable only if the custom network is demonstrably dedicated to the Core trust domain; it is not a service ACL.
- It may delete an existing peer before creating a replacement when `FLY6PN_REPLACE_PEER=1`; Studio must use ownership-verified, make-before-break rotation instead.
- It automatically creates and removes peer resources based on local files; Studio must maintain authoritative desired state and resource ownership so a lost Sprite filesystem cannot orphan or delete the wrong peer.
- It modifies `/etc/resolv.conf` by symlink or bind-mount strategies and attempts to restore it. Prefer process-scoped DNS. If system mutation is unavoidable, use explicit ownership markers and crash-safe restoration.
- Its sample short-lived WireGuard-token setup does not by itself define long-term token renewal/revocation for a persistent Connector. Token lifetime and rotation must be explicitly designed.
- The README's install/uninstall command examples should be checked before reuse; do not copy commands uncritically.

### C.3 Required Studio integration boundary

The correct deliverable is not “Distance runs `install.sh`.” The correct deliverable is “Studio offers a reusable Sprite connectivity capability.” Studio owns peer provisioning and lifecycle, calls the Fly provider adapter, coordinates Sprite service configuration, checks connectivity, and records evidence. Distance only declares its required service relationship in its approved Miniapp manifest.

The preferred implementation is a tested Go/provider adapter in the existing Studio Fly/Sprite integration layer, using supported Fly interfaces and a pinned runtime component where needed. It may wrap a pinned helper only if the exact source revision is audited, licensed for use, reproducible, and covered by the same lifecycle tests. No runtime `curl | bash`, no unpinned `main` branch, no developer-entered tokens, and no Miniapp-specific WireGuard code.

### C.4 Current Fly references to revalidate during planning

- Fly announced Sprites Fly6PN on November 18, 2026 and links the setup to the `symkat/sprites-fly6pn` helper: https://fly.io/changelog/introducing-sprites-fly6pn-connect-your-sprite-to-the-fly/
- Fly's November 9 changelog describes the WireGuard-scoped token and Connector approach, while describing the peer-side networking implementation as a small experimental Go service: https://fly.io/changelog/use-sprites-connectors-and-flyctl-to-add-sprites-to-your-6pn/
- Fly documents `fly wireguard create` with `--network` for custom networks: https://fly.io/docs/flyctl/wireguard-create/
- Fly documents that custom 6PNs isolate apps, that existing apps cannot be moved between networks, and that cross-network access needs explicit configuration: https://fly.io/docs/networking/custom-private-networks/
- Fly's December 2, 2026 changelog says Sprite management commands were merged into `flyctl` v0.5.20. This is useful for Studio orchestration but does not prove that a supported built-in Sprite Fly6PN service installer exists: https://fly.io/changelog/manage-sprites-from-the-fly-cli/
- Fly Connectors are default-deny and support per-Sprite access and path patterns; raw provider credentials stay in the Connector control plane: https://fly.io/connectors/

These sources establish available platform primitives, not a guarantee that the supplied community installer is production-supported or that its broad route satisfies this project's security needs. The implementation-plan author must re-check current docs, exact APIs, and the actual owner dashboard before selecting the implementation.

## Addendum D — Miniapp Studio baseline and concurrent role refinement

**Effective baseline:** Start all Studio-dependent Distance Miniapps work from `PithomLabs/miniapp-studio@v0.1.3`. At the start of implementation, resolve the tag to its full commit SHA and record that SHA in the tracker and evidence. Do not silently substitute `main`, an untagged checkout, or a different release. The v0.1.3 source is the baseline to refine; it is not a prohibition on the Studio changes required below.

**Concurrent Studio refinement:** Plan and execute three coordinated workstreams, using separate owned cards/branches or worktrees:

- **Role 2a:** add only the Studio capabilities required for the bounded conversational-agent runtime, Sprite lifecycle/wake/reconnect, scoped tool proposals and callbacks, and enforceable run budgets/fencing. Role 2a remains without business-data or direct database authority.
- **Role 2b:** add only the Studio integration needed for deterministic durable authority: persisted run/effect state, authorization at effect time, outbox/dispatch, idempotency, reconciliation, takeover fencing, and audit receipts.
- **Shared platform / Plan v3:** where the role lanes require it, refine Studio's existing Fly/Sprite and Connector integration to provide Studio-managed connectivity, credential custody, zero-CLI provisioning/reconciliation, and the demo/production security proofs in this plan. Prefer extending existing Studio interfaces over introducing a parallel control plane or Distance-specific infrastructure.

Freeze shared interfaces and any required ADR/roadmap amendment before parallel implementation. Keep file ownership disjoint; integrate additive changes through a common integration branch, with compatibility and regression gates across Studio and both roles. Revalidate public module boundaries and importability against v0.1.3; Distance must not import Studio `internal` packages. Do not silently break frozen contracts or rewrite unrelated Studio foundations. Preserve the v0.1.3 tag; release/tag refined Studio code only after its acceptance evidence is green, and record the resulting commit/release separately.

This addendum changes the Studio starting point and refinement sequence only. All product boundaries, security invariants, topology decisions, and acceptance requirements in Plan v3 remain in force.
