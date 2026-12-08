The six requirements are compatible with a single coherent architecture. I would strengthen them with one overarching principle:

**Local-first must mean the complete product can be developed, tested, and demonstrated locally without Fly credentials, Neon accounts, or manual CLI intervention. Fly and Neon are deployment targets, not prerequisites for the development experience.**

The UI should remain deliberately small, while the backend and runtime demonstrate production-grade behavior.

## **1. Refined product direction**

# **Distance Miniapps**

A real-world reference application and framework stress test.

[Transform Your Communication with Unified Inbox - SAAS First](https://images.openai.com/static-rsc-4/3rqZEBdWbRyyx-QPZWV8DRKfi7bdDAJEDW7zSdbUF5VBytCTDIKNfpNbIa7pY8vBfW4WCrjuUdDFFW_lDbF5CXkv12XzcitzTx7zf1cnDLxnQvGxkAoU1qE5NZqTFFdrKJAsCLRQR4HKcKIBG7phCeKiwttd88vnVVW109Vku1k?purpose=inline)

**Role 2a — Agent**

Fly Sprite / locally hosted agent runtime

[Tickets table view – Clean Support Management UI by Jason D on Dribbble](https://images.openai.com/static-rsc-4/fmOOeXxfcdYHjUTn2UzIOdo0FG8u42a0ILirvoyPwXgiG3uWnAmxBvbFKIkW1rJCRn69ygv-nv7DKoN8trzY8DN80ywXRLjotJcSEvubdwEECmdNC1b2F2JIOEFw2O2jN7EP2gnALsEWRHFEhmUl2qEM2GxJ4vwW7DlOF4junw8?purpose=inline)

**Role 2b — Core**

Fly Machine / local Go service

**One shared operator experience**

Three buckets: Needs you · Running quietly · Done today.

The application should demonstrate that Miniapp Studio can build, govern, operate, and observe both deterministic business software and a real AI agent without creating a Distance-specific framework.

## **2. Technology and operating principles**

| Concern           | Default                                          | Future/deployment target        |
| ----------------- | ------------------------------------------------ | ------------------------------- |
| Source            | `/home/chaschel/Documents/go/miniapps`           | GitHub repository               |
| Go module         | `github.com/PithomLabs/miniapps`                 | Same module                     |
| UI                | Existing `miniapp-studio-ui` design and patterns | Fly Machine                     |
| Agent runtime     | Local process / isolated local execution         | Fly Sprite                      |
| Core runtime      | Local Go service                                 | Fly Machine                     |
| Database          | Docker PostgreSQL 18                             | Neon PostgreSQL                 |
| Durable workflows | Existing Studio-supported workflow primitives    | Fly-compatible worker execution |
| Development       | Taskfile-first, zero CLI for owner               | Same guided operations          |
| Progress          | Local file-first tracker                         | GitHub-backed source control    |

I verified the UI repository's actual implementation. It uses server-rendered Go templates, zero JavaScript, a Reader interface, a narrowly guarded mutation relay, and explicit handling of uncertain outcomes. These are useful patterns to reuse. They do not require Distance to access Studio's database directly. [miniapp-studio-ui repository](https://github.com/PithomLabs/miniapp-studio-ui?utm_source=chatgpt.com).

## **3. Important architectural details to add**

These are the areas I would strengthen before asking a coding agent to write the implementation plan.

### **A. Reuse the existing UI, but separate its responsibilities**

The `miniapp-studio-ui` repository is the visual and interaction reference. Reuse its existing design language and architectural patterns:

- Server-rendered Go templates; no JavaScript framework.
- Narrow, responsive page layout.
- Three activity buckets.
- Inline evidence and detail disclosure.
- Clear status and error states.
- Accessible native HTML interactions.

However, Distance needs a small additional surface for its actual business purpose: a customer conversation thread, agent activity, and human takeover. This should be a minimal extension, not a full contact-center interface.

Keep these interfaces distinct:

1. Studio developer workspace: build, deployment, milestones, evidence.
2. Distance operator workspace: conversations, decisions, tickets, agent activity.

Both should feel consistent, but neither should become a database-backed UI that bypasses the owning service.

### **B. Local-first, Fly-ready**

The most important distinction is between the agent's *execution environment* and its *runtime host*.

**Local development**

**Role 2a**

Agent process in an isolated local environment

**Role 2b**

Local Go service

Versioned contracts, events and authenticated APIs

**Local PostgreSQL 18 + local model/provider adapters**

**Fly deployment**

**Role 2a**

Fly Sprite during development; Fly Machine for a persistent production agent host

**Role 2b**

Fly Machine running the deterministic core

**Neon PostgreSQL + production credential and provider integrations**

Fly's own current architecture distinguishes persistent Sprites from Machines that host long-running agents and services. It also supports separating an agent's trusted process from code execution in a separate Sprite. That distinction should be reflected in Studio's deployment contract, not collapsed into one generic "agent container."&#x20;

[image](https://www.google.com/s2/favicons?domain=https://fly.io\&sz=32)

Fly+1



For this Distance agent, the Sprite is not automatically the production agent itself. The production host and the execution sandbox are separate decisions.

### **C. Docker-first, Neon-ready**

Local development must work with Docker PostgreSQL 18, disposable databases, deterministic fixtures, and repeatable Taskfile commands.

Neon should be an explicit environment adapter, not a second database architecture.

Important requirements:

- Same migration history and schema across local and Neon.
- Same SQL semantics and application code.
- No local-only schema assumptions.
- TLS and endpoint policy enforced for remote connections.
- Branch-scoped development/test credentials.
- No production branch use in automated tests.
- Migration connections separated from pooled application connections.
- Retry, connection-loss, and transaction behavior tested.

Neon's pooled connection uses PgBouncer transaction mode, which has different session-state limitations than a direct connection. Plan around that distinction rather than treating all PostgreSQL URLs as interchangeable.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://github.com\&sz=32)

GitHub+1



### **D. Zero-CLI owner experience**

The owner must not become the infrastructure operator.

Everything should have a Taskfile-first implementation and a single guided setup path. The owner should be able to:

- Initialize the local environment.
- Start/stop the local stack.
- Run migrations and seed synthetic business data.
- Run all tests and agent evaluations.
- Launch both Miniapps locally.
- Inspect the todo tracker and evidence.
- Prepare Fly/Neon setup and identify exactly which credentials or approvals are missing.

The only unavoidable owner-terminal operations should be explicitly identified, such as granting credentials, approving a production configuration, or authorizing a deployment. These should appear as actionable TODOs with precise instructions—not vague blockers.

Use a file-first tracker similar to Miniapp Studio's existing process, with stable IDs, owners, dependencies, evidence paths, and honest states.

## **4. Additional essentials missing or under-specified**

These are particularly important because the goal is a production-readiness stress test, not just a convincing demonstration.

| Essential                  | What the implementation plan must require                                                   |
| -------------------------- | ------------------------------------------------------------------------------------------- |
| Conversation state machine | Define lifecycle, ownership, versioning, and legal transitions                              |
| Event delivery             | Durable inbox/outbox, deduplication, replay, and dead-letter handling                       |
| Agent concurrency          | Per-conversation serialization or fencing; prevent simultaneous agent turns                 |
| Human takeover             | Immediate generation change/fencing; no stale agent send after takeover                     |
| Agent limits               | Maximum turns, tool calls, time, tokens, spend, and cancellation                            |
| Model abstraction          | Provider-neutral interface, pinned model version, deterministic fake provider               |
| Knowledge governance       | Owner-approved versioned KB, content digests, retrieval provenance                          |
| Tool authorization         | Model proposes; core validates and authorizes every consequential effect                    |
| Booking safety             | Hold/confirm semantics, conflict handling, expiry, idempotency                              |
| Messaging safety           | Consent, opt-out, rate limits, destination verification, duplicate-send prevention          |
| External ambiguity         | `UNKNOWN` outcome and reconciliation rather than blind retry                                |
| Tenant isolation           | Tenant/project-scoped authorization on every read, tool call, and effect                    |
| Observability              | Correlated conversation, agent-run, tool-call, workflow, effect, and receipt IDs            |
| Evaluation                 | Versioned transcript corpus, adversarial suite, regression evaluation, cost/latency metrics |
| Operational recovery       | Restart/resume, stale-work reconciliation, retry budgets, graceful shutdown                 |
| Data governance            | PII minimization, retention, deletion, secret redaction, transcript access controls         |
| Deployment integrity       | Immutable build artifacts, approved config digests, rollback and health checks              |

### **E. Role 2a must be a genuine agent**

The six tools in `role2a.md` are a good starting contract, but the plan must distinguish between tools that read information, propose decisions, and trigger effects.

I recommend this authority model:

- `kb_lookup`, `extract_fields`, `check_availability`: bounded reads/computation.
- `book`, `escalate`, `respond`: requests to Role 2b, which reauthorizes and executes them.

The agent must never receive a direct database connection, CRM credential, calendar credential, or messaging-provider key.

Crucially, the agent must have a durable run record. A conversation is not one model request. It may involve multiple model calls, tool invocations, retries, and interruptions. Each run needs a stable identity, bounded execution policy, traceable steps, and a resumable terminal state.

### **F. The human takeover race is a mandatory architectural test**

Example:

1. Agent is composing a booking response.
2. Owner takes over the conversation.
3. An old agent tool invocation completes late.
4. The system attempts to send the old response.

The core must reject that stale invocation using a generation/fencing check at the moment of effect execution. Checking authorization only when the agent starts is insufficient.

This is one of the best tests of whether the two-role architecture is genuinely production-ready.

### **G. Test the framework, not just Distance**

The implementation plan should make a distinction between two deliverables:

**Distance product acceptance:** the two golden workflows actually work.

**Miniapp Studio framework acceptance:** Studio can independently build, validate, govern, deploy, observe, recover, and update both roles without Distance-specific framework changes.

The second is the more important stress-test result.

Required proof includes:

- Build both Miniapps through the real Studio authoring path.
- Deploy them independently.
- Change an agent policy without changing core code.
- Upgrade the core without changing the agent contract.
- Revoke an agent credential and demonstrate fail-closed behavior.
- Recover an interrupted agent run.
- Reconcile ambiguous external effects.
- Show receipts and decisions in the existing Studio/Distance UI patterns.
- Demonstrate that a second business-process Miniapp can reuse the same runtime primitives without importing Distance-specific code.

## **5. Proposed implementation phases**

I would require the coding agent to plan these phases in this order:

| Phase | Deliverable                     | Proof                                                    |
| ----- | ------------------------------- | -------------------------------------------------------- |
| P0    | Monorepo and example relocation | All existing examples build and test                     |
| P1    | Local development foundation    | One guided setup, Docker PG18, synthetic data            |
| P2    | Distance contracts and core     | Durable conversations, tickets, idempotent effects       |
| P3    | Genuine Role 2a runtime         | Bounded agent loop, six tools, evaluation harness        |
| P4    | Governance and security         | Approved knowledge, manifests, credentials, admission    |
| P5    | Minimal operator UI             | Conversation thread, takeover, three buckets, evidence   |
| P6    | Golden A                        | Full inbound conversation through both roles             |
| P7    | Golden B                        | Durable follow-up and reply handling                     |
| P8    | Fly deployment                  | Independent Role 2a and 2b deployment                    |
| P9    | Neon readiness                  | Branch-based remote integration, migrations and recovery |
| P10   | Framework stress-test report    | Prove Studio reuse, identify genuine framework gaps      |

Do not let local success masquerade as production readiness. Each phase should have separate local, integration, and deployment acceptance evidence.

## **6. A few additional product decisions**

I recommend these defaults:

- **Channels:** start with web chat and inbound webhook; SMS comes after the first golden works.
- **CRM:** generic webhook first, HubSpot second.
- **Calendar:** local deterministic fake initially, provider adapter behind the contract.
- **Model:** hosted model API behind a provider-neutral interface; fake model for deterministic tests.
- **Agent autonomy:** pre-approved low-risk actions execute automatically; ambiguous, exceptional, or high-impact actions require human judgment.
- **UI:** reuse the existing Studio visual system, but do not copy its Studio-specific B0–B5 milestone strip into the Distance operator page.
- **Monorepo:** no nested Go modules unless a demonstrated build or deployment constraint requires one.

One other important point: the Distance application must retain its own domain database and APIs. The common Studio `Item` model is a projection for the operator shell, not a replacement for conversations, tickets, messages, or agent-run state.

## **7. One clarification before the implementation-plan prompt**

There is one meaningful deployment decision:

**When you say Fly Sprites for agents, should the production Role 2a agent itself run inside a persistent Sprite, or should it run as an always-on Fly Machine while Sprites provide isolated execution environments?**

Fly's current published architecture describes Machines as the stable production home for long-running agents and Sprites as isolated, persistent execution environments.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://fly.io\&sz=32)

Fly+2



My recommendation is to investigate both against the actual conversational agent workload before locking the plan. The agent doesn't need arbitrary code execution, so the security boundary and operational cost may differ from a coding agent.

**Everything else is sufficiently specified to proceed with a detailed, evidence-driven implementation plan.**


## prompt

one more requirement, we must exercise Slack integration on Fly Sprites connector because I have already set up Slack in my Fly dashboard, when I say Fly Sprites for agents, the production Role 2a agent itself run inside a persistent Sprite while the UI is on Fly Machine to maintain the security boundary of agents and public-facing UI, got it?


## answer

Got it. This is now a firm architectural requirement, not an open deployment question.

**Deployment topology:**

Public-facing boundary

**Fly Machine — Distance UI**

Server-rendered Go UI · authentication · operator actions

Narrow authenticated service contract

**Fly Machine — Role 2b**

Deterministic core · PostgreSQL · durable workflows · business effects

**Persistent Fly Sprite — Role 2a**

Production AI agent loop · bounded tools · agent state · Slack Sprites connector

Independent execution and security boundaries; no public access to the agent's Sprite or its credentials.

**Additional mandatory requirements:**

1. Role 2a itself runs inside a persistent Fly Sprite in production—not merely as a development sandbox.
2. The public-facing UI runs independently on a Fly Machine.
3. Role 2b runs on a Fly Machine and remains the deterministic authority for business state and consequential effects.
4. Exercise the Slack integration already configured in your Fly dashboard through the Fly Sprites connector. Include a real end-to-end integration test and evidence, not just a configuration check.
5. The public UI must never receive Sprite credentials, Slack connector credentials, or direct agent-runtime access.
6. Local development must reproduce the same logical boundaries using Docker and local adapters.

I'll carry this topology and Slack integration requirement into the consolidated architecture and subsequent coding-agent planning prompt.



## prompt

just to clarify, does role 2b need to reside on Fly Machine or can it reside securely on Sprites? I want to know the rationale but the goal is to preserve security (we regard security seriously), security-first principle

## answer

**Role 2b can securely run inside a Fly Sprite. It does not technically have to be a Fly Machine.** The important distinction is whether it runs in a separate security boundary from Role 2a, and whether its operational requirements match the Sprite runtime.

My recommendation for a security-first production architecture is to put Role 2b on a **dedicated Fly Machine**, while keeping Role 2a inside its own persistent Fly Sprite.

## **1. Security: Sprite versus Machine**

An important fact: Fly Sprites and Fly Machines both use Firecracker microVMs. Both provide hardware-virtualized isolation and their own guest kernels. A Machine is not inherently a stronger isolation boundary than a Sprite.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://flyio-landing.fly.dev\&sz=32)

Fly Docs+1



The meaningful distinction is their operating model:

| Characteristic                  | Fly Sprite                | Fly Machine                    |
| ------------------------------- | ------------------------- | ------------------------------ |
| Hardware isolation              | Firecracker microVM       | Firecracker microVM            |
| Persistent filesystem           | Yes                       | Depends on configured storage  |
| Agent-oriented execution        | Designed for it           | Possible                       |
| Long-running production service | Possible                  | Primary use case               |
| Sleep/wake behavior             | Can sleep and wake        | Configurable Machine lifecycle |
| Mutable workspace               | Natural fit               | Prefer immutable releases      |
| Connector integration           | Native Sprites Connectors | Separate integration required  |

Fly describes Sprites as persistent agent computers and Machines as the long-running service environment.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://www.fly.io\&sz=32)

fly.io+1



## **2. The security boundary I recommend**

Public trust boundary

**Fly Machine — Distance UI**

Authentication, operator interface, public HTTPS

Authenticated API · least privilege

Trusted business authority

**Fly Machine — Role 2b**

Database access · ticket state · durable workflows · booking · CRM · authorization of effects

Narrow, authenticated agent API

Restricted agent trust boundary

**Persistent Fly Sprite — Role 2a**

LLM loop · bounded tools · Slack Connector · no database or CRM credentials

Role 2a and Role 2b must never share a Sprite, filesystem, or unrestricted process environment.

Why this separation?

- Role 2a processes untrusted customer messages and potentially prompt-injected content.
- Role 2b owns authoritative business state and consequential operations.
- A compromised or manipulated agent must not gain direct database access, calendar credentials, CRM credentials, or unrestricted booking authority.
- The public UI must not have direct access to the agent's runtime or its secrets.

The core must independently validate every agent-requested action, including conversation ownership and current human-takeover status.

## **3. What about putting Role 2b in its own Sprite?**

That is a technically viable alternative:

- Sprite A: Role 2a.
- Sprite B: Role 2b.
- Machine C: public-facing UI.

This preserves separate microVM boundaries. But I would only choose it if the workload passes production availability, latency, restart/recovery, networking, and operational tests. Sprites have an agent-oriented lifecycle, including sleep/wake behavior; that may be undesirable for the authoritative service.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://www.fly.io\&sz=32)

fly.io+1



## **4. Additional security requirements**

Regardless of placement:

1. Separate Fly apps and trust identities for UI and core. Avoid sharing application secrets across services. Fly app secrets are available to every Machine in that app.&#x20;

   [image](https://www.google.com/s2/favicons?domain=https://flyio-landing.fly.dev\&sz=32)

   Fly Docs+1

2. Put Role 2b behind private networking. Do not expose its administrative or database-facing APIs publicly. Custom private networks can isolate applications from other apps.&#x20;

   [image](https://www.google.com/s2/favicons?domain=https://flyio-landing.fly.dev\&sz=32)

   Fly Docs

3. Configure Role 2a Sprite egress restrictions externally. Sprite networking is permissive by default; an explicit allowlist is necessary.&#x20;

   [image](https://www.google.com/s2/favicons?domain=https://fly.io\&sz=32)

   Fly

4. Use Fly Sprites Connectors for Slack and model-provider credentials. Connector credentials stay outside the Sprite, with access granted by Sprite identity and restricted connector paths.&#x20;

   [image](https://www.google.com/s2/favicons?domain=https://fly.io\&sz=32)

   Fly

5. Make human takeover a hard fencing boundary: an agent action created before takeover must be rejected if it attempts execution afterward.

**My final recommendation:** Role 2a = persistent Fly Sprite; Role 2b = private Fly Machine; UI = separate public Fly Machine.

This is not because Sprites are insecure. It is because I want the untrusted, model-driven decision environment separated from the deterministic service that owns customer data and business authority. That is the security boundary worth protecting.


## prompt

can we combine role 2b and UI to just one Fly Machine for demo purposes only and note that the ideal deployment is separate Fly Machines for both?


## answer

Yes. I recommend this for the demo. We can combine **Role 2b and the UI into one Fly Machine**, while keeping **Role 2a in its own persistent Fly Sprite**.

This is a demo deployment optimization, not a change to the architecture.

## **Demo topology**

Separate security boundary

**Fly Sprite — Role 2a**

Persistent AI agent · Slack Connector · bounded tools

Authenticated internal API

Single Fly Machine — Demo only

**Role 2b**

Core API, PostgreSQL access, workflows, business authority

**Distance UI**

Public HTTP, authentication, operator interface

Separate processes, least-privilege identities, internal-only core listener.

## **Ideal production topology**

**Fly Machine A — Public UI**

**Fly Machine B — Private Role 2b Core**

**Persistent Fly Sprite — Role 2a Agent**

Three independently isolated deployment units, with narrowly authorized communication.

## **Mandatory safeguards even for the demo**

- Keep Role 2b and UI as separate processes and privilege identities.
- Core listens only on loopback or an appropriately restricted internal socket.
- UI receives no database, CRM, calendar, or Slack credentials.
- Authenticate and authorize internal requests even on loopback.
- Preserve the same API contracts as the future separate-Machine deployment.
- Do not make the combined deployment the production default.

**Important:** A single Fly Machine does not provide the same network and host-level isolation as separate Machines. This trade-off is acceptable for a controlled demo, but must be documented.

I'll treat this as a locked requirement: **combined UI + Role 2b for the demo; separate UI and Role 2b Fly Machines for production; Role 2a always remains in its own persistent Fly Sprite.**


## prompt

so how exactly does **combined UI + Role 2b in Fly Machine talk to agent in Sprite, 2-way communication?**

## answer

**Yes. We can have genuine two-way communication between the combined UI + Role 2b Fly Machine and the persistent Role 2a Sprite, using Fly's private networking—not a public HTTP endpoint.**

There is an important recent development: Fly announced **Sprites Fly6PN on November 18, 2026**. It connects a Sprite to the organization's Fly 6PN network. Fly Machines can then resolve the Sprite using:

```
<sprite_name>._peer.internal
```

The Sprite can also reach Fly Machine services using their `.internal` addresses.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://fly.io\&sz=32)

Fly.io Changelog+1



## **1. Actual two-way network path**

**Fly Machine — Distance UI + Role 2b**

Public UI · deterministic core · PostgreSQL access · durable workflows

Private listener: distance-core.internal:8080

Machine → Sprite

HTTP API / agent-turn requests

Private 6PN / WireGuard

Sprite → Machine

Tool requests · results · completion · events

**Persistent Fly Sprite — Role 2a**

Agent loop · conversation reasoning · bounded tools · Slack connector

Private listener: sprite-agent:8081

The Sprite is registered as a WireGuard peer. The published Fly6PN setup uses a WireGuard tunnel and split DNS. The documented Machine-to-Sprite address is `sprite-<name>._peer.internal`. The Sprite must be awake when the Machine connects.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://github.com\&sz=32)

GitHub+1



## **2. What the two directions actually do**

**A. Role 2b calls Role 2a**

A customer message arrives through the public UI or channel webhook.

1. Role 2b authenticates and stores the inbound message.
2. It creates a durable agent-turn request.
3. It calls the Sprite's private agent endpoint.
4. Role 2a retrieves approved knowledge and runs its bounded reasoning loop.
5. Role 2a returns a proposed response, extracted fields, and proposed tool calls.

**B. Role 2a calls Role 2b**

During the agent loop, Role 2a may need to use `check_availability`, `book`, `escalate`, or `respond`.

It calls Role 2b's private tool API. Role 2b checks authorization, conversation ownership, current policy, idempotency, and human-takeover generation before executing anything. It returns the tool result to the Sprite.

This can happen multiple times during one agent turn. It is genuinely bidirectional interaction, not just a one-way request followed by a final answer.

## **3. My preferred implementation: one outbound bidirectional stream**

For a security-first design, I would actually improve on the two-listener design above.

**Let the Sprite initiate the connection to Role 2b, then maintain a bidirectional gRPC stream over that connection.**

That means the Sprite does not need an inbound agent API exposed to the Machine.

**Fly Machine — UI + Role 2b**

Public UI listener: `:8080`

Private agent-control listener: `fly-local-6pn:9082`

One persistent mTLS connection

Bidirectional gRPC stream

Role 2b ⇄ Role 2a

**Persistent Fly Sprite — Role 2a**

Outbound connection to `distance-demo.internal:9082`

Fly Machines can listen on their private 6PN address by binding to `fly-local-6pn`. The Sprite's Fly6PN integration provides the private DNS and WireGuard connectivity required to reach that address.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://flyio-landing.fly.dev\&sz=32)

Fly Docs+1



Here's the actual protocol:

| Direction | Message                        |
| --------- | ------------------------------ |
| 2b → 2a   | `StartAgentTurn`               |
| 2a → 2b   | `ToolCall`                     |
| 2b → 2a   | `ToolResult`                   |
| 2a → 2b   | `Progress`                     |
| 2a → 2b   | `TurnCompleted` / `TurnFailed` |
| 2b → 2a   | `CancelTurn`                   |

This allows the agent to call multiple tools during one turn without creating a new network connection for each operation.

### **Example conversation**

A customer asks: "Can you replace my water heater tomorrow?"

1. UI receives the conversation.
2. Role 2b persists it and queues an agent turn.
3. Role 2b sends `StartAgentTurn` down the stream.
4. Role 2a calls its model and requests `kb_lookup`.
5. Role 2b returns approved knowledge.
6. Role 2a requests `check_availability`.
7. Role 2b returns available slots.
8. Role 2a proposes a booking.
9. Role 2b checks authorization, availability, idempotency and human-override state before booking.
10. Role 2a receives the result and formulates its final response.
11. Role 2b records the response, conversation events and receipts. The UI displays the result.

Role 2a never receives direct database, calendar, CRM or customer-messaging credentials.

## **4. Three security requirements I would make non-negotiable**

**First: business authority stays in Role 2b.**

The agent proposes actions. Role 2b authorizes and executes them. Human takeover increments a conversation generation/fencing value, so a stale agent request cannot send a message or complete a booking after takeover.

**Second: private networking is not sufficient authentication.**

Fly 6PN uses WireGuard, but the default organizational network allows communication between apps in that network. We must independently enforce application identity, mTLS, endpoint authorization, tenant scope, and request-level idempotency. Consider a dedicated Fly organization for this deployment unless we can verify suitable custom-network isolation for the Sprite peer.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://flyio-landing.fly.dev\&sz=32)

Fly Docs+1



**Third: handle Sprite sleeping and recovery.**

Persistent storage does not mean continuously running compute. Sprites can sleep when idle. An open TCP connection keeps a Sprite active, so the gRPC stream provides a simple always-connected demo arrangement, with corresponding compute cost. For production, define an explicit wake/reconnect policy and durable queue; never lose work because the Sprite sleeps or restarts.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://fly.io\&sz=32)

Linux computers for agents+1



## **5. Slack is a separate connection**

Your Slack Connector is not the communication channel between Role 2a and Role 2b.

It is a separate path:

**Role 2a Sprite**

**Fly Sprites Connector Gateway**

**Slack Workspace**

The gateway attaches the Slack credential; the raw credential does not enter the Sprite.

Use the Slack Bot connector, turn off "Allow all Sprites", and grant access only to the Distance agent Sprite using its name prefix or labels. Fly documents these controls and the bot's permission limitations.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://fly.io\&sz=32)

Fly+1



A real acceptance test should have the agent send an escalation notification to a designated Slack channel and record the resulting message reference in Role 2b.

## **6. One implementation caveat**

Sprites Fly6PN is newly introduced. Its published setup uses a community-maintained WireGuard installer linked from Fly's November 18 announcement. I would require a source review, pinned revision, restricted WireGuard token, and real connectivity/security test before treating it as a production dependency. Do not blindly execute an unpinned `curl | bash` installer.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://fly.io\&sz=32)

Fly.io Changelog+2



**My architectural decision:**

- Role 2a: persistent Fly Sprite.
- Role 2b: combined with the UI in one Fly Machine for the demo.
- Role 2b and UI: separate Fly Machines in the ideal production topology.
- Sprite initiates one authenticated bidirectional private stream to Role 2b.
- Role 2b remains the sole authority over business state and effects.
- Slack is accessed independently through Fly Sprites Connectors.

This gives us two genuinely independent runtimes while keeping the agent's network exposure narrow.


## prompt

do adversarial review of our plan above and double check if we miss important structural blockers that need to be considered before giving prompt to coding agent to write the implementation plan later


## answer

# **Adversarial architecture review — Distance Miniapps**

Conditional approval — resolve design risks before implementation planning

The overall direction is sound: one monorepo, independently deployable Role 2a and 2b Miniapps, a minimal operator UI, and the real Miniapp Studio authoring/deployment path. It is a meaningful framework stress test.

However, I found several important issues. **One requires correcting my earlier networking recommendation.** I would not give the coding agent a prompt that freezes the previous persistent-gRPC-stream design.

## **1. Important findings**

### **F1. Persistent gRPC stream conflicts with Sprite sleep behavior**

Must correct

I previously recommended maintaining one persistent bidirectional gRPC stream between Role 2a and Role 2b. That is not the right default for this architecture.

Fly documents that an open TCP connection resets a Sprite's idle timer. A permanently open gRPC connection would therefore keep the Sprite awake and billable, undermining its event-driven sleep/wake model. Conversely, an incoming request to a Sprite URL can wake it automatically.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://fly.io\&sz=32)

Linux computers for agents+1



**Better architecture: durable asynchronous dispatch.**

1. Role 2b persists the conversation event and agent-run request.
2. It wakes Role 2a through an authenticated request.
3. Role 2a acknowledges the run and executes its bounded agent loop.
4. Tool requests go back to Role 2b through authenticated APIs.
5. Role 2a sends progress and completion callbacks.
6. Role 2b persists results and reconciles unfinished runs.

This gives logical two-way communication without requiring a permanently open connection.

If the requirement is that the agent must remain continuously awake, that needs an explicit operating-cost and availability decision. Fly itself distinguishes always-on Machine workloads from event-driven Sprite workloads.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://www.fly.io\&sz=32)

Learn+1



### **F2. Fly6PN is a significant security boundary decision**

Must investigate before selecting

The official Fly announcement links to the third-party `symkat/sprites-fly6pn` installer. Its README says it registers the Sprite as a WireGuard peer in the Fly organization and enables access to `.internal`, Flycast, and Managed Postgres services. The default setup is therefore broader than simply connecting one Sprite to one Core service.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://fly.io\&sz=32)

Fly.io Changelog+1



Fly supports custom private networks to isolate applications and code. The installer also exposes a `FLY_NETWORK` setting.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://flyio-landing.fly.dev\&sz=32)

Fly Docs+1



Required safeguards:

- Never join the Sprite to the organization's default 6PN without an explicit security decision.
- Evaluate a dedicated custom 6PN containing only the required Distance resources.
- Pin and inspect the installer revision; do not execute an unpinned remote `curl | bash`.
- Use a narrowly scoped Fly Connector for the short-lived WireGuard token, not a raw organization credential in the Sprite.
- Prove which services the Sprite can actually reach, including negative connectivity tests.
- Establish token revocation, peer removal, rotation, and recovery procedures.

Also compare the private Sprite HTTPS URL/wake mechanism with Fly6PN. Do not assume Fly6PN is necessary until the least-privilege connectivity test proves it.

### **F3. Slack Connector is not automatically an inbound event system**

The Fly Slack Bot Connector lets an authorized Sprite interact with Slack using a credential held by Fly's gateway. Access is controlled by Sprite identity and connector permissions; Fly recommends disabling access for all Sprites and granting it selectively. The bot's permissions and channel membership determine what it can do.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://fly.io\&sz=32)

Fly+1



But the published connector description does not establish that it provides inbound Slack Events API delivery or Socket Mode.

My recommendation:

- Use the existing Slack Bot Connector from the designated Role 2a Sprite.
- Initially prove a real outbound escalation notification to one approved channel.
- Restrict connector access to the exact Sprite and required API methods.
- Record the Slack message reference and delivery outcome in Role 2b.
- Require Core authorization for consequential notifications, with fixed destination policy, idempotency, and content limits.

Do not assume the connector alone provides a complete inbound Slack channel.

### **F4. Sprite persistence must not become business-state persistence**

Fly Sprites preserve their filesystem across sleep and can checkpoint and restore the entire writable filesystem. Restoring a checkpoint rewinds filesystem contents; it does not resume a process halfway through an operation.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://fly.io\&sz=32)

Linux computers for agents+1



Therefore:

- Postgres owned by Role 2b must remain the authoritative record.
- Conversation history, agent-run status, tool-call outcomes, workflow state, idempotency keys, and receipts must be durable outside the Sprite.
- The Sprite filesystem holds runtime dependencies and non-authoritative working data.
- An interrupted agent run must be recoverable from Core.
- Every agent turn needs a run ID, lease, generation/fencing value, deadline, and terminal outcome.
- Duplicate dispatch and callback delivery must converge safely.

Without this, a persistent Sprite can create the illusion of durable agent execution while the actual business operation is lost or repeated.

### **F5. Role 2a needs explicit governance authorization**

The original Miniapp Studio sprint plan explicitly deferred embedded Role 2a. `role2a.md` explains that it conflicts with frozen runtime/governance boundaries and that credential custody, audit, and admission foundations matter.&#x20;

role2a.md



Your new direction supersedes the old product deferral, but the implementation plan must not silently override frozen contracts.

Require a precise architecture/roadmap amendment proposal identifying:

- Which frozen clauses need amendment.
- Which existing Studio authorities govern the embedded loop.
- What the agent is permitted to do at runtime.
- How admission validates the agent's manifest and declared tool set.
- Which existing K1–K8/class A–D primitives can be reused.

No new Studio MCP surface or parallel authority system should be introduced merely to accommodate Distance.

## **2. Other significant gaps**

| Area                 | Adversarial concern                                                                                     | Required treatment                                                                                        |
| -------------------- | ------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------- |
| Multi-tenancy        | One Sprite shared across unrelated tenants can create context, filesystem, and connector-access leakage | Define per-tenant/per-trust-domain Sprite isolation. One dedicated Sprite for the demo                    |
| Agent tool authority | LLM-generated tool calls are untrusted proposals                                                        | Core reauthorizes every operation, not just the initial agent run                                         |
| Human takeover       | An in-flight agent response can arrive after takeover                                                   | Atomic generation fencing at the moment an external effect is committed                                   |
| Model safety         | Six tools alone do not make an agent safe                                                               | Bound steps, time, token cost, tool calls, input sizes, and provider retries                              |
| Provider ambiguity   | Slack, booking, or CRM may succeed while the response is lost                                           | `UNKNOWN` state and reconciliation; never blindly retry an irreversible effect                            |
| Agent availability   | Sprite may sleep, restart, or become unavailable                                                        | Durable Core queue, wake/retry policy, dead-letter handling and human fallback                            |
| UI security          | Demo puts UI and Core in one Machine                                                                    | Separate processes/listeners and credentials; synthetic data only. No claim of Machine-level isolation    |
| Deployment           | Sprite is persistent and mutable                                                                        | Versioned agent artifacts, controlled updates, health checks, checkpoint/rollback and tested recovery     |
| UI reuse             | Studio UI currently reads Studio-specific data                                                          | Reuse its visual language and patterns, not its database coupling or Studio-specific Reader               |
| Local parity         | Fly Connectors cannot simply be assumed to exist locally                                                | Define local provider/Slack fakes behind the same contracts, then run real Fly connector acceptance tests |

## **3. Recommended deployment design**

Demo

**Fly Machine — Distance UI + Role 2b**

Public server-rendered UI, internal Core API, business authority, PostgreSQL access and durable workflows.

Authenticated asynchronous requests, tool calls and callbacks

Separate security boundary

**Persistent Fly Sprite — Role 2a**

Agent loop, bounded tools, model Connector, Slack Bot Connector, isolated filesystem.

Sleeps when idle; wakes for durable work. No permanent gRPC connection by default.

Ideal production topology

**Three independently deployed units**

Public UI Machine · Private Core Machine · Persistent agent Sprite.

The demo must preserve the same API contracts and role boundaries as production. Combining UI and Core reduces infrastructure, not the need for authorization. A shared Machine is a shared host-level security boundary.

## **4. UI and local-first requirements**

I inspected the actual [miniapp-studio-ui repository](https://github.com/PithomLabs/miniapp-studio-ui?utm_source=chatgpt.com).

Its useful patterns are a Go server-rendered interface, zero JavaScript, narrow layout, a Reader abstraction, inline evidence, native HTML interactions, and narrowly authorized mutation routes.

Reuse those patterns for Distance, with these boundaries:

- Customer conversation/thread and human takeover.
- Agent activity and tool-call evidence.
- Needs you / Running quietly / Done today.
- No full contact-center dashboard.
- UI reads Core APIs, not its private database tables.

For `/home/chaschel/Documents/go/miniapps`:

- One root module: `github.com/PithomLabs/miniapps`.
- All examples live in the monorepo.
- Both Distance Miniapps build and deploy independently.
- Docker PostgreSQL 18 is the local default.
- Neon is a remote PostgreSQL environment using the same migrations and application contracts.
- Taskfile-first, zero-CLI owner setup.
- File-first todo tracker with stable IDs, dependencies, owners, and evidence.
- Local fake model and Slack adapters; real provider and Fly Connector tests are separately identified.

## **5. What the implementation plan must prove**

I would require these acceptance gates:

1. Relocate the existing examples without breaking their builds/tests.
2. Run both Distance roles locally using Docker and deterministic providers.
3. Build and deploy both independently through the real Miniapp Studio path.
4. Run a genuine multi-step Role 2a conversation.
5. Prove Core rejects unauthorized agent tool calls.
6. Prove human takeover defeats an in-flight agent operation.
7. Prove recovery after Sprite sleep, restart, and interrupted execution.
8. Prove no duplicate booking or message after retries.
9. Send a real Slack Bot notification through the Fly Sprites Connector and retain its evidence.
10. Demonstrate agent credential isolation and negative network-access tests.
11. Complete the second outbound/reply golden workflow.
12. Demonstrate that the framework changes are reusable, not Distance-specific.

## **6. Final verdict**

**The product architecture is viable, but the current plan needs five design matters resolved before implementation planning is frozen:**

1. Replace the always-open gRPC proposal with a durable wake-and-callback communication model.
2. Prove the least-privilege Sprite-to-Core networking mechanism, especially before adopting Fly6PN.
3. Define precisely what the Slack integration exercises.
4. Define Sprite tenancy, sleep/recovery, and authoritative state ownership.
5. Identify the required Miniapp Studio contract/roadmap amendment for Role 2a.

The rest can be handled as implementation-plan work packages, not additional architecture projects.

**One clarification:** For Slack, is the MVP intended to exercise only outbound agent notifications (for example, escalation alerts), or must the agent also receive inbound Slack messages and respond to them? That decision affects whether we need a separate persistent event-ingress component and changes the Sprite's runtime behavior.

I would not give the coding agent the implementation-plan prompt until these decisions are reflected in the plan's assumptions and acceptance criteria.


## prompt

must the agent also receive inbound Slack messages and respond to them? - yes, remember the overarching goal is to use the Miniapp Studio software development lifecycle itself from zero CLI, todo tracker and everything as prime example on how to code a miniapp using the Studio framework

## answer

Understood. This is now a core acceptance requirement, not an optional integration.

And I understand the larger objective: **we are demonstrating how to build a real Miniapp using the entire Miniapp Studio software development lifecycle, from zero CLI setup through deployment and operation.** Distance is the flagship worked example of that process.

## **1. Slack becomes a genuine two-way channel**

One important technical distinction from my research: Fly Sprites Connectors provide outbound API access, with Fly injecting the credential. The documented connector is not itself a general inbound Slack Events webhook receiver.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://docs.fly.io\&sz=32)

Fly.io+1



The architecture should therefore be:

**Slack workspace**

Customer or operator sends a DM or mentions the Distance bot.

Slack Events API

**Public ingress — demo UI + Core Machine**

Verify signature, validate event, deduplicate, persist and enqueue.

Durable agent-run dispatch / Sprite wake

**Persistent Fly Sprite — Role 2a**

Agent processes the Slack conversation using its bounded tools.

Core-authorized tool calls and results

**Fly Slack Bot Connector**

Trusted delivery adapter sends the response to the correct Slack thread.

**Slack workspace**

Agent response appears in the original conversation.

Slack requires signed-request verification and recommends acknowledging events quickly, within three seconds, then processing them asynchronously with a queue.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://docs.slack.dev\&sz=32)

Slack Developer Docs+1



## **2. Mandatory Slack acceptance tests**

The implementation plan must require:

1. Direct message to the Distance bot → agent responds.
2. `@Distance` mention in an authorized channel → agent responds in the correct thread.
3. Follow-up message → agent retains conversation context.
4. Agent requests a business action → Role 2b authorizes it.
5. Human takeover → stale agent responses are rejected.
6. Duplicate Slack event delivery → no duplicate response or business action.
7. Unauthorized workspace/user/channel → refused.
8. Slack Connector unavailable → event remains durable and recoverable.
9. Actual Fly Connector credential use → no raw Slack token enters the Sprite.
10. Slack response, conversation event, agent run and Core receipt are traceably correlated.

The initial integration should support DMs and explicit mentions, not unrestricted reading of all channel history.

## **3. The Miniapp Studio lifecycle itself is the demonstration**

This is the bigger requirement I am locking in:

| Lifecycle stage | Required demonstration                                                 |
| --------------- | ---------------------------------------------------------------------- |
| Zero-CLI setup  | Initialize the monorepo and local environment through one guided setup |
| Tracker         | File-first tasks, dependencies, ownership and evidence                 |
| Authoring       | Use Studio's actual Role 1 authoring workflow                          |
| Planning        | Generate, review and approve Miniapp implementation plans              |
| Development     | Build Role 2a and Role 2b through the governed workflow                |
| Validation      | Tests, security admission, agent evaluations and policy checks         |
| Integration     | Slack, Docker PostgreSQL and local provider adapters                   |
| Deployment      | Deploy Role 2a Sprite and Role 2b/UI Machine                           |
| Operations      | Health, retries, recovery, logs and audit receipts                     |
| Evidence        | Reproducible acceptance bundles and honest completion status           |

No manual shortcut that bypasses Studio's authoring, approval, admission, or deployment process should count as proof that the framework works.

## **4. Two additional requirements**

**Slack connector isolation:** inspect your existing connector's actual permissions and access policy. Grant access only to the intended Distance agent Sprite. The model must not receive an unrestricted Slack API tool; sending messages must follow Core authorization.

**Inbound ingress separation:** for production, keep Slack's public webhook receiver at the public edge and forward authenticated events to the private Core. For the combined demo Machine, the ingress may be hosted alongside the UI and Core, but the same validation and durable-event contract must apply.

**My consolidated architectural position is now:**

- One Go monorepo: `github.com/PithomLabs/miniapps`.
- Role 2a: persistent Fly Sprite.
- Role 2b + UI: one Fly Machine for the demo; separate Machines in production.
- Docker PostgreSQL 18 locally; Neon-ready remotely.
- Real two-way Slack conversation using inbound event delivery and the existing Fly Sprites Slack Connector.
- Zero-CLI owner experience, Taskfile-first, file-first tracker.
- The actual Miniapp Studio lifecycle is the primary framework acceptance test.

I would now consider the product direction sufficiently established to prepare the coding-agent prompt for a **comprehensive, repository-grounded implementation plan only**, with no implementation authorization.