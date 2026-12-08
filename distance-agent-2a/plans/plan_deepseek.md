# Distance.so Clone on Miniapp Studio — Implementation Plan

**Status:** Proposal awaiting owner review. No implementation authorized.

**Date:** 2026-12-08

**Baseline:** `origin/vision-v2.2 @ 1239434` + the approved `plans/vision/next-sprint-implementation-plan.md` (W0–W14) and the unified Workfeed / `Item` abstraction (three states: `pending`, `active`, `complete`).

---

## 1. Executive summary

Distance.so is an AI-powered shared inbox: inbound conversations (chat, SMS, voice, social) are answered by an AI agent using the business's knowledge base and scripts, qualified, converted into structured tickets, routed to the right human or on-call, and synced to the CRM/FSM. The product is useful; the surface is bloated — voice models, multi-location routing, outbound campaign agents, coaching analytics, website builder, full omnichannel contact-center UI.

The goal is **not** 100% parity. The goal is to capture the essence — **instant response + qualified handoff + CRM sync + audit trail** — without the bloat, and to do it using Miniapp Studio's three roles and the unified Workfeed shell.

The clone consists of **two Miniapps**:

- **`distance-core`** — Role 2b deterministic service: tickets, contacts, messages, routing rules, CRM sync adapters, thin inbox read API.
- **`distance-agent`** — Role 2a conversational agent: deferred per the sprint plan (§6, §14.4), but the seam is defined so enabling it changes *who qualifies the lead*, not *how the pipeline works*.

The MVP delivers value **without the agent**: structured forms + rule-based auto-response + deterministic pipeline move both business metrics (speed-to-first-response, lead-to-booked conversion) before any LLM is in the critical path. When Role 2a lands, the same `distance-core` receives the agent's `ticket_draft` and runs identically.

The business owner interacts with the clone through the **same three-bucket shell** used by every other Miniapp: **Needs me**, **Running quietly**, **Done today**. No new UI is designed for this vertical. That is the point — the shell is domain-agnostic by construction, and the Distance clone is one more proof of that.

---

## 2. The essence, stripped of bloat

| Distance capability | Keep? | Studio role | Why |
|---|---|---|---|
| AI conversation agent (chat/voice response, qualification) | **Defer to Role 2a** | Role 2a | Runtime agent loop. Deferred per §6/§14.4. Seam preserved. |
| Ticket lifecycle (create, assign, escalate, close, note) | **Keep** | Role 2b | Deterministic state machine over Postgres. |
| Contact record (captured fields, qualifying answers) | **Keep** | Role 2b | Structured output of qualification. |
| Message / event store (every interaction, transcript, note) | **Keep** | Role 2b | Append-only event log — the inbox backbone. |
| Routing / escalation rules (urgent → on-call, qualified → round-robin, else → queue) | **Keep** | Role 2b | Policy-driven dispatch, data not code. |
| CRM/FSM sync (HubSpot, Jobber, generic webhook) | **Keep** | Role 2b | Typed outbound effects with idempotency keys. |
| Knowledge base (services, pricing, areas, FAQs) | **Keep** | Role 1 + Role 2b | Authored in Role 1, served at runtime by 2b. |
| Scripts / conversation flows (qualifying questions, tone, escalation triggers) | **Keep** | Role 1 | Versioned artifacts, approved before deploy. |
| Thin inbox read API / view | **Keep (thin)** | Role 2b | Read-only ticket list + thread. Not a contact-center console. |
| Voice agent (Twilio/ElevenLabs) | **Defer to Role 2a** | Role 2a | Highest integration cost, lowest deterministic value. |
| Social DM channels (FB/IG) | **Defer** | Role 2a | Same channel-adapter bloat as voice. |
| Outbound campaigns | **Omit from MVP** | — | Second product surface; essence is inbound. |
| Coaching / analytics | **Omit** | — | Requires historical data the clone won't have. |
| Full omnichannel inbox UI | **Omit** | — | Role 2b ships a read-only list + thread view. |
| Website builder | **Omit entirely** | — | Unrelated. |
| Multi-location routing | **Omit from MVP** | — | Single queue proves the pattern; multi-location is a rule extension. |

---

## 3. Mapping to Studio's three roles

