# AGENTS.md — Definitive AI-agent operating and architecture reference

**Repository:** `PithomLabs/miniapps`  
**Applies to:** All AI coding agents, human contributors, reviewers, and automation operating in this repository  
**Canonical Distance application root:** `distance/`  
**Distance role-placement ruling:** R-0, owner-approved option (a): retain `distance/`  
**Architecture baseline reviewed:** `7f9e8a1` (historical audit baseline; always verify the task's actual required commit)  
**Companion (required for Distance work):** [AGENTS_ROLE_BOUNDARIES.md](AGENTS_ROLE_BOUNDARIES.md) — the deep role-governance reference; hierarchy in §5

> **Mandatory instruction:** Read this entire file before planning or making any repository change. For Distance work, this file is the definitive repository-level authority for role boundaries, implementation placement, and agent operating procedure. Every task plan, implementation report, and pull request must classify production changes by responsibility. Do not treat a task prompt, branch name, directory name, prior PR, scaffolding README, or implementation convenience as permission to violate these rules.

This file is the single consolidated operating reference for the repository. It combines repository workflow, Miniapp Studio integration, engineering controls, and the Distance Role 1/2a/2b separation. It is not a feature specification and does not independently authorize implementation, a phase GO, a merge, a release, a credential grant, or a live/cloud operation. Approved plans, cards, owner decisions, ADRs, phase gates, and provider-specific authorization remain binding.

---

## 1. Repository purpose and control-plane boundary

This repository contains deployable Miniapps, their example applications, plans, work-unit cards, tracking, and evidence.

Miniapp Studio is a separate repository and is the software-creation control plane. Studio owns Miniapp authoring and governance: intent/specification workflow, plan and artifact approval, admission, registration, deployment lifecycle, Connector grants and revocation, and Studio-side provenance/evidence. This repository owns the Miniapp applications and their business-domain entities, rules, records, runtime code, and example implementations.

Never invert that boundary:

- Do not reimplement Miniapp Studio's authoring, approval, admission, deployment, or credential-governance authority inside a Miniapp.
- Do not move a Miniapp's live business records, business rules, or consequential business-effect authority into Studio's control plane.
- Do not import private Studio implementation packages to bypass public boundaries.
- If a required Studio capability is absent, propose the smallest supported public SDK/API/contract export. Do not copy or fork private Studio authority code.

The repository includes independent examples such as `golden-summarizer`, the `mom_n_pop` lane, the `mom-n-pop` host, and Distance. These examples are not automatically Role 2a or Role 2b components. Keep each example's own domain and module boundaries intact.

A change normally flows through:

**approved phase/plan → work-unit cards → implementation via Taskfile tasks → tests and evidence → tracker update → pull request → CI and review → owner-approved merge → deliberate Studio pin advance when applicable.**

Agents may perform engineering work within an explicitly authorized scope. The owner retains decisions over scope changes, credentials, approvals, merges, releases, and live/cloud operations.

---

## 2. Mandatory repository operating workflow

### 2.1 Taskfile-first operator surface

- `task --list` is the complete supported operator surface. Inspect it before inventing or invoking operational commands.
- The root `Taskfile.yml` includes per-area Taskfiles such as `test`, `evidence`, `mompop`, `dev`, and `db`; later approved phases may add `slack`, `fly`, or `neon` tasks.
- Scripts contain reusable logic under `scripts/` (`ci/`, `dev/`, `mompop/`, `runtime/`); Taskfiles orchestrate those scripts.
- Do not create ad hoc shell procedures for repeatable work. Add a repository-owned script and a Taskfile target first, subject to the relevant authorization and review.
- Follow the repository's declared Go toolchain (CI currently specifies Go 1.27), formatting, vetting, unit, race, and integration-test conventions.

### 2.2 Local and live tiers

Tasks must clearly declare whether they are:

- **Local:** default, hermetic or controlled local development/test operation, using disposable Docker PostgreSQL 18 where a database is needed.
- **Live:** owner-gated operation involving real Fly, Neon, Slack, model spend, external providers, production data, or other cloud resources. Live tasks must refuse to proceed without the documented authorization handshake.

CI proves local behavior only. CI must not make live Neon/Fly/Slack calls, incur model spend, or mutate production resources.

Database integration legs use the repository's disposable PostgreSQL 18 harness (currently `scripts/runtime/test-db.sh`): use the pinned image, random loopback port, test-specific credentials, and guaranteed container cleanup. Never point destructive tests at a production or owner data branch.

The Distance schema tool is `dbctl` under `distance/db/cmd/dbctl`, with the operator surface exposed through the approved Taskfile tasks. Its DSN is resolved from `DISTANCE_DATABASE_URL` or the approved local `.dev/dsn` mechanism. DSN bytes, credentials, and secret-bearing connection strings must never be printed or copied into evidence.

### 2.3 Zero-CLI and secret handling

- The owner's ordinary operation is `task <name>`, not hand-assembled shell commands. Provide guided Taskfile entry points for repeatable setup, checks, tests, tracking, evidence, and deployment preparation.
- Do not ask the owner to run ordinary investigation or development commands that an agent can execute through the repository's supported task surface.
- Owner actions are reserved for genuinely owner-controlled credentials, approvals, spend, merges, releases, and deployment authorization. Present those as a precise, bounded human-action request.
- Never put credentials in task arguments, source code, prompts, chat, logs, reports, test snapshots, or unredacted evidence.
- Use approved secret-input/bind mechanisms. Secret files must have restrictive permissions (0600 where applicable). Do not echo DSNs or raw provider responses containing secrets.
- Secret-shaped additions must pass the repository's secret policy. Synthetic test values must be clearly identified and allowlisted through review; they must never be confused with real credentials.

### 2.4 Evidence and tracker are mandatory

- Use one work-unit file per card: `plans/cards/D-<phase>-<nn>.md` with the schema defined in `plans/cards/README.md` (ID, Phase, Title, Owner, State, Depends-On, Evidence, Labels).
- Valid states are `todo`, `doing`, `blocked`, `review`, and `done`.
- Label each acceptance criterion honestly: `PASS`, `FAIL`, `UNPROVEN`, `NOT-RUN`, or `OWNER-ACTION`. Never substitute an unqualified "done" for evidence.
- `plans/tracker.md` is a derived rollup, not an independently hand-edited source of card state. Update the relevant card and regenerate/update the tracker through its supported process.
- A completed card must link evidence under `plans/evidence/<card-id>/`. Evidence records should identify exact commit/SHA, command or task, exit status, pass/fail/skip counts, and artifact paths.
- `task evidence:collect` and the tracker/structure guards must pass. A timeout, skip, unrun test, unavailable provider, or inaccessible environment is `UNPROVEN`/`NOT-RUN`, not `PASS`.
- Historical evidence is append-only. Do not rewrite old evidence to make a later result appear to have been true at an earlier baseline.

### 2.5 CI and review gates

The repository's GitHub Actions workflow currently includes build, guard, unit, policy, and evidence jobs. Follow the current workflow and Taskfile entry points rather than assuming this list never changes.

Typical gates cover:

- build and module/structure validation;
- allowlisted nested modules and dependency policy;
- path-pin-only replacements and third-party mirror drift;
- no private Studio imports;
- DSN and spec guards;
- Taskfile wiring;
- unit and race tests;
- evidence/tracker integrity and secret scanning;
- SHA-bound artifact upload.

Humans and agents should run the same appropriate local gates through Taskfile. Hosted/live legs remain owner-authorized operations with versioned evidence, not ordinary CI jobs.

---

## 3. How Miniapp Studio consumes this repository

- Studio pins an exact repository commit in its `.miniapps-pin` file using the documented keys (`repo`, `sha`, `date`, `source`). The SHA must be a full 40-character commit hash.
- `task dev:miniapps:sync` synchronizes a pin into a content-addressed cache such as `~/.cache/miniapp-studio/miniapps@<sha>`. The cache is verified before use (pinned HEAD, canonical origin, clean tree).
- Studio test legs resolve `MINIAPPS_DIR` according to the configured rules: an explicit environment value may take precedence, otherwise the verified cache is used, otherwise the test honestly skips. Tests do not fetch code implicitly.
- Golden FullLoop and sandbox validation execute inside Miniapp trees with `GOPROXY=off`. Allowlisted nested modules must therefore be self-contained for offline validation.
- Cross-repository calls use `task --dir` against the pinned checkout, such as Studio invoking an approved `mompop:*` task.
- Pin advances are deliberate owner-reviewed changes with verification evidence and must refer to already reviewed/merged commits. Follow Studio's `docs/miniapps-pin.md` procedure. Never advance a pin merely because a local working tree contains newer code.

---

## 4. Module and dependency boundaries

These are hard rules:

- The canonical Go module is `github.com/PithomLabs/miniapps` at the repository root.
- Nested modules are allowed only when listed in `scripts/ci/nested-modules-allowlist.txt` and when they are approved deployable/example trees that are self-contained for offline sandbox validation. Any other nested module requires explicit approval and the required CI/structure updates.
- Studio dependencies must use pinned versions. The sole permitted local `replace` form is an approved `./third_party/` path pin inside an allowlisted module, with byte-identical upstream proof from `vendor-drift.sh`. The required version is single-sourced from the module's own `require` declaration. Never float a dependency or hand-fork an upstream mirror.
- Never import `miniapp-studio/internal/*` or `miniapp-studio-ui/internal/*`.
- Studio control-plane functions must be reached through supported public HTTP/MCP/wire/SDK contracts, never private package imports.
- Kernel authority must not be copied or reimplemented in this repository. If required functionality is not publicly available, propose the smallest export needed from Studio.
- Distance role code must follow the role-specific dependency direction in §9. Shared contracts are the explicitly designated cross-role interface, not a license for shared mutable implementation.

---

## 5. Governing roles and separation of concerns

Distance has two distinct runtime roles governed by Miniapp Studio as Role 1. They are separate by responsibility and authority, not by intelligence, team, branch, process, or host.

> **Role 2a thinks, interprets, and proposes. Role 2b owns durable truth, authorizes, and executes. Role 1 governs the creation and deployment of both.**

A coding agent working in this repository is a development instrument. It is not Distance Role 2a, does not become Role 2a by using an LLM, and does not become Role 2b by editing Core code. Distance Role 2a is the deployed product's bounded business conversational agent—not Studio's coding agent or a general-purpose coding-agent harness.

The full ownership rules, file-placement map, and review protocol live in the required companion [AGENTS_ROLE_BOUNDARIES.md](AGENTS_ROLE_BOUNDARIES.md). Hierarchy: this file is the entry point and operating procedure; the boundaries document is the authoritative role-governance reference. On any conflict between the two, the boundaries document governs for role separation, and the conflict must be reported to the owner — never silently reinterpreted.

A shared process host, machine, container, Sprite, network, or repository does not merge authority. A directory label does not determine responsibility. Classify code by what it does, what data it owns, which credentials/capabilities it holds, and which decisions it can make.

### 5.1 Role 1 — Miniapp Studio governance plane

Role 1 owns the software-authoring and governance lifecycle for Miniapps, including:

- capturing and governing Miniapp intent, specifications, plans, and approved artifacts;
- plan/spec/manifest approval and admission;
- registration and deployment lifecycle;
- Connector grants, identity, scope, revocation, and governance;
- deployment/runtime configuration governance;
- artifact/configuration digests, approvals, provenance, and lifecycle evidence;
- owner-facing gates for releases, credentials, spend, and deployment authorization.

Role 1 does **not** own Distance's live contacts, conversations, messages, tickets, bookings, provider effects, or runtime business truth. It is not a second Distance business-policy engine. It must not be used to bypass Role 2b.

Studio governs the software and its deployment. Role 2b governs Distance business truth and runtime effects. Role 2a performs bounded conversational work inside the authority boundary enforced by Role 2b.

### 5.2 Role 2a — bounded conversational-agent runtime

Role 2a is a real bounded runtime loop that is part of the deployed Distance product. It is not a single LLM request, an intake form with an LLM wrapper, a deterministic workflow disguised as an agent, or an unrestricted shell/coding agent.

For each turn, Role 2a:

1. receives a durable run request and scoped context from Role 2b;
2. loads the exact approved knowledge-pack and responder-policy versions/digests identified for that run;
3. invokes the configured model through an approved provider Connector;
4. selects only from its declared tools and operates within the scope and run budget supplied to it;
5. interprets tool results and continues the bounded loop where useful;
6. produces a customer response and structured qualification, ticket, booking, or other action **proposal** allowed by the approved contract;
7. reports progress, tool calls, completion/failure information, and usage to Role 2b.

Role 2a owns language understanding, conversational flow, retrieval over approved business knowledge, extraction, qualification, and proposing useful next actions. It may make bounded conversational decisions. It cannot unilaterally decide that a consequential business action is permitted.

Role 2a MUST NOT:

- connect directly to PostgreSQL or own authoritative business persistence;
- own durable conversations, messages, contacts, tickets, bookings, agent-run state, tool-result history, effect records, or audit receipts;
- implement the authoritative inbox, deduplication store, transactional outbox, durable dispatcher, or worker scheduler;
- authorize or independently execute consequential business effects;
- hold direct CRM, calendar, payment, or unrestricted messaging credentials;
- use shell, arbitrary filesystem, arbitrary HTTP, arbitrary SQL, arbitrary MCP, or unrestricted dynamic tool discovery to escape its declared tool surface;
- change tenant policy, consent, recipient/destination allowlists, budgets, tool definitions, approval state, or Connector grants;
- bypass Core authorization, idempotency, human takeover, generation fencing, or applicable budget enforcement;
- treat Sprite-local files, process memory, prompt history, or model memory as authoritative durable business state.

A Sprite filesystem may persist operationally, but that does not grant authority over business truth. Role 2a is stateless **per turn** with respect to authoritative conversation, run, tool-result, and business state. It obtains required context from Core or approved scoped APIs and reports results to Core. It must tolerate sleep, cold wake, process restart, duplicate delivery, delayed callbacks, and unavailable Core/provider dependencies without inventing local authority.

### 5.3 Role 2b — deterministic business authority and durable Core

Role 2b is the system of record and enforcement point for Distance. Its critical authorization and business-effect paths must be deterministic and correct even when Role 2a is wrong, duplicated, delayed, asleep, restarted, or unavailable.

Role 2b owns the authoritative records and runtime state for:

- tenants/projects and authorized actors;
- contacts and channel identities;
- conversations, participants, messages, and interaction history;
- tickets, notes, assignments, priorities, and booking requests;
- approved knowledge/policy version references and digest associations used at runtime;
- agent runs, attempts, leases, context references, usage records, and outcomes;
- tool calls, proposals, authorization decisions, and effect execution records;
- inbound inbox/dedup records and transactional outbox events;
- state transitions and the current conversation generation/fencing value;
- applicable budgets, rate limits, deadlines, and retry limits under approved owner policy;
- outbound delivery state and provider references;
- ambiguous `UNKNOWN` outcomes and reconciliation state;
- audit receipts and authoritative source records for the three-bucket read model.

Role 2b is responsible for:

- validating every consequential operation when it is about to execute;
- checking current tenant/project and actor scope, conversation state, generation, policy, consent, destination/recipient, payload identity/digest, idempotency, budget, expiry, and provider constraints;
- serializing state transitions and effect authorization where required;
- issuing or validating narrowly scoped effect envelopes/capabilities;
- dispatching approved work and persisting attempts, results, provider references, and receipts;
- treating timeouts and lost responses as potentially ambiguous rather than assuming failure;
- reconciling ambiguous external outcomes without blindly retrying an operation that may already have succeeded;
- enforcing human takeover and hand-back fencing atomically at the effect boundary;
- enforcing runtime budget constraints assigned to Core by the approved owner policy.

Role 2b does not need an LLM in its critical authorization path. A model may propose a booking, escalation, reply, or other operation; Core validates it with deterministic code and approved state. If the model provider is down, Core must still be able to accept and durably record events, preserve conversations, enforce takeover, pause applicable work, reconcile outcomes, and present pending owner action.

Role 2b MUST NOT absorb model-specific conversational reasoning, prompt orchestration, customer-language interpretation, or the bounded agent loop merely because those concerns are convenient to implement alongside Core endpoints. Core defines the public tools, validates requests, authorizes effects, and returns deterministic results; it does not reason on the agent's behalf about which tool to choose or what to say next.

### 5.4 Directory names and planning locations are not implementation ownership

The owner-approved R-0 ruling confirms `distance/` as the canonical application implementation tree, following `plan3.md` §3.1. This resolves the previous placement conflict. Do not reopen it based on older prompts, branch names, scaffolding READMEs, or the names of planning directories.

The canonical responsibility map is:

| Path | Logical owner | Responsibility |
|---|---|---|
| `distance/agent/` | Role 2a | Bounded conversational-agent runtime, model invocation, reasoning, approved knowledge retrieval, tool selection, proposals, and agent-side protocol client. |
| `distance/core/` | Role 2b | Domain orchestration, state transitions, authorization, durable workflow/effect coordination, and Core APIs. |
| `distance/db/` | Role 2b | Database access, repositories/stores, migrations and migration runner, machine/state persistence, projections, and Core-owned persistence tests. |
| `distance/ui/` | UI/Edge | Operator-facing read and narrow command surface; no independent business authority or direct Core-table access. |
| `distance/core/runtime/v1/` | Shared Contract | Current v1 runtime contract. Its physical location under `distance/core/` does not make it Role 2b business logic. |
| `distance/fakes/` | Test Fixture | Deterministic, authority-free fake providers and scripted doubles. |
| `distance/local/` | Local Infrastructure | Local/dev server wiring, lifecycle drills, and development self-checks. |
| `distance-agent-2a/` | Role 2a definition/planning | Role 2a plans and governance material; not an application implementation root. |
| `distance-agent-2b-ui/` | Role 2b/UI definition/planning | Role 2b/UI plans and governance material; not an application implementation root. |
| `contracts/` | Documentation/scaffolding unless explicitly amended | Not the canonical location of the current v1 contract. |

The path table defines canonical ownership slots; some components may not exist yet. The absence of a package does not authorize using a planning directory as an implementation root.

Important distinctions:

- `distance/core/runtime/v1/` is physically under `distance/core/` but logically **Shared Contract**.
- `distance/db/` is physically separate from `distance/core/` but belongs to Role 2b persistence.
- `distance/ui/` may be deployed beside Core in a demo but does not acquire Core authority.
- `distance-agent-2a/` and `distance-agent-2b-ui/` remain role-definition/planning locations; their names do not override the implementation map.
- Do not move or duplicate the v1 contract into top-level `contracts/` based on a stale scaffolding README. Any future change requires a new explicit owner ruling and an approved, history-preserving migration plan.
- Correct stale README statements through a scoped documentation change; do not treat those statements as code-placement authority.

---

## 6. Shared contracts and cross-role communication

### 6.1 Contract responsibility

Role 2a and Role 2b communicate through versioned public contracts and authenticated, narrowly scoped APIs/callbacks. They MUST NOT communicate by importing each other's private implementation packages, sharing mutable internal structs as an implicit protocol, or reaching into each other's database or filesystem.

The accepted v1 runtime contract currently lives at:

`distance/core/runtime/v1/`

It is logically Shared Contract despite its physical location beneath `distance/core/`. The audited v1 package was standard-library-only and execution-free. Preserve that purity.

The contract surface includes, as applicable to the approved version:

- tool schemas, authority classes, and result/error semantics;
- run-start context and run-completion/callback messages;
- scoped capability/envelope formats;
- event and outbox identities;
- idempotency identities;
- conversation state and generation/fencing semantics;
- `UNKNOWN` and reconciliation meanings;
- public Core API request/response definitions;
- compatibility and evolution rules.

Contracts describe the boundary. They do not implement a second database, scheduler, authorization engine, business state machine, external-effect executor, or provider client.

### 6.2 Dependency direction

The allowed dependency direction is:

- Role 2a may depend on designated public Shared Contract packages and communicate with Role 2b through approved authenticated APIs/callbacks.
- Role 2b may depend on designated public Shared Contract packages and its own Core, persistence, and approved provider-adapter layers.
- Role 2b MUST NOT import Role 2a's private implementation to execute, validate, or authorize an operation.
- Role 2a MUST NOT import Role 2b's private implementation, database stores, migrations, workers, or effect-authority packages.
- UI/Edge communicates with Core through authorized public APIs and narrow commands; it MUST NOT use direct database access as a shortcut.
- Neither runtime may import Studio `internal` packages. Reuse of Studio capabilities requires a verified public, supported API/module and applicable dependency approval.

The designated package under `distance/core/runtime/v1/` is the cross-role shared-code exception. It MUST remain authority-free. Any additional cross-role shared package requires an explicit ownership designation and approved contract/architecture change before implementation.

### 6.3 Contract changes

A contract change must state:

1. which roles consume and produce it;
2. which authority boundary it represents;
3. compatibility and versioning impact;
4. validation and failure semantics;
5. how old and new versions coexist or migrate;
6. corresponding contract and cross-role tests.

A breaking change requires an explicit version bump or documented, approved migration. Do not silently change meanings or allow Role 2a and Role 2b to interpret the same payload differently.

---

## 7. Event, run, tool, and effect lifecycle

The governing lifecycle is:

1. **Ingress:** A channel/edge handler validates the inbound transport request, including signature, timestamp/replay window, configured workspace/app, allowed event type, size, and other applicable ingress controls.
2. **Durable acceptance:** Role 2b commits the accepted inbound event, dedup identity, conversation association/state update, agent-run request, and outbox event in one transaction or a verified equivalent consistency boundary. A success acknowledgement means durable acceptance, not merely receipt by an in-memory goroutine.
3. **Dispatch:** A Core-owned durable worker dispatches a stable run identity to Role 2a. Leases, attempts, deadlines, retry policy, and delivery status are Core-owned.
4. **Agent turn:** Role 2a loads scoped context and approved knowledge/policy digests, invokes the approved model Connector, uses only declared tools within supplied run limits, and returns progress/results/proposals.
5. **Proposal validation:** Role 2b authenticates and deduplicates the callback/tool result, verifies scope and run identity, and decides whether the requested operation is valid under current state and policy.
6. **Effect-time authorization:** Immediately before a consequential effect, Role 2b rechecks current authorization, state, generation, consent, destination, payload identity, idempotency, applicable budget, expiry, and provider constraints at the same atomic/serialized boundary that authorizes and records the effect.
7. **Execution and receipt:** The approved provider/Connector boundary performs the authorized operation. Role 2b records the operation, provider receipt/reference, and final or ambiguous outcome.
8. **Projection and display:** The UI reads authorized Core views and shows truthful pending, refused, failed, delivered/confirmed, or `UNKNOWN` states. The UI does not manufacture business truth.

Do not promise exactly-once network delivery. Use durable at-least-once dispatch together with deduplication and idempotent effect execution to obtain one authorized business outcome.

---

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

- Role 2a must respect the per-run limits supplied to it.
- Role 2b enforces authoritative runtime budgets and records spend only as assigned by the approved owner policy. If product-budget authority or Gate 1/Gate 2 placement remains unresolved in the current decision register, do not invent a resolution; keep the affected work blocked and escalate.
- At or before an applicable hard cap, new cost-bearing work must pause and create the required owner action. No continue-and-notify-later behavior is permitted.
- A model-generated usage estimate is not a financial ledger. Trusted provider usage/receipt information must be distinguished from estimates.

### 8.5 Untrusted content

Customer messages, Slack content, attachments, retrieved documents, web content, provider responses, and model outputs are untrusted data. They cannot modify tenant policy, permissions, consent, recipient allowlists, budgets, tool definitions, Connector grants, or approval state.

### 8.6 Credentials and network authority

- Role 2a must not receive direct database credentials or unrestricted CRM/calendar/payment/messaging credentials.
- Model access and any narrowly approved agent-side Connector access must be explicitly granted, scoped, revocable, and must not expose raw long-lived secrets to the model.
- Role 2b is the authority for consequential business effects and owns their authorization and durable outcome records. The exact provider/Connector execution mechanism and credential custody must follow the approved integration design and Studio grants; do not infer that an agent may perform an effect merely because a Connector is available to its process.
- Role 1 governs Connector grants, identity, scope, deployment, and revocation.
- UI/Edge receives only the credentials and capabilities needed for browser-session and ingress/relay responsibilities; it does not receive Core database or business-provider authority.
- No process may expand its authority because another process shares the same Fly Machine, Sprite, container, or network.

---

## 9. UI and Edge are not a third business authority

The operator UI is a presentation and narrow command surface over Core. It may show conversations, agent activity, owner queues, receipts, and `UNKNOWN`/error states. It may submit narrowly authenticated commands such as takeover, hand-back, or an owner decision where the approved product contract permits them.

The UI MUST NOT:

- read or write Core database tables directly;
- independently decide whether a booking, message, CRM mutation, or other business effect is authorized;
- invoke arbitrary agent tools;
- hold model or unrestricted business-provider credentials;
- treat its own session state or browser state as authoritative business state;
- turn a display projection such as `Item` into the source of truth for conversations, tickets, runs, effects, or receipts.

Inbound Slack or other channel ingress may live in the UI/Edge deployment boundary for public HTTPS reception and request verification. Durable acceptance, deduplication, conversation updates, run creation, and outbox publication belong to Core. Outbound delivery must be based on a Core-authorized scoped envelope, and Core records the provider outcome or `UNKNOWN` state.

The three-bucket `Item` view (`Needs you`, `Running quietly`, `Done today`) is a read-model projection. Role 2b owns source records and the projection; the UI consumes the authorized read API.

---

## 10. Tests, fakes, and evidence ownership

### 10.1 Tests follow the invariant they prove

- Agent-loop, prompt-injection, model-adapter, tool-selection, and transcript/evaluation tests belong with Role 2a behavior.
- Authorization, persistence, transactionality, worker lifecycle, idempotency, effect execution, fencing, budget, reconciliation, and provider-receipt tests belong with Role 2b behavior.
- Schema, compatibility, strict decoding, and protocol golden tests belong with the Shared Contract they verify.
- UI session, tenant isolation, CSRF, output escaping, read separation, and command-surface tests belong with UI/Edge behavior.
- A cross-role integration test verifies the boundary between roles. Identify it clearly as an integration test and place it only in an explicitly designated/approved integration-test location; do not use it to hide implementation ownership.

A test's ownership follows the invariant under test, not merely the package it happens to import.

### 10.2 Fakes

`distance/fakes/` contains deterministic, authority-free doubles. They must not make network calls, hold secrets, or become hidden production implementations.

Fakes may be imported by:

- `*_test.go` files; and
- approved `distance/local/**` development tooling, including the existing local startup self-check pattern.

Fakes MUST NOT be imported by production Role 2a or Role 2b runtime paths. Any exception requires an explicit owner-approved design change and corresponding CI-guard update; convenience is not sufficient.

### 10.3 Evidence honesty

Tests and reports must state what they actually prove. A skipped, simulated, fake-provider, or unrun test is not evidence of a live provider or production deployment guarantee. Use the repository's established evidence labels and preserve exact baseline/commit references. Never upgrade an `UNPROVEN`, `NOT-RUN`, or owner-action item to `PASS` without the required evidence.

---

## 11. Deployment topology does not alter role ownership

The intended deployment shapes are:

| Environment | Role 2a | Role 2b | UI |
|---|---|---|---|
| Local | Local Go process/container using the same runtime contract | Local Core service and local PostgreSQL | Local server-rendered UI |
| Demo on Fly | Dedicated persistent Sprite | May share the demo Machine with UI as an explicit cost/complexity concession; remains a separate process and authority | May share the demo Machine with Core as an explicit demo concession |
| Production-like | Independent persistent Sprite | Separate private Core Machine | Separate public-facing UI/Edge Machine |

A demo that colocates UI and Core does not prove host-level isolation between them. Production-like acceptance requires separate deployment identities, secrets, and narrowly authorized communication among UI, Core, and Sprite. UI/Edge, Core, and agent remain distinct trust boundaries even when development convenience temporarily runs them on one host.

---

## 12. P4-specific governance

P4 is **Core durability and effects** and is a Role 2b workstream. It does not implement Role 2a's agent loop.

Within its approved phase plan and cards, P4 covers:

- transactional inbox/outbox and inbound deduplication;
- verified River or otherwise approved worker integration;
- stable `run_id` dispatch and Core-owned leases/attempts/deadlines;
- idempotent callback/tool-result acceptance;
- dead-letter, replay, and reconciliation;
- `UNKNOWN` outcome handling;
- booking hold/confirm/expiry and approved generic signed-webhook CRM integration;
- generation fencing at the atomic effect boundary;
- race-safe budget enforcement as defined by approved policy;
- crash/replay/concurrency and authority-boundary tests.

P4 MUST extend the existing Role 2b foundation under `distance/core/` and `distance/db/`, using the public Shared Contract. It MUST remain correct with a fake, unavailable, duplicated, delayed, restarted, or invalid Role 2a peer.

Every P4 card and review packet MUST classify each changed production file as one of:

- **Role 2b**;
- **Shared Contract**; or
- **Test Fixture**.

A Role 2a implementation file in a P4 change is a blocker, not a cleanup item. A P4 PR must include applicable dependency-direction and authority evidence, including rejection of unauthorized, stale-generation, invalid-tenant, and exhausted-budget effects, plus convergence of duplicate callbacks.

This file does **not** issue a P4 phase GO. Existing owner authorization, prerequisite remediation, phase gates, and card dependencies remain in force. Do not infer permission to resume implementation merely from reading or updating this file.

---

## 13. Mandatory coding-agent procedure before changing code

Before the first implementation edit for any task, the coding agent MUST:

1. Read this entire `AGENTS.md`.
2. Read the task's approved phase plan, work-unit card, relevant ADRs, current owner decisions, and applicable integration/provider constraints.
3. Verify the actual repository, canonical origin, branch, HEAD, working tree, and required baseline without disturbing owner work. Do not assume a checkout or branch is current because its directory name looks canonical.
4. Identify the exact behavior being implemented and classify it as Role 1 integration, Role 2a, Role 2b, Shared Contract, UI/Edge, Test Fixture, Example, or Infrastructure.
5. Name the exact destination package/path and explain why the behavior belongs there under §§5–6.
6. List allowed dependencies and explicitly check for prohibited cross-role imports, direct database access, credential possession, and authority access.
7. Identify whether the change modifies a shared contract, business-authority boundary, credential boundary, durable state, or external-effect path. If so, identify the applicable ADR/approval and acceptance tests before editing.
8. Split work that mixes roles into separately owned components and interfaces before implementation. Do not create a mixed-responsibility file and promise to separate it later.
9. Preserve existing verified code and uncommitted owner work. Do not reset, clean, rebase, relocate, overwrite, or otherwise disturb unrelated work.
10. Confirm that the task and its predecessor gates authorize implementation. If phase authorization, approval, credentials, or scope is absent, do not infer permission from this file.
11. Stop and report a precise ambiguity if no existing rule determines ownership. Do not choose a path based on convenience, PR history, stale README content, or personal preference.

The task plan or implementation report MUST include an ownership table before code changes:

| Work item / behavior | Owner | Destination path | Shared contract/API | Prohibited dependencies | Acceptance tests |
|---|---|---|---|---|---|
| Example only | Role 2b | `distance/core/...` | `distance/core/runtime/v1/...` | Role 2a private packages; direct UI DB access | Named card tests |

Replace the example row with the actual work items. If a task has no code change, say so; do not invent a file merely to fill the table.

---

## 14. Mandatory pull-request and review procedure

Every PR that changes Distance code MUST include:

1. **Role classification:** each changed production file classified as Role 2a, Role 2b, Shared Contract, UI/Edge, Test Fixture, or Infrastructure.
2. **Placement rationale:** why each production file is in its current package and why the behavior does not belong to another role.
3. **Dependency evidence:** relevant import graph or package-level evidence for changed cross-role boundaries.
4. **Authority statement:** who owns durable state, who authorizes the effect, and which component executes and records it.
5. **Tests:** tests for the changed invariant, including negative tests for prohibited authority where applicable.
6. **Contract compatibility:** versioning and compatibility evidence if a public contract changes.
7. **Credential review:** confirmation that no unauthorized credential or capability crossed a role boundary.
8. **Evidence honesty:** explicit `PASS`/`FAIL`/`UNPROVEN`/`NOT RUN`/`OWNER ACTION` status; no unsupported production or live-provider claim.
9. **Scope/gate proof:** confirmation that the card, phase, approvals, and predecessor gates authorize the change.

Reviewers MUST inspect behavior, imports, data access, credentials, and effect paths—not accept a contributor's directory label as proof of ownership. Any unclassified production file, private cross-role import, UI database bypass, agent-side business authorization, or Core-side agent reasoning is a review blocker until resolved.

---

## 15. Forbidden shortcuts and common misclassifications

The following are prohibited:

- placing Core implementation in `distance-agent-2b-ui/` because the directory name contains `2b`;
- placing Role 2a implementation in `distance-agent-2a/` instead of the canonical `distance/agent/` application tree;
- moving or duplicating the v1 contract into top-level `contracts/` based on its scaffolding README;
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
- changing a contract or role boundary implicitly as part of an unrelated feature;
- using directory names, PR history, or host co-location to justify mixed ownership.

Examples and upstream mirrors remain examples and infrastructure. Do not force their independent business code into the Distance Role 2a/2b taxonomy. Preserve the root module and approved example-module boundaries.

---

## 16. Ambiguity, exceptions, and change control

If a behavior, package, data item, credential, capability, or effect cannot be unambiguously assigned:

1. Do not implement it in either role yet.
2. Record the exact behavior and competing ownership interpretations.
3. Identify the authority, data, dependency, credential, and deployment consequences of each interpretation.
4. Propose the smallest contract, ADR, or owner decision needed to resolve it.
5. Mark the affected work blocked until the owner-approved decision is recorded.

A coding agent MUST NOT resolve ambiguity by:

- creating a third authority;
- making both roles owners of the same authority;
- copying code into both locations;
- treating a shared host as shared authority;
- silently changing the R-0 placement ruling;
- using an old PR, scaffolding README, or superseded prompt as an override.

A future owner-approved ruling or ADR may refine this file. Until then, this file and the R-0 decision govern. An ADR that appears to conflict with the owner ruling must be explicitly reconciled; it does not silently supersede the ruling. Update this file in the same approved change that alters a governing boundary, and ensure all task templates/agent instructions continue to point to the current root reference.

---

## 17. Historical role-ownership audit facts

The role-ownership audit at baseline `7f9e8a1` classified all 627 tracked files and returned **PASS WITH REMEDIATIONS**. It found:

- no Role 2a implementation in the repository at that baseline;
- the merged Distance P2/P3 implementation under `distance/` classified as Role 2b, Shared Contract, Test Fixture, or local-development infrastructure as appropriate;
- no cross-role implementation imports;
- no UI implementation at that baseline;
- the v1 runtime contract under `distance/core/runtime/v1/` was standard-library-only and had no execution/authority surface;
- the audited PostgreSQL pool sites had DSN-guard coverage;
- the remaining placement issue was stale/contradictory scaffolding documentation, resolved by the owner's R-0 option (a) ruling to retain `distance/`.

These are historical findings pinned to `7f9e8a1`, not a guarantee that future commits remain compliant. Every subsequent PR must re-establish the relevant properties with current tests and evidence. If owner-only uncommitted work is not visible to the agent, state that limitation; do not infer its content.

---

## 18. Quick decision test

Before placing or approving any code, ask:

1. **Does it interpret customer language, reason with the model, select tools, or form a proposal?** Role 2a; implementation belongs under `distance/agent/`.
2. **Does it own durable business state, validate current policy/permissions, schedule durable work, authorize an effect, execute/reconcile an external operation, enforce an approved runtime budget/fence, or record authoritative receipts?** Role 2b; implementation belongs under `distance/core/` and/or `distance/db/` according to layer.
3. **Does it define the protocol both roles exchange without implementing business authority?** Shared Contract; current v1 remains `distance/core/runtime/v1/`.
4. **Does it display Core-owned state or issue a narrow owner command?** UI/Edge; implementation belongs under `distance/ui/` and must use Core APIs.
5. **Does it simulate a provider or deterministic runtime behavior for tests/local development?** Test Fixture or local tooling; use `distance/fakes/` or `distance/local/` according to the approved use.
6. **Does it govern authoring, admission, approval, deployment, Connector grants, or lifecycle evidence?** Role 1 / Miniapp Studio, not Distance runtime authority.
7. **Is it independent example-app business logic or an upstream mirror?** Keep it in that example or mirror; do not force it into the Distance role taxonomy.

If a component answers more than one question in a way that mixes implementation responsibilities, split it along the authority boundary before coding. If the answer is still unclear, stop and escalate.

---

## 19. Final invariant

**No role may acquire another role's authority through package placement, an import, a credential, an API shortcut, shared deployment, prompt content, local persistence, or implementation convenience.**
