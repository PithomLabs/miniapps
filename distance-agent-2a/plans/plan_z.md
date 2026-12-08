**Status: DISTANCE-ESSENCE CLONE PLAN — PROPOSAL AWAITING OWNER APPROVAL. PLANNING DOCUMENT; NO IMPLEMENTATION AUTHORIZED.**

# Capturing Distance's Essence on Miniapp Studio — Deliverables per Studio Role (v1)

Date: 2026-12-07. Sources: `distance.gitbook.io/distance` docs (all 47 pages
indexed; essence-bearing pages read in full; URLs in §8). Role definitions
taken from the approved next-sprint implementation plan §6 (Role 1 Factory in
scope; Role 2b deterministic miniapps in scope; Role 2a deferred). Framework
authority unchanged: vision2.2 §2.2/§7.2/§14.4, API v3, K1–K8, MCP contract v1,
D2/ADR-0015 fence. This document proposes a **roadmap amendment** (AM-2
candidate), not a new architecture.

---

## 1. What Distance is (verified from its docs)

Distance is a customer-conversation workspace for small service businesses —
"One workspace for customer conversations, powered by AI and built for
control." Inbound channels (live chat widget, SMS, Facebook/Instagram, phone
calls) land in a unified Inbox; AI Chat and AI Voice agents answer first from
a configured Knowledge Base; humans take over any conversation or receive
escalations; conversations project into contacts and tickets with pipelines,
assignment and priority rules; Automations send event-triggered SMS/email
sequences; Campaigns send outbound SMS/email to contact lists/segments; team
alerts fan out to email/SMS/Slack/Teams; a Dashboard shows metrics; 8
third-party integrations (HubSpot, ServiceTitan, Albi, Jobber, Housecall Pro,
Workiz, Xcelerate, QuickBooks-coming-soon) plus Zapier sync data outward.

Documentary shape as evidence: 47 doc pages, of which **11 are per-carrier
call-forwarding guides** and **8 are integrations** — the surface area is
dominated by channel plumbing and voice telephony, not by the core loop.

## 2. The essence (five load-bearing properties)

Everything else in Distance is UI or plumbing around these five:

| # | Property | Distance evidence |
|---|---|---|
| E1 | **One durable conversation spine** — every customer message/call from any channel lands in one conversation store with full transcripts, forever reviewable | Inbox docs: "all customer conversations… received, organized, and managed across channels"; every call/message/transcript logged |
| E2 | **AI answers first, from approved knowledge only; humans hold instant override** | Responder draws on Business overview + Custom questions ("approved questions and answers") + script; takeover toggle "immediately pauses automated replies"; escalations auto-hand-off with 5-minute SLA → auto-ticket |
| E3 | **Conversations project into trackable work** | Tickets with pipeline stages, assignment rules, priority rules, contact linking |
| E4 | **Proactive outbound is event-driven and typed** | Automations: event (form/call-dropped/contact-updated/integration) → delay → SMS/email steps with variables; reply handling chooses AI vs manual; Campaigns: segment-targeted scheduled sends |
| E5 | **Team awareness via typed notifications** | Escalation/urgent/ticket/campaign notifications to email, SMS, Slack, Teams |

One-sentence essence: **bounded AI on controlled channels, over a durable
conversation spine, with instant human override, structured follow-up, and
typed outbound.** Note what the essence does NOT include: autonomous
agent behavior. Distance's "agents" are config-driven responders — a bounded
pipeline (retrieve knowledge → compose → send → evaluate escalation), not an
agent loop. That fact decides the role mapping below.

## 3. The bloat register (what we deliberately do not clone)

**UI bloat.** Dashboard analytics product (six metric cards, four chart types,
KB ratings, "My Tickets"); customizable ticket views; inbox folders and bulk
actions; live-chat appearance customizer plus GTM/GA4 event plumbing; a
separate Playground product surface; email sender-auth/branding configuration;
ten-plus settings tabs. → *Replacement:* one thin operator surface (§5 R2-6)
and — the Studio difference — analytics live in the evidence plane (hash-
chained audit receipts queried, not a dashboard product).

**Backend bloat.** Eight bespoke integrations plus a two-way Zapier surface;
the telephony stack (number provisioning, AI Voice agent, step-based
conversation-flow builder, call-transfer rules, team availability schedules,
eleven per-carrier forwarding guides); marketing-email infrastructure.
→ *Replacement:* ONE generic typed webhook adapter pattern (out) + trigger
events (in), replacing all bespoke integrations; voice deferred to a single
seam (§5 R2-7); one typed email capability via provider defaults.

**Agent-structure bloat.** Two separate agent products (Chat, Voice), each
with industry script templates, tone/length pickers, per-channel agent
assignment as a configuration surface, a free-text "pricing calculator"
instruction field, a suggested-questions library, and "Generate with AI"
message authoring. → *Replacement:* ONE responder component whose entire
configuration is a declarative, versioned, approval-gated manifest (§5 R1-3);
no multi-agent product surface; no voice flow builder. Two features are
deliberate regressions with rationale: "Generate with AI" is rejected (message
content must be owner-authored and approved to keep the evidence chain
clean — AI-drafted outbound copy would put unreviewed LLM output into
irreversible customer-facing sends), and per-channel agent assignment collapses
into manifest channel bindings.

## 4. Why this maps onto the three Studio roles

The approved plan §6 fixes the roles: **Role 1** (Factory — Custodian-style
MCP server owning intent→plan→approve→register→validate→PR→deploy→handoff),
**Role 2b** (deterministic Go services on Fly Machines via API v3 + K1–K8),
**Role 2a** (agent-in-Sprite, unanimously deferred, seam preserved).

The mapping insight: **Distance gives operators forms; Studio gives operators
a governed supply chain.** In Distance, the Knowledge Base, scripts, and
escalation rules are settings-form rows — editable, unversioned, unaudited.
In the Studio frame, every one of those becomes a *versioned artifact that
passes through the Factory's gate* before it can affect production behavior.
And because Distance's AI is a bounded responder rather than an autonomous
loop, its entire runtime essence lands in **Role 2b** under vision §6's
explicit allowance ("deterministic services may make bounded provider calls
without becoming agent loops") — **without reopening deferred Role 2a.**

## 5. Deliverables per Studio role — and why

### Role 1 — Factory (authoring, governance, evidence)

| ID | Deliverable | Why (Distance feature captured / bloat avoided) |
|---|---|---|
| R1-1 | **Roadmap amendment AM-2 defining two new golden intents:** `golden-support-desk` (inbound chat/SMS → AI reply from approved knowledge → escalation → ticket → takeover → resolution) and `golden-outbound-reach` (event-triggered automation sequence with reply handling) | Distance's two halves — inbound service desk and proactive outreach — become the golden-intent acceptance set in the shape vision §14.2 already prescribes (two mandatory goldens, no descope without owner amendment). The committed summarizer/notifier goldens remain as framework proof; AM-2 records whether they extend or are superseded. Owner gate OD-A. |
| R1-2 | **`knowledge_author` skill + knowledge-approval flow:** business overview, custom Q&A pairs, and service/scheduling entries authored as a versioned `knowledge-pack/v1` envelope; owner approves each revision; digest recorded; pack pinned by digest into responder manifests | Captures E2's "approved answers" *more strongly than Distance does*: their approval is a save button; ours is a single-use, receipt-bound approval with hash-chained evidence. Also closes the training-source poisoning surface (Distance auto-populates business overview from website/Google profile — untrusted ingestion; we require owner-authored or explicitly approved content). |
| R1-3 | **Responder manifest schema extension** (miniapp.json `responder` clause): knowledge-pack digest ref, script text, tone/length enums, escalation-policy ref, channel bindings, pinned model version | Replaces Distance's three-tab agent editor with one declarative, conformance-lintable artifact — the whole agent-structure bloat register collapses into schema fields the validator already knows how to check. |
| R1-4 | **Escalation policy as declarative typed schema:** trigger conditions (frustration signal, human request, billing/refund topic, no-response-after-N), SLA minutes, notify targets | Escalation is E2's control boundary, so it must be validated and evidence-gated, not a settings form. Fail-closed: unreadable/invalid policy = responder refuses AI-handling and routes human-first. |
| R1-5 | **Typed outbound capability definitions:** `sms`, `email`, `slack`, `teams` — each with destination approval, opt-out semantics, idempotency keys | Reuses the committed notifier capability pattern from the existing golden. Automations/campaigns become compositions of typed capabilities rather than bespoke plumbing — the eight-integration backend bloat is answered by one adapter pattern (R2-7) plus these typed capabilities. |
| R1-6 | **Adversarial battery extension (new classes A18+):** (a) prompt injection via inbound customer message — responder must not obey instructions in conversation content; (b) knowledge poisoning via training sources; (c) escalation forgery/suppression attempts; (d) takeover race — human takes over while an AI send is in flight; (e) outbound destination escape; (f) credential-reachability probe from responder context | Distance's threat surface is the conversation itself — untrusted input flowing into an LLM that can trigger sends. No existing battery covers this; it is the novel security contribution the Studio frame adds over the cloned product. |
| R1-7 | **No new Studio surface.** All of R1-1…R1-6 are built through the existing 17-name MCP contract, NSP gates, and evidence discipline | The point of the framework: Role 1 needed no extension to express a second, very different product domain — which is exactly the generality proof the framework exists for. |

### Role 2b — kernel-core miniapps on Fly Machines (the runtime essence)

| ID | Deliverable | Why |
|---|---|---|
| R2-1 | **`conversation-spine` service:** normalized conversation store (channel, participants, messages, transcripts, timestamps), append-only, audited via the W4 hash-chain | E1 verbatim. Also the evidence substrate: every AI answer and every send is a receipt against this spine. |
| R2-2 | **`responder` service:** on inbound message → load digest-pinned knowledge pack → compose via ONE bounded provider LLM call → knowledge-boundary check → log answer + pack digest + model version → evaluate escalation policy → send via typed channel capability | E2's AI half. Bounded by construction: no tools, no loop, no cross-session memory beyond the thread — matching vision §6's bounded-provider-calls allowance. Credentials via broker refs (Tier-2 residual per OD-D). Per-answer receipts give Distance's "full logging" a tamper-evident form. |
| R2-3 | **`ticket-projection` service:** conversation→ticket materialization, pipeline stages, assignment/priority rules from manifest, contact linking | E3. Purely deterministic — no AI required; a projection, not an actor. |
| R2-4 | **`escalation-fanout` service:** policy triggers → typed notifications → SLA timer → auto-ticket on expiry | E2's hand-off half + E5. The SLA timer is a deterministic scheduled job, not an agent. |
| R2-5 | **`outbound` service:** automations (event → delay → typed message steps with variables) + campaigns (list filter → schedule → typed send), with reply-routing decided by manifest (AI vs manual) | E4. Destination-approved, opt-out enforced, idempotent, fully receipted. Zapier-style trigger events ship as generic outbound webhooks. |
| R2-6 | **`operator` thin surface:** inbox list + thread view + takeover toggle + ticket list + resolve — one page, no dashboard, no view customization | E2's human half needs exactly two controls: pause-the-AI and resolve. Analytics stay in the Studio evidence plane (query receipts) instead of becoming a dashboard product — the largest single UI-bloat avoidance. |
| R2-7 | **Channel adapters:** live-chat widget endpoint (JS snippet + POST receive), SMS provider webhook, Meta webhooks, generic outbound webhook, and the deferred voice seam (inbound-call → provider transcript webhook → conversation entry) | Channels are the only genuinely per-platform code; each is a thin typed adapter following the existing `fly/` connector pattern. The voice seam keeps the deferred capability one webhook away from reactivation without carrying the voice stack (eleven carrier forwarding guides' worth of telephony plumbing) in the MVP. |

### Role 2a — agent-in-Sprite (deferred; nothing built)

**Deliverable: none; seam preserved; return criterion recorded.** Why deferral
still holds: nothing in the Distance essence requires an autonomous loop —
every AI behavior is a bounded, single-purpose provider call. The embedded-
harness profile would add a second loop and a second credential surface for
zero essence. Return criterion (recorded per the approved plan's uniform
rule): if a future golden requires open-ended multi-step tool use with dynamic
planning (e.g., "research this customer's equipment manual across vendor sites
and draft a fix plan"), that intent becomes a 2a miniapp under frozen §14.4
gates; `fly/` Sprite/connector surface remains untouched until then.

## 6. Descope register (not cloned; each with a return criterion)

| Distance feature | Disposition | Return criterion |
|---|---|---|
| AI Voice agent, conversation-flow builder, call transfers, per-carrier forwarding | Defer; transcript seam only (R2-7) | A real requirement for voice-first intake + owner GO naming the gate |
| 8 bespoke integrations + Zapier two-way | One generic webhook-out + trigger-event pattern | A named provider with concrete sync requirement and owner GO |
| Dashboard analytics | Evidence-plane queries | A named operational decision that receipts cannot answer |
| Ticket view customization, folders, bulk actions | Thin list + filters | Demonstrated operator friction at real volume |
| GTM/GA4 widget analytics | Out | A paid-acquisition requirement |
| Email sender-auth/branding config | Provider defaults | Deliverability requirement with evidence |
| Suggested-questions library; free-text pricing calculator | Knowledge-pack Q&A entries cover both | Recurring authoring friction |
| "Generate with AI" message authoring | **Rejected** (not merely deferred): unreviewed LLM copy in irreversible customer sends breaks the evidence chain | Only as a *drafting assist inside the Factory gate* whose output still requires owner approval — i.e., a Role 1 skill, never a runtime feature |
| Team availability schedules UI | Static routing table in manifest | Real scheduling requirement |

## 7. Governance, gates, and exit

- **Owner decisions required (in-plan §20 analog):** OD-A adopt AM-2 with the
  two Distance-essence goldens (extend vs supersede committed goldens);
  OD-B MVP channel set (chat+SMS, or chat+SMS+Meta); OD-C voice now/later/
  never; OD-D LLM provider + Tier-2 credential residual acceptance for the
  responder (matches the V2P3-07/OD-2 pattern); OD-E integrations policy
  (generic webhook only for MVP).
- **Evidence gates:** reuse the NSP plan's gates unchanged (converge W0,
  17/17 MCP, parity, audit chain, sandbox verdicts, Tier-2 refusal battery);
  add R1-6's A18+ classes to the adversarial delta; both new goldens require
  health URLs + evidence bundles through the REAL Role 1 loop.
- **Exit additions:** takeover pause latency and escalation SLA measured as
  baselines (hypotheses, never gates — per vision §18); zero
  non-approved-knowledge answers in the battery; takeover race won by the
  human in every fixture; responder context credential-blind (probe green).
- **Sequencing:** NSP sprint (converge + delivery path + committed goldens)
  first, unchanged; AM-2 work begins only after owner GO on OD-A…OD-E, reusing
  W0–W14 artifacts (audit chain, toolkit, Tier-2 path, sandbox verdicts).

## 8. Sources (all fetched and read 2026-12-07)

- Index: https://distance.gitbook.io/distance/llms.txt (47 pages enumerated)
- Product overview / quickstart: `/readme.md`, `/getting-started/quickstart.md`
- Agents: `/getting-started/agents.md`,
  `/getting-started/agents/ai-chat-agent.md`,
  `/getting-started/agents/ai-chat-agent/escalations.md`,
  `/getting-started/agents/ai-voice-agent.md` (structure),
  `/getting-started/agents/ai-voice-agent/conversation-flows.md` (structure)
- Knowledge: `/getting-started/knowledge-base.md`,
  `/getting-started/knowledge-base/custom-questions.md`,
  `/getting-started/knowledge-base/business-information.md`,
  `/getting-started/knowledge-base/scheduling-and-services.md`
- Work & outbound: `/getting-started/tickets.md`,
  `/getting-started/settings/ticket-pipeline.md`,
  `/getting-started/automations/setting-up-an-automation.md`,
  `/getting-started/campaigns/sending-an-sms-campaign.md`
- Control & bloat evidence: `/getting-started/inbox/taking-over-conversations-from-ai-agents.md`,
  `/getting-started/integrations.md`, `/getting-started/dashboard.md`,
  `/getting-started/call-forwarding.md` (+ 11 per-carrier guides enumerated in index)

*End of proposal — awaiting owner approval; no implementation authorized.*