| Entity | What it is | Where it runs | MVP scope |
|---|---|---|---|
| **Role 1 — Studio as Authoring MCP Server** | Guides the coding agent to produce validated, deployable Miniapps | Local | **In MVP** |
| **Role 2a — Embedded Agent Runtime** | Miniapp whose runtime behavior is an AI agent loop | Fly Sprite / Machine | **Deferred** |
| **Role 2b — Embedded Deterministic Miniapp** | Standard service (HTTP, worker, or both) | Fly Machine | **In MVP** |

**Both goldens (this Distance clone's `distance-core` and the existing document summarizer) are Role 2b.** Role 2a is deferred because neither golden intent requires agent-runtime behavior in the critical path. The agent is a *qualifier*, not a *pipeline component*.

---

## 4. The unified `Item` abstraction (applies to the clone unchanged)

Every state transition in both Miniapps emits an `Item`. One struct, one table, three states. No per-vertical schema.

```go
type Item struct {
    ID        string
    Project   string
    At        time.Time
    State     State         // pending | active | complete
    Title     string
    Detail    string
    Evidence  []Pair        // {label, value}
    Actions   []Action      // only populated when state == pending
    Ref       Ref           // {kind, id} — pointer to source of truth
    DecidedAt *time.Time
    DecidedBy string
    Decision  string
}

type State string
const (Pending State = "pending"; Active State = "active"; Complete State = "complete")

type Pair   struct{ Label, Value string }
type Action struct{ Label, Kind, Effect, Digest string }
type Ref    struct{ Kind, ID string }
```

```sql
CREATE TABLE items (
    id          TEXT PRIMARY KEY,
    project_id  TEXT NOT NULL,
    at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    state       TEXT NOT NULL CHECK (state IN ('pending','active','complete')),
    title       TEXT NOT NULL,
    detail      TEXT NOT NULL,
    evidence    JSONB NOT NULL DEFAULT '[]',
    actions     JSONB NOT NULL DEFAULT '[]',
    ref_kind    TEXT,
    ref_id      TEXT,
    decided_at  TIMESTAMPTZ,
    decided_by  TEXT,
    decision    TEXT
);
CREATE INDEX ON items (project_id, state, at DESC);
```

**Buckets are queries:**
- Needs me = `WHERE state='pending'`
- Running quietly = `WHERE state='active'`
- Done today = `WHERE state='complete' AND at > now() - interval '24 hours'`

The Distance clone adds **zero** schema beyond `items` and its own domain tables (`tickets`, `contacts`, `interactions`). The shell never reads the domain tables; the projection is the seam.

---

## 5. Deliverables per role

### 5.1 Role 1 — Authoring & Governance

Role 1 never runs the clone; it produces and governs the Miniapps.

**D1.1 — Project scaffold.** Two Miniapp manifests in one Studio project:
- `distance-core` (Role 2b)
- `distance-agent` (Role 2a, scaffolded, deferred)

**D1.2 — Knowledge-base authoring.** `studio kb import` accepts structured YAML/JSON for services, pricing, service areas, FAQ pairs. Validated against a schema, content-hashed into the spec. `studio kb validate` checks parity with what the runtime will serve.

**D1.3 — Script/flow authoring.** `studio flows validate` checks conversation-flow definitions (qualifying questions, escalation triggers, tone constraints) against the same schema the runtime enforces. Flows are versioned alongside the spec.

**D1.4 — CRM adapter selection.** At `intent.submit` / `plan.submit`, owner selects HubSpot, Jobber, or generic webhook. Role 1 records this in the spec and generates the correct typed adapter stub.

**D1.5 — Approval gates.** Routing rules and escalation thresholds bind to owner-approved digests via `approve/` before deploy. This is the propose/dispose pattern applied to business logic.

**D1.6 — Admission rails.** `admit/` verifies the generated `distance-core` does not embed credentials, does not import Studio, respects class boundaries (A: sync read, B: async effect for CRM sync, C: batch for inbox export, D: durable workflow for ticket lifecycle), and that every irreversible transition passes through a `pending` item.

### 5.2 Role 2b — Deterministic Miniapp (`distance-core`)

The workhorse. Standard Go service on a Fly Machine. No agent loop in the critical path.

**D2b.1 — Ticket aggregate.** `tickets` table + `usecase/` operations: `CreateTicket`, `AssignTicket`, `EscalateTicket`, `CloseTicket`, `AddNote`. Each transition is a K5/K6/K8 operation (idempotent, fenced, receipted). Every conversation produces exactly one ticket.

**D2b.2 — Contact record.** `contacts` table linked to tickets: name, phone, address, qualifying answers.

**D2b.3 — Interaction store.** Append-only `interactions` table: every inbound message, outbound response, call transcript, internal note, keyed by ticket and timestamp. The inbox backbone.

**D2b.4 — Routing engine.** Deterministic rules:
- `urgency == "emergency"` → escalate to on-call (Class B async effect)
- `qualification_score >= threshold` → assign round-robin
- `else` → place in queue
Rules are data, loaded from the Miniapp's config; edited only via Role 1's approval flow.

**D2b.5 — CRM sync adapter.** Typed outbound effects (Class B) with stable idempotency keys:
- HubSpot: create/update contact, create deal/note
- Jobber: create client, create request/job
- Generic webhook: POST ticket payload to owner-configured URL
Ambiguous provider responses journal `UNKNOWN` and reconcile — never retry blindly.

**D2b.6 — Thin inbox read API.** Read-only HTTP surface + minimal web view listing tickets, thread view, assignment state. Not a multi-channel console.

**D2b.7 — Agent handoff contract.** Documented endpoint/queue contract between `distance-core` and `distance-agent`: 2b sends `{conversation_id, channel, contact, kb_version, flow_id}`; 2a returns `{response, captured_fields, escalate, ticket_draft}`. In MVP, 2b runs with a **deterministic fallback** — structured forms + rule-based auto-response — proving the lifecycle before the agent is enabled.

### 5.3 Role 2a — Agent Runtime Miniapp (`distance-agent`, deferred)

Scaffolded, not built.

**D2a.1 — Conversation agent.** Miniapp manifest + template wrapping an OpenAI-compatible client, a tool set (`capture_field`, `propose_escalation`, `draft_ticket`), and KB retrieval.

**D2a.2 — Qualification policy.** Schema for required fields, qualifying questions, escalation triggers, tone constraints. Authored in Role 1, executed in 2a.

**D2a.3 — Voice/chat adapter stubs.** Twilio/ElevenLabs/SMS adapters translating inbound channel events into the agent's input format. Deferred.

**Deferral rationale.** The clone's essence is the ticket pipeline, not the voice model. Building the agent now would violate the sprint plan's §14.4 boundary and delay the deterministic core that moves both metrics. The seam is defined; the agent is a later swap.

---

## 6. Projections for `distance-core`

The implementer writes these declarative rules; `admit/` validates them; the projection engine executes them.

```yaml
projection:
  - on: interaction.received
    emit:
      state: active
      title: "Responding to {contact.name}"
      detail: "{channel} · {interaction.summary}"
      ref: {interaction, "{interaction.id}"}

  - on: ticket.escalate
    when: "urgency == 'emergency'"
    emit:
      state: pending
      title: "Escalate {ticket.subject}"
      detail: "{contact.name} · {channel} · emergency"
      evidence:
        - {label: Received, value: "{interaction.at}"}
        - {label: Contact, value: "{contact.name} · {contact.phone}"}
        - {label: Issue, value: "{ticket.summary}"}
      actions:
        - {label: Call now, kind: primary, effect: irreversible, digest: "{ticket.digest}"}
        - {label: Book, kind: secondary, effect: irreversible}
        - {label: Decline, kind: secondary, effect: none}
      ref: {ticket, "{ticket.id}"}

  - on: ticket.booked
    emit:
      state: complete
      title: "Booked {ticket.service} · {ticket.slot}"
      detail: "{contact.name} · {ticket.estimated_value}"
      ref: {ticket, "{ticket.id}"}

  - on: crm.synced
    emit:
      state: complete
      title: "Synced {ticket.id} to {crm.provider}"
      detail: "{crm.action} · {crm.record_id}"
      ref: {crm, "{crm.record_id}"}
```

`admit/` enforces: every irreversible action has a `pending` gate; every domain event has a projection; the fallback path (no agent) emits the same `pending` items so behavior is identical whether Role 2a is on or off.

---

## 7. The owner's workflow (three buckets, zero new UI)

The owner never learns a Distance-specific interface. They see the same shell as every other Miniapp.

> **$14,280** · 47 leads answered in 12s average · 23 booked
>
> **NEEDS YOU (2)**
> - Escalate: emergency call — Acme, water leak, 123 Main St [Call now] [Book] [Decline]
> - Book: qualified lead — Bob's Plumbing, $450 estimate, available Tuesday 2pm [Book] [Decline]
>
> **RUNNING QUIETLY** *(no action needed)*
> - Responding to inbound leads · 12 in flight · 4s avg
> - Syncing tickets to HubSpot · 3 in flight
> - Following up on unanswered leads · 8 queued
>
> **DONE TODAY (23)**
> - 3:42pm — Booked: Jane Doe, $450, Tuesday 2pm →
> - 2:18pm — Synced 3 tickets to HubSpot →
> - 11:05am — Answered 18 leads in 8s average →

**Chat box intents** (same six, domain-agnostic):
- *"What's blocking?"* → summarizes pending
- *"Show me the leads"* → drill into recent interactions
- *"Defer both for now"* → moves pending to complete with `decision: 'deferred'`
- *"Change threshold to 10 minutes"* → new spec, pending approval
- *"Pause everything"* → voids pending, marks paused
- *"Build me X"* → start new build

**The owner's total interaction:** approve a one-page preview at setup, then act only on `pending` items. No dashboard, no inbox triage, no config screens.

---

## 8. How the two business metrics get value

| Metric | Where maximized | Owner friction |
|---|---|---|
| **Speed-to-first-response** | Stages 2–3: deterministic auto-response in seconds, 24/7 (agent later improves conversational quality) | Zero — owner never sees the lead |
| **Lead-to-booked conversion** | Stage 3: auto-book if qualified; Stage 4: one-tap judgment only on exceptions | One tap, only when it matters |

The design principle: **the owner's time is the bottleneck, so the system must never consume it unless the marginal value of their judgment exceeds the cost of interrupting them.** A booked lead is worth money; a declined lead is worth a decision; everything else is noise. The workflow routes only the first two.

**MVP fallback value.** Without Role 2a, the metrics still move: instant acknowledgment + structured form + fast booking by rule. The agent improves conversion and conversational polish, not the pipeline.

---

## 9. Phased build plan

| ID | Title | Deps | Acceptance |
|---|---|---|---|
| **DC-1** | `distance-core` Miniapp scaffold + domain tables (`tickets`, `contacts`, `interactions`) | W0 | Migrations round-trip; entities queryable |
| **DC-2** | Ticket + contact + interaction usecases (K5/K6/K8) | DC-1 | Idempotent, fenced, receipted; concurrency tests green |
| **DC-3** | Routing engine (rules as data) | DC-2 | Emergency / qualified / queue paths tested |
| **DC-4** | CRM adapter (HubSpot + generic webhook; Jobber stub) | DC-2 | Idempotency keys; UNKNOWN journaling; refusal battery green |
| **DC-5** | Thin inbox read API + minimal web view | DC-2 | Read-only; thread + assignment visible |
| **DC-6** | Projection rules for `distance-core` | DC-2 | `admit/` contract check green; every irreversible emits `pending` |
| **DC-7** | Deterministic fallback path (no agent) | DC-3, DC-6 | End-to-end: form → ticket → book → CRM sync → receipt |
| **DC-8** | Role 1 authoring: `studio kb import`, `studio flows validate` | DC-1 | Schema validated; hashed into spec |
| **DC-9** | `distance-agent` scaffold + handoff contract (deferred build) | DC-2 | Contract defined; seam tested with mock agent |
| **DC-10** | Golden vertical slice through the real loop | DC-7, W8–W11 | Intent → deploy → healthy URL → live inbox; transitions counted |
| **DC-11** | Slack/email notification on `pending` (thin) | DC-7 | Owner receives push with one-tap action |

**Critical path:** DC-1 → DC-2 → DC-3 → DC-6 → DC-7 → DC-10. DC-9 is scaffolded only; DC-11 is optional.

**Estimated effort:** ~2.5–3 weeks senior Go engineer, assuming W0 convergence is complete and the `items`/projection layer from the Build Console plan is landed (DC-6 depends on it).

---

## 10. What is explicitly omitted (the anti-bloat register)

| Omitted | Why |
|---|---|
| Voice agent (Twilio/ElevenLabs) | Highest integration cost, lowest deterministic value. Deferred to Role 2a. |
| Social DM channels (FB/IG) | Same channel-adapter cost. Defer. |
| Outbound campaigns | Second product surface; essence is inbound. |
| Coaching / analytics | Requires historical data the clone won't have. |
| Full omnichannel inbox UI | Read-only list + thread is sufficient. |
| Website builder | Unrelated. |
| Multi-location routing | Single queue proves the pattern; multi-location is a rule extension. |
| Per-tenant billing / SaaS multi-tenancy | Single owner per project in MVP. |
| New MCP tools | Clone uses existing 17-name contract. |
| Schema changes beyond `items` + domain tables | Frozen contracts untouched. |

Each omission has a return criterion: a concrete approved requirement + threat model + owner GO naming the gate it satisfies.

---

## 11. Acceptance criteria

The clone is complete when, with on-disk evidence:

1. `distance-core` runs on a Fly Machine; healthy URL returned.
2. An inbound lead (form or webhook) produces a ticket, contact record, and interaction — visible in the inbox read API.
3. A qualified lead auto-books (or produces a `pending` booking decision) within 60 seconds.
4. An emergency lead produces a `pending` escalation with one-tap Call/Book/Decline.
5. CRM sync (HubSpot or webhook) succeeds with idempotency; ambiguous responses journal `UNKNOWN`.
6. Every consequential action produces an audit-linked receipt visible in Done today.
7. The owner acts only on `pending` items — no dashboard, no triage, no config screen.
8. `distance-agent` scaffold exists with a tested handoff contract; enabling it requires no change to `distance-core`.
9. Speed-to-first-response and lead-to-booked conversion baselines are measured and recorded (hypotheses, not gates).
10. No frozen contract changes; zero new MCP tools; zero Miniapp runtime changes beyond the projection layer.

---

## 12. Owner decisions required

- **OD-D1 — Tier-2 credentials for CRM adapters.** Default: accept per sprint plan OD-2 (app-per-Miniapp, `exposure: process` recorded, derived credentials rejected in favor of owner-provided). If declined: CRM sync blocked until gateway/sidecar scope approved.
- **OD-D2 — CRM target for MVP.** Default: generic webhook first (lowest vendor coupling), HubSpot second. Jobber stub only. Owner names the real target before DC-4.
- **OD-D3 — Notification channel for `pending`.** Default: email digest + optional Slack. Owner names the channel before DC-11.
- **OD-D4 — Multi-location.** Default: single queue. If the owner needs two locations in MVP, the routing engine gains a location dimension — scope increase, flagged.

---

## 13. Evidence register

| Claim | Source |
|---|---|
| `distance-core` is Role 2b (deterministic service) | Role table in `plans/vision/next-sprint-implementation-plan.md` §6 |
| Role 2a deferred | Sprint plan §6, §14.4; `vision2.2` §14.4 |
| `items` table + projection layer | Build Console plan (`plans/vision/build-console-implementation-plan.md`) — to be landed before DC-6 |
| `admit/` contract check for irreversible gates | Sprint plan W6 / `admit/` existing surface |
| CRM sync as Class B async effect | `admit/` v3 rules; K5/K6/K8 kernel |
| Tier-2 credential model | Sprint plan W7; `deepseek_discussion.md` revised Fold 2 |
| Audit chain for receipts | Sprint plan W4 |
| Three-bucket shell is domain-agnostic | UI design thread; `plan_ui.html` generalized shell |
| Voice/social/campaigns omitted | Distance GitBook; this plan §10 |

Unverified: exact HubSpot/Jobber adapter schemas (to be confirmed in DC-4); whether the owner's CRM has an idempotency-friendly API (checked per vendor during DC-4).

---

## 14. Final recommendation

Build the smallest coherent clone: **`distance-core` as a Role 2b deterministic pipeline that turns inbound leads into booked tickets and synced CRM records, observed through the same three-bucket shell as every other Miniapp, with `distance-agent` scaffolded but deferred.** The MVP moves both business metrics without a model in the critical path. When Role 2a lands, the same pipeline receives the agent's `ticket_draft` and runs identically — the owner's workflow never changes.

That is the essence without the bloat.

---

*End of Distance.so clone implementation plan — proposal awaiting owner review. No implementation authorized.*