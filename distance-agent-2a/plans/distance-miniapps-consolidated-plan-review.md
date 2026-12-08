# Miniapps Monorepo and Distance Clone — Consolidated Plan & Architecture Review

**Status:** Consolidated proposal for owner review. No implementation authorized by this document.

**Purpose:** Stress-test Miniapp Studio as a framework for building and operating real-world miniapps that exercise both Role 2a (embedded agent runtime) and Role 2b (deterministic service).

## 1. Executive decision

Adopt one Go monorepo rooted at:

`/home/chaschel/Documents/go/miniapps`

with module:

`github.com/PithomLabs/miniapps`

Keep all Miniapp examples in this repository. The Distance example is a single Studio project containing two separately governed and deployable Miniapps:

- `distance-agent` — **Role 2a**, the actual bounded AI-agent runtime. This is implemented, not merely scaffolded.
- `distance-core` — **Role 2b**, the deterministic system of record and business-process service.

The two Miniapps interact through a versioned, authenticated contract. The agent reasons and proposes tool actions; the core owns durable state, authorization of business effects, idempotency, external integrations, and receipts. Neither role inherits the other's authority.

The first golden is an inbound support/lead-qualification workflow that exercises both roles end to end. A narrow event-triggered follow-up golden then exercises durable Role 2b workflows and Role 2a reply handling without expanding into a full marketing-campaign product.

## 2. Reconcile the source plans

The two Distance plans agree on the core loop: inbound conversations, approved knowledge, qualification, human escalation/takeover, tickets, event history, outbound effects, integrations, and a thin operator surface. They disagree on the role of the agent:

- `plan_deepseek`: `distance-agent` is deferred/scaffolded; deterministic fallback is the MVP.
- `plan_z`: Distance's responder is a bounded provider call in Role 2b; Role 2a remains deferred.
- `role2a.md`: the product's conversational agent is a genuine Role 2a runtime loop, and the Distance clone is the first concrete Role 2a Miniapp.

**Resolution:** follow the user's explicit direction and `role2a.md`. Implement a real Role 2a loop as a separate Miniapp. Do not misclassify a one-shot LLM call inside `distance-core` as Role 2a. Do not embed Claude Code, Codex, OpenCode, or another coding harness; this is a business-process agent with a narrow declared toolset.

Retain the strongest parts of both plans:

- From `plan_deepseek`: compact domain scope, `distance-core` tickets/contacts/interactions, routing, CRM sync, deterministic fallback, simple inbox, and the handoff contract.
- From `plan_z`: append-only conversation spine, approved/versioned knowledge, declarative responder and escalation policies, typed outbound capabilities, takeover, adversarial classes, and two golden intents.
- From `role2a.md`: the actual multi-step agent loop, six bounded tools, role separation, hosted model tool-use, transcript/evaluation corpus, and explicit reasoning about why the agent is the product's differentiator.

## 3. Repository and module layout

Use a single module at the repository root. Do not introduce nested modules unless a real build/deploy constraint is demonstrated.

```text
/home/chaschel/Documents/go/miniapps/
  go.mod                         # module github.com/PithomLabs/miniapps
  README.md
  Taskfile.yml
  distance/
    README.md
    contracts/                   # versioned agent ↔ core wire contracts
    core/                         # Role 2b Miniapp
      miniapp manifest/spec      # use the existing Studio contract/schema
      cmd/
      internal/
      migrations/
    agent/                        # Role 2a Miniapp
      miniapp manifest/spec      # use the existing Studio contract/schema
      cmd/
      internal/
    fixtures/                     # synthetic conversations and tool fixtures
    evals/                        # agent transcript/evaluation corpus
  document-summarizer/            # existing Role 2b example
  slack-notifier/                 # existing Role 2b example
  ...                             # every existing/new Miniapp example lives here
```

The directory names above describe the intended organization; actual manifests and build conventions must reuse the current MiniappSpec, Studio interfaces, and Taskfile conventions. Both Distance Miniapps must be independently buildable and deployable while sharing the root Go module and only the explicitly versioned `distance/contracts` package. Avoid imports from Miniapp Studio internals into deployed Miniapps.

Relocation is a distinct first work unit: inventory existing examples, move them without behavioral redesign, update module/import/build paths, and prove all examples still build/test. Preserve the existing Git history where practical; do not rewrite unrelated repositories or peer-owned work.

## 4. Role boundaries and runtime architecture

### Role 2a — `distance-agent`

Implement an actual bounded agent loop inside the deployed Miniapp runtime:

1. Receive a conversation event from `distance-core`.
2. Load the approved knowledge-pack digest, conversation context, and versioned qualification flow.
3. Call the pinned hosted model with a declared tool schema.
4. Validate each proposed tool call against policy, schema, budget, deadline, and conversation state.
5. Execute only permitted tools through authenticated `distance-core` APIs.
6. Continue the loop for a bounded number of turns/tool calls; stop on completion, escalation, refusal, timeout, or budget exhaustion.
7. Return a structured result: response, captured fields, escalation decision, and ticket draft/proposal.
8. Record model/version, prompt/flow/knowledge digests, tool requests/results, policy decisions, and final result in the audit/receipt path.

The initial six tools follow `role2a.md`:

- `kb_lookup`
- `extract_fields`
- `check_availability`
- `book`
- `escalate`
- `respond`

These are bounded tool interfaces, not six independent credential-bearing integrations. `book`, `escalate`, and `respond` must request operations from `distance-core`; the core performs authorization, idempotency, external effects, and receipts. The agent has no direct database, CRM, calendar, or channel-provider credentials. It has only the model access and narrowly scoped service identity required by its approved runtime contract, provisioned through the existing credential-custody path.

No shell, filesystem, arbitrary URL fetch, arbitrary MCP access, arbitrary code execution, or open-ended tool discovery. Enforce maximum loop steps, wall-clock deadline, token/cost budget, tool allowlist, input/output size limits, and per-conversation concurrency/fencing.

### Role 2b — `distance-core`

Own the source of truth and all consequential business effects:

- Append-only conversation/message/interaction spine, including channel metadata and transcripts.
- Contacts and ticket aggregate with deterministic state transitions.
- Read APIs for the agent: knowledge references, contact/conversation context, availability.
- Tool APIs for the agent: booking request, escalation, and response/send request.
- Deterministic routing, assignment, priority, and escalation policy enforcement.
- Calendar and CRM adapters, generic webhook first; HubSpot after the generic path is proven. Jobber remains a later adapter/stub.
- Typed notification and outbound capabilities with consent, opt-out, destination controls, idempotency, retries, and receipts.
- Three-bucket `Item` projection and thin read-only inbox/thread/operator surface.

Use existing Studio/K1–K8 and class A–D patterns. Reads remain deterministic; external sends and provider mutations are typed effects; multi-step ticket/follow-up processes use the approved durable-workflow pattern. Postgres remains the durable source of truth. Do not add a second workflow engine or alter framework contracts just for this example.

### Human takeover and authorization

The core is authoritative. A human takeover must increment/fence the conversation's agent generation so that an in-flight or delayed agent response cannot send after takeover. Every tool operation rechecks current authorization and conversation generation at execution time; an agent-side check alone is insufficient.

Resolve a tension between the plans explicitly: **not every pre-authorized action should require a human click.** The owner may approve bounded policies in advance (for example, booking within an approved service area, slot, and price range). The core may execute within those limits and produce an audit receipt. Out-of-policy, ambiguous, emergency, or high-risk cases become `pending` Items for human judgment. `pending` should mean owner action is required, not merely that any machine action is occurring.

## 5. Role 1 — authoring and governance

Use the existing Studio authoring/MCP contract; do not add a new Studio surface or MCP tools for this example.

Role 1 produces and governs versioned artifacts:

- Knowledge pack: business details, service areas, services/pricing, availability rules, FAQs, and approved answers. Owner-authored or explicitly approved; pinned by digest.
- Qualification flow: required fields, question order, validation, stop conditions, escalation triggers, and tone constraints.
- Agent manifest: model/provider/version, allowed tools and schemas, knowledge/flow digests, loop/time/token budgets, channel bindings, and escalation policy reference.
- Core manifest: business rules, booking limits, routing/assignment policy, provider adapters, event subscriptions, notification destinations, and opt-out rules.
- Approval records binding production behavior to approved digests.

Admission must validate schema, policy compatibility, tool permissions, credential declarations, channel destinations, immutable/versioned references, and forbidden capabilities. No unapproved generated text may be sent to customers. Owner-approved templates and bounded agent responses are allowed only under the approved responder policy and must be receipted.

## 6. Domain model and three-bucket shell

Keep domain truth in `conversations`, `messages/interactions`, `contacts`, `tickets`, provider operation/effect records, and audit receipts. The unified Studio `Item` is a projection, not a replacement for those domain records. It remains the common three-state abstraction:

- `pending`: an owner decision/approval is required.
- `active`: work is running or an operation is in flight.
- `complete`: an operation or decision has completed and has evidence.

The shell queries Items only; it does not read Distance domain tables directly. The thin Distance surface may show an inbox/thread, takeover control, and ticket details, but no dashboard, campaign builder, analytics product, or configurable contact-center UI.

## 7. Two golden workflows — the framework stress test

### Golden A: `golden-support-desk` (mandatory first)

Inbound web chat/webhook (SMS adapter can follow) → append conversation event → Role 2a receives event → looks up approved knowledge → asks qualification questions → extracts fields → checks availability → requests booking or escalation through Role 2b → core enforces policy and performs authorized effect → response sent through typed channel → ticket/contact updated → Item projection and audit receipt visible.

Required branches: normal qualified lead, missing information, out-of-area, emergency, ambiguous booking, owner takeover during model/tool call, model timeout, duplicate inbound event, provider ambiguity, and malicious prompt/tool content.

### Golden B: `golden-outbound-reach` (narrow second)

A domain event in `distance-core` schedules a consent-aware follow-up sequence → durable workflow waits and sends typed messages → inbound reply re-enters the conversation spine → Role 2a classifies/continues the conversation using the same bounded tools → core records stop/opt-out/book/escalate outcome.

This preserves the second plan's outbound/event-driven essence without building bulk campaigns, segmentation UI, marketing analytics, or a separate campaign product.

## 8. Security, reliability, and evaluation gates

The agent loop is bounded, but still needs Role 2a-specific controls. Before any real customer-facing deployment, prove:

- Prompt injection in customer messages cannot change system policy, reveal secrets, or expand tools.
- Knowledge retrieval is pinned to approved content; malicious/untrusted source text cannot become instructions.
- Tool calls are schema-validated, allowlisted, authorized by the core, idempotent, and fenced.
- Human takeover wins every race against an in-flight agent action.
- Cross-tenant/project data cannot be read or acted upon.
- Agent runtime cannot reach DB/CRM/calendar/channel credentials or arbitrary network destinations.
- Loop count, time, model spend, tool latency, and retry budgets are enforced.
- Model/tool failure fails safely; duplicate events and retries do not duplicate sends/bookings.
- Every model answer, tool call, policy decision, external effect, and final disposition is traceable to receipts/audit evidence.

Build a versioned synthetic conversation corpus and evaluation harness. Separate hard safety/invariant gates (deterministic fixtures, tool-policy checks, no unauthorized effects) from quality measures (answer relevance, qualification quality, latency, cost). Do not turn stochastic model quality scores into unsupported deterministic claims. Pin model versions and record eval configuration/digests.

Use fakes for deterministic unit/contract tests and a small set of live-provider tests only behind explicit credentials and owner approval. Local tests must never contact production/shared services.

## 9. Sequencing

1. **M0 — Repository consolidation:** create/use `/home/chaschel/Documents/go/miniapps`, root module path, relocate every example, normalize Taskfiles/build contexts, and prove the existing examples still build/test.
2. **M1 — Studio readiness preflight:** verify the required existing Studio gates and runtime capabilities for Role 2a and 2b (audit/receipts, sandbox/admission, credential custody, deploy/health/evidence path). Record gaps; do not silently bypass frozen contracts.
3. **M2 — Contracts and Role 2b spine:** versioned agent/core API; conversation spine, contacts, tickets, deterministic use cases, idempotency/fencing, events, receipts, and Items projection.
4. **M3 — Real Role 2a runtime:** bounded hosted-model tool-use loop, six tools via core APIs, budget/policy gate, transcript corpus, fake-model and fake-core test seams.
5. **M4 — Role 1 governance:** knowledge pack, qualification flow, manifests, approval/digest binding, admission checks, and A18+ adversarial classes.
6. **M5 — Golden A:** complete real Studio author → validate/admit → approve → build/deploy → health/evidence loop for both Miniapps; prove normal, exception, takeover, and failure paths.
7. **M6 — Golden B:** durable scheduled follow-up, opt-out, reply re-entry, agent qualification, stop/escalate/book outcomes.
8. **M7 — Live integration:** generic webhook CRM first; owner-selected calendar/channel/model providers; bounded live tests and operational measurements.

Do not start live Role 2a deployment until the relevant audit, sandbox/admission, credential-custody, and runtime isolation prerequisites are verified. A mock provider is appropriate for early end-to-end development; it is not evidence of production readiness.

## 10. Acceptance: what proves Miniapp Studio is ready

The stress test passes only when the workflow is built and operated through the real Miniapp Studio path, not by manually writing/deploying two Go services outside the framework.

- All examples build and test from the single root module.
- Studio authors, validates, approves, builds, deploys, and observes both independently deployable Distance Miniapps.
- Role 2a executes a genuine multi-step agent loop with declared tools and enforced limits.
- Role 2b remains deterministic and authoritative for domain state and external effects.
- Both golden workflows pass end-to-end with on-disk evidence and stable replay/idempotency behavior.
- Human takeover, escalation, consent/opt-out, prompt injection, credential isolation, cross-tenant isolation, and provider ambiguity tests pass.
- Every action is auditable; every human-required exception appears in the common Item shell.
- Existing summarizer/notifier examples remain green and are not broken by the monorepo move.
- No new Studio MCP tools or frozen framework contract changes are introduced without an explicit approved amendment.

## 11. Owner decisions and defaults

The plan can be implemented with these defaults unless the owner changes them:

1. **Role 2a scope:** implement the real bounded agent runtime now, as directed by `role2a.md`; do not defer it to a scaffold.
2. **First channel:** web chat/inbound webhook; add SMS only after Golden A is green. Meta and voice are out of the first slice.
3. **CRM:** generic typed webhook first; HubSpot second; Jobber later.
4. **Calendar:** local fake in deterministic tests; production provider is selected before live booking.
5. **Model:** hosted model tool-use behind the existing credential-custody mechanism; provider/model selection is an owner decision before live deployment.
6. **Outbound:** narrow event-triggered follow-up with consent and opt-out; no bulk campaign UI.
7. **Architecture governance:** record the Role 2a inclusion and the two-golden Distance scope as an explicit roadmap/architecture amendment if required by the current frozen plan. Do not silently reinterpret a frozen contract.

## 12. Consolidated review and remaining uncertainty

The combined direction is coherent and better aligned with the stated framework stress-test goal than either original plan alone. The key correction is architectural: `distance-agent` must own an actual bounded agent loop, while `distance-core` must remain the deterministic authority. The resulting two-miniapp boundary is the proof that Studio can govern both roles without conflating them.

Three risks deserve deliberate attention:

- **Role 2a governance is a real prerequisite, not just a tool-loop implementation task.** Credential custody, isolation, prompt-injection handling, admission/evaluation, and receipts must be proven before live deployment.
- **The agent must not own business effects.** All booking, messaging, escalation, CRM, and ticket mutations go through Role 2b authorization and idempotency. This avoids turning a bounded agent into a second source of truth.
- **The monorepo move must not become a platform rewrite.** Reorganize examples and module paths first; keep Studio contracts and deploy conventions unchanged unless a demonstrated blocker requires an approved amendment.

No further clarification is required to consolidate the architecture. Before implementation, the owner should explicitly approve the Role 2a roadmap amendment and confirm the live model/calendar/channel providers. The defaults above are sufficient to begin repository consolidation and mock-backed implementation planning.

---

## Source reconciliation

- `plan_deepseek.md`: minimal Distance clone with `distance-core`, deferred `distance-agent`, domain pipeline, deterministic fallback, unified Items, and DC-1…DC-11 sequencing.
- `plan_z.md`: Distance's five essence properties, two golden intents, Role 1 governance deliverables, Role 2b conversation/outbound services, and the original Role 2a deferral.
- `role2a.md`: Role 2a definition, reasons for the earlier deferral, and the specific recommendation to build a bounded hosted-loop business agent using six tools for the Distance clone.
