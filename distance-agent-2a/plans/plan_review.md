## deepseek

## Verdict

The plan is architecturally strong and the security-first reasoning is genuinely good — two-role separation, the propose/dispose authority model, the human-takeover race as a mandatory test, and the framework-stress-test goal are all correct. But there are **six structural blockers** and **five internal contradictions** that must be resolved before the coding agent prompt. If the prompt is written now, the agent will either guess wrong on the load-bearing decisions or stall on ambiguity.

I'll separate true blockers from gaps that will cause rework.

---

## Critical structural blockers (must resolve before prompt)

### 1. Sprite statefulness is undefined — BLOCKER

The plan says "persistent Sprite," "durable run record," and "recover an interrupted agent run," but never decides **whether the agent Sprite holds conversation memory and run state on its own filesystem, or whether Role 2b owns all durable state and the Sprite executes stateless turns.**

This one decision determines:
- The communication protocol (does `StartAgentTurn` carry full context, or a delta?)
- The recovery strategy (what survives a Sprite restart?)
- The security model (does the Sprite hold PII in its filesystem?)
- The operational model (can the Sprite sleep between turns?)
- The cost model (does the bidirectional stream keep the Sprite continuously billed?)

The plan's language supports both designs. The coding agent cannot proceed without a decision.

**Fix:** State it explicitly. Recommendation: **Role 2b owns all durable state; the Sprite is stateless per turn; the bidirectional stream carries full context on each `StartAgentTurn`.** This makes the Sprite restart-safe, sleep-safe, and credential-clean. The Sprite's filesystem holds only the deployed binary and read-only config — no conversation state, no run state, no tool results.

This also resolves the unstated Sprite-deployment question: a stateless agent is replaceable by redeploying the binary; no state migration needed.

### 2. Cross-repo dependency model is undefined — BLOCKER

Distance depends on Studio's kernel (K1–K8), T1 catalogue, `admit/`, `approve/`, River, and the projection engine. The plan says module `github.com/PithomLabs/miniapps` and "no nested Go modules." But:

- Studio's kernel and T1 *are* separate Go modules (`kernel/`, `t1/`).
- If any of these are under `internal/`, a separate repo **cannot import them** — the reference-app-as-separate-repo model collapses.
- If they're published modules, the import path must be verified and pinned.
- The projection engine's ownership is unstated (Distance imports it, vendors it, or reimplements it?).

**Fix:** Before P0, verify which Studio packages are importable from a separate module. State the import path for each: `github.com/PithomLabs/miniapp-studio/kernel`, `.../t1`, `.../admit`, `.../approve`, `.../projection`. If any are internal, either (a) publish them, (b) place Distance inside the Studio repo, or (c) vendor them. The plan must pick one.

### 3. Fly6PN has no fallback — BLOCKER

The plan builds the entire two-way communication on **Sprites Fly6PN**, which was announced **three weeks ago** (Nov 18, 2026), uses a **community-maintained WireGuard installer**, and the plan itself requires "source review, pinned revision, restricted WireGuard token, and real connectivity/security test." If that review fails or connectivity is unreliable, the demo is blocked with **no alternative design specified**.

**Fix:** Specify a fallback before the prompt. Options, in order of preference:

- **(a) Authenticated public HTTPS with mTLS.** Role 2b exposes an internal endpoint via Fly's public network with client certificates; the Sprite calls outbound. No WireGuard dependency.
- **(b) Message queue.** NATS or Redis Streams between the two; the Sprite consumes commands, publishes results. Reuses a primitive, decouples availability.
- **(c) Polling.** Role 2b polls the Sprite via the Sprites API for pending work. Higher latency, but no persistent connection.

The plan should state: *"If Fly6PN review fails or connectivity is unreliable, we fall back to X."* Without this, the coding agent plans against a dependency that may not survive.

### 4. Demo topology contradicts the security-proof goal — BLOCKER

Requirement G says the framework stress test must prove the security boundary. But the demo **combines UI + Role 2b in one Fly Machine**, which shares the filesystem and Fly app secrets across all processes — directly violating *"the public UI must never receive Sprite credentials"* at the OS level.

The plan acknowledges the isolation gap but does not reconcile it with the stress-test goal. If the demo is presented as proof of the security boundary, it proves nothing of the sort.

**Fix:** State explicitly:
- **Demo proves functional integration only** (UI→2b→Sprite→2b→UI round-trip works).
- **Production topology proves the security boundary** (three units: UI Machine, Role 2b Machine, Role 2a Sprite).
- P8/P10 must label which tests run against which topology. The coding agent should plan both.

### 5. P0 "example relocation" has unaddressed Studio-repo impact — BLOCKER

P0 says *"Monorepo and example relocation — All existing examples build and test."* But if examples currently live in the Studio repo (mom-n-pop, golden-summarizer), moving them out breaks Studio's tests, CI, and the in-flight sprint plan (W0 convergence).

The plan does not say which examples are being relocated or how the Studio repo is updated.

**Fix:** Either (a) **do not relocate existing examples** — add Distance as a new example in the new repo without touching Studio, or (b) scope the Studio-repo changes explicitly and coordinate with W0. The plan cannot assume P0 is a single-repo operation.

### 6. `items` / projection engine ownership is undefined — BLOCKER

The plan says *"The common Studio `Item` model is a projection for the operator shell, not a replacement for conversations, tickets, messages, or agent-run state."* But it doesn't say:

- Where the `items` table lives — Distance's DB or Studio's DB?
- Whether the projection engine is imported from Studio or built in Distance.

If Distance builds its own, that's duplication and the framework stress test proves **nothing** about reuse. If Distance imports Studio's, the import path must be verified (same problem as #2, with a specific twist).

**Fix:** State that **Distance imports Studio's projection engine as a library and owns its own `items` table in its own DB.** If that's not possible, state why and what changes. This is the cleanest story and the only one that supports the stress-test goal.

---

## Important gaps (must be constrained in the prompt)

### 7. Human-takeover fencing mechanism is undefined — HIGH

The plan specifies the test ("mandatory architectural test") but not the primitive. Where is the generation counter? Which table? What atomicity guarantee? Is an in-flight tool call cancelled, or allowed to complete and then rejected?

**Constrain in prompt:** *"Specify the fencing primitive: e.g., `conversations.generation` column, incremented atomically on takeover; every effect execution reads-and-compares under the same transaction that writes the effect; stale generations are rejected with a typed error and logged. Checking authorization only at agent start is insufficient."*

### 8. Agent budget/limit enforcement is undefined — HIGH

The plan lists "maximum turns, tool calls, time, tokens, spend, cancellation" but doesn't say who enforces them or how the agent learns its remaining budget. Without enforcement, the agent can burn arbitrary cost.

**Constrain in prompt:** *"Role 2b enforces limits by counting in the run record and rejecting tool calls when exhausted. `StartAgentTurn` carries the remaining budget. The agent must be told to stop gracefully; hard stops happen in Role 2b."*

### 9. Event delivery (outbox, dedup, replay, DLQ) is listed but not designed — HIGH

The entire two-way communication depends on reliable delivery. Studio already has **River** (T1 catalogue) as a durable workflow primitive — the plan doesn't say whether it will be reused. If not, the agent will reinvent a worse wheel.

**Constrain in prompt:** *"Role 2b uses a transactional outbox pattern with River as the worker. Tool-call results are idempotent per `(run_id, tool_call_id)`. DLQ behavior and replay semantics are specified."*

### 10. Framework stress-test proof criteria are vague — HIGH

*"Change an agent policy without changing core code"* — what is an agent policy? A config file? A DB row? A Studio spec artifact? *"Revoke an agent credential"* — which credential? The mTLS cert, the Slack connector grant, the model API key?

P10 cannot be planned without precise criteria.

**Constrain in prompt:** *"For each proof in requirement G, name the artifact, the operation, and the observable evidence. For example: 'Change the escalation threshold from $500 to $200 by updating the Studio spec artifact `distance-core.policies.json` via the `approve/` ceremony; observe the new threshold in the next fixture run.'"*

### 11. Slack connector direction and scope are ambiguous — HIGH

The prompt says *"we must exercise Slack integration."* The plan's channel list says *"web chat and inbound webhook; SMS comes after."* Slack appears only as an escalation notification target. Is Slack inbound or outbound? Which Slack scopes does the connector expose? What's the bot's permission limitation? Is there a dedicated test workspace/channel? How is the E2E test idempotent?

**Constrain in prompt:** *"Slack is outbound-only to a designated test channel. The connector is scoped to post-only with no read access (to limit prompt-injection blast radius). The E2E test uses a dedicated workspace and channel with a cleanup step. Required scopes are listed."*

### 12. Tenant isolation and proof tiers are undefined — HIGH

The plan lists *"tenant/project-scoped authorization on every read, tool call, and effect"* but doesn't say whether the Distance reference app is single-tenant or exercises multi-tenancy. If single-tenant, the framework stress test misses a key scenario. Separately, the plan doesn't state what **local / demo / production** tiers each prove.

**Constrain in prompt:** *"State the tenant scope (recommendation: single-tenant reference app; multi-tenant primitives tested elsewhere or as a stretch goal). State what local dev proves (functional only), what the demo proves (Sprite boundary), and what production proves (full separation)."*

### 13. Model provider and its connector are undefined — HIGH

The plan says *"hosted model API behind a provider-neutral interface"* and *"use Fly Sprites Connectors for Slack and model-provider credentials."* Which provider? Does a Fly Sprites Connector for that provider exist? If not, the model API key must live somewhere — violating *"no credentials in Sprite"* or requiring a different pattern.

**Constrain in prompt:** *"Name the model provider. Verify a Fly Sprites Connector exists. If it doesn't, state the credential path — either the Sprite holds a scoped key (with documented residual risk) or Role 2b proxies model calls (with latency cost)."*

### 14. Studio's own local-first maturity is an unverified dependency — MEDIUM

The plan's "local-first" claim requires Studio itself to run fully locally with Docker PG18. The sprint plan's committed state may require Neon for some tests. If Studio's own local dev isn't clean, Distance's claim is false.

**Constrain in prompt:** *"Verify that Studio's MCP server, `admit/`, `approve/`, and projection engine all run with Docker PG18 before promising 'zero CLI, no Neon' for Distance. If any subsystem requires Neon, state it as a known exception."*

### 15. The conversation state machine is not sketched — MEDIUM

The plan lists it as essential but doesn't define states, transitions, or ownership. The coding agent will design it, but without a sketch, the implementation could go in circles.

**Constrain in prompt:** *"Sketch the state machine before implementation: New → Active (agent) → Active (human) → Resolved → Closed, with takeover and handback transitions, ownership rules, and versioning."*

### 16. P10's "second business-process Miniapp" is unscoped — MEDIUM

P10 says *"Demonstrate that a second business-process Miniapp can reuse the same runtime primitives without importing Distance-specific code."* Is this second Miniapp built in this plan, or is it a design review? If built, it's scope. If design review, P10 can't prove it empirically.

**Constrain in prompt:** *"State whether the second Miniapp is built (scope) or evidenced by design review (weaker proof). If built, add it to the phase plan."*

---

## Contradictions the plan creates against itself

These must be corrected before the prompt is written:

**A. Section B's table says "Fly Machine for a persistent production agent host"** for Role 2a. The locked requirement and the prompt answer say **"persistent Fly Sprite"** for production. The table is stale and must be corrected to *"Fly Sprite (persistent) for production; local process for dev."*

**B. Section B says "The Sprite is not automatically the production agent itself."** The locked requirement says the Sprite *is* the production host. Reconcile: the Sprite is the production host for Role 2a. A separate Sprite would be used only if Role 2a needed to execute untrusted code — it doesn't. State this explicitly.

**C. "The public UI must never receive Sprite credentials"** contradicts the combined demo topology where UI and Role 2b share a Machine and its filesystem. State that this is a **demo-only relaxation** and name the production topology where the requirement holds.

**D. "No nested Go modules"** is fine for Distance's own layout, but Studio's kernel and T1 *are* nested modules that must be imported. Clarify that the rule applies to Distance's own structure, not its dependencies.

**E. "Slack comes after the first golden works"** (channels list) contradicts **"we must exercise Slack integration"** (locked requirement). The channel list must be updated to include Slack as a first-class requirement.

---

## What to add to the coding agent prompt

A "Resolve before planning" preamble that requires the coding agent to explicitly decide or escalate on each blocker. Something like:

```
Before writing the implementation plan, resolve or escalate the
following. Do not proceed with guesses on load-bearing decisions.

1. Sprite statefulness: stateful (Sprite owns memory) or stateless
   (Role 2b owns state, Sprite executes turns). State the decision
   and its implications for protocol, recovery, security, and cost.

2. Cross-repo dependency: for each Studio primitive (kernel, T1,
   River, admit, approve, projection engine, UI templates), state
   whether Distance imports it, vendors it, or reimplements it.
   Verify the import path compiles.

3. Fly6PN fallback: name the fallback if Fly6PN review fails.

4. Demo vs. security proof: state what local, demo, and production
   each prove. Label all tests by tier.

5. P0 relocation: state whether existing examples move, and if so,
   scope the Studio-repo changes.

6. items/projection ownership: state where the items table lives
   and whether the projection engine is imported or rebuilt.

Then, in the plan itself:
- Specify the human-takeover fencing primitive (not just the test).
- Specify the budget/limit enforcement mechanism.
- Specify the event delivery design (reuse River?).
- Specify the exact proof criteria for each requirement-G item.
- Specify Slack direction, scopes, and test setup.
- Sketch the conversation state machine.
- Name the model provider and verify its Fly Sprites Connector.
- Verify Studio's local-first maturity before promising it for
  Distance.
- Correct the five contradictions (A–E above).
```

---

## One-sentence verdict

**The plan's architecture and security thinking are strong, but six structural blockers — Sprite statefulness, cross-repo dependency, Fly6PN fallback, demo-vs-security-proof tension, P0 relocation impact, and projection engine ownership — plus five internal contradictions must be resolved before the coding agent prompt, or the implementation plan will encode guesses on the load-bearing decisions.**


## Z

**ADVERSARIAL REVIEW — upload/plan.md (Distance Miniapps implementation-plan precursor). Verdict: 6 structural blockers to resolve in the coding-agent prompt BEFORE asking it to write the implementation plan. Platform facts all verified.**

Date: 2026-12-08. Reviewer scope: full read of plan.md (710 lines incl. embedded Q&A); cross-check against the frozen chain (vision2.2 §2.2/§7.2/§14.4, approved NSP plan incl. §6 role separation and §18 frozen-contract audit, MCP contract v1, ADR-0015 D2 fence, W5 no-duplicated-authority rule) and against this conversation's locked decisions (Distance essence plan v1; owner workflow: one-sentence intake, two gates, budget cap, three metrics, weekly digest). All third-party platform claims re-verified by web search with sources.

---

## Part 1 — Platform claims: VERIFIED (the plan's facts are real)

| Claim in plan.md | Verdict | Evidence |
|---|---|---|
| Sprites Fly6PN announced Nov 18, 2026; DNS for `.internal` routed to org; WireGuard peer setup | CONFIRMED | fly.io/changelog/introducing-sprites-fly6pn-connect-your-sprite-to-your-fly (Nov 18, 2026) |
| Official peering path exists via flyctl + WireGuard-scoped token in a Sprites connector | CONFIRMED — and this SUPERSEDES the plan's "community-maintained installer" caveat | fly.io/changelog/use-sprites-connectors-and-flyctl-to-add-sprites-to-your-6pn (Nov 9, 2026) |
| Sprites Connectors: credential stored in org, "Sprites never see the token", granular per-Sprite allow | CONFIRMED | fly.io/connectors; docs.fly.io/sprites/concepts/connectors |
| Slack connector exists (Bot, OAuth handling) | CONFIRMED | fly.io/blog/slack-bots-on-sprites (Jan 27, 2026) |
| Sprites = hardware-isolated microVMs; Machine not inherently stronger boundary | CONFIRMED (in substance) | fly.io/sprites: "hardware-isolated microVMs, persistent or disposable, with checkpoint and restore" |
| Sprites sleep when idle; wake on request | CONFIRMED — but with sharper teeth than the plan states (see B4) | docs.fly.io/sprites/concepts/lifecycle: full stop after idle, in-memory state DROPPED, next wake 1–2 s "starts processes fresh"; community: ~30 s default idle timeout, not configurable (Jan 2026); hibernating Sprite "can't wake itself" |
| Neon supports PG 18 (Docker PG 18 parity) | CONFIRMED | neon.com/docs/postgresql/postgres-version-support: "supports Postgres 14–19; Postgres 18 is the default version for new projects" (Nov 20, 2026) |

No factual blockers in the platform layer. One refinement: the plan's Fly6PN caveat (community installer, pin revision) predates the official Nov 9/18 flyctl path — the implementation plan should mandate the **official flyctl + connector-token peering**, not the community installer.

## Part 2 — Structural blockers (must be resolved in the prompt, ranked)

**B1 — Governance collision: plan.md mandates production Role 2a; the frozen chain defers it unanimously.**
The approved NSP plan §6: "Role 2a (agent-in-Sprite, DEFERRED): unanimous… No agent loop, harness, or Sprite-agent product this sprint." vision2.2 §14.4 excludes "Studio-driven skill invocation, agent dispatch, harness adapters or skill scheduler." The Distance essence plan (this conversation) recorded 2a as "nothing built; seam preserved; return criterion." The embedded Q&A in plan.md is genuine owner intent — the owner explicitly locked "Role 2a itself runs inside a persistent Fly Sprite in production." But intent expressed in a chat answer is not a ratified amendment. Without a written AM-2 (roadmap-amendment-02) or ADR-0022 ratified before the prompt, the coding agent's own frozen-conflict discipline (plan2 E3: discovery = STOP + escalate) halts the sprint at the first contradiction.
The semantic distinction that makes the amendment coherent and MUST be written down: §14.4 excludes *Studio* dispatching a *coding agent*; a miniapp's own core dispatching its own *product* conversational agent is a product feature, not Studio dispatch. Studio still never drives the coding agent; D1/D2 remain untouched.
**Fix:** one written amendment document: reopen Role 2a for the Distance product only, as a bounded agent runtime; state the §14.4 distinction above; list what stays excluded (embedded loop in Studio, harness adapters, remote MCP). Attach it to the prompt.

**B2 — Repo and input identity is undefined; two referenced artifacts are dangling.**
§2 fixes source `/home/chaschel/Documents/go/miniapps`, module `github.com/PithomLabs/miniapps`, P0 "monorepo and example relocation" — but all frozen governance (tracker, ADRs, evidence discipline, gates) lives in the existing Studio repo. Unresolved: (a) standalone product repo or inside the Studio repo? (b) what are "existing examples," relocating from where? (c) which repo hosts the tracker/evidence for this work? (d) does the approved NSP sprint still execute first, or is Distance the next sprint? Two sprints' scopes currently collide silently. Also: the plan cites `role2a.md` (six-tool contract) and the `miniapp-studio-ui` repo as anchors — neither is in the frozen chain; if the coding agent can't fetch them, "reuse the design language" and "six tools" are unanchored.
**Fix:** the prompt must state the repo decision explicitly, name the two repos/artifacts with access guarantees (inline role2a.md's six-tool contract if fetching is uncertain), and sequence NSP-vs-Distance (recommended: NSP W0 converge first — nothing should build on the still-uncommitted Phases 0–2; this was the pivotal finding of the NSP plan and nothing in plan.md supersedes it).

**B3 — The "framework stress test" has no mechanism in the phase plan.**
§4-G requires "build both Miniapps through the real Studio authoring path" — yet P0–P10 describe direct hand-building (monorepo → contracts → core → agent runtime → UI → deploy) with no phase invoking Studio's MCP flow (intent→plan→approve→register→validate→PR→deploy, 17-name contract). If the coding agent hand-writes Distance, the "framework acceptance" claim is vacuous: nothing tested the framework; a parallel implementation bypassed it.
**Fix:** either (a) Distance is authored through the real Studio loop — then a "Studio readiness" phase must precede P2, and every product phase gets an explicit through-Studio gate column; or (b) re-scope §4-G honestly to "framework patterns reused, full loop proof deferred." Given the entire premise (and the NSP plan's goldens), (a) is the intent — encode it.

**B4 — Transport contradiction: locked "Sprite-initiated stream only" vs documented Sprite hibernation (verified).**
The locked design makes the Sprite-initiated bidirectional gRPC stream the only channel, justified by "an open TCP connection keeps a Sprite active." Verified reality: Sprites hibernate after ~30 s idle (not yet configurable), full stop drops in-memory state, wake takes 1–2 s and starts processes fresh, and a hibernating Sprite cannot wake itself. Consequences: the stream dies within ~30 s of idleness; nothing in the locked design re-establishes it — an inbound customer message would queue forever. The plan itself demands "never lose work because the Sprite sleeps" but its transport cannot satisfy that as written.
**Fix (must be in the prompt):** demo mode = always-on stream, stated as a demo cost line. Production mode = durable agent-turn queue in Role 2b + wake path (Role 2b hits the Sprite's org-private HTTPS URL — verified "a request wakes it" — then the fresh Sprite process reconnects and drains the queue idempotently) + a named acceptance test: "message arrives while Sprite hibernating → turn queued → Sprite woken → turn executed exactly once → no duplicate send."

**B5 — Two connector gateways and two approval systems must be disambiguated.**
(a) The Studio repo ships its own connector gateway custody (`fly/`: ConnectorManager/Client, AccessPolicy, prefix scoping — committed, tested). plan.md's Slack/model credentials flow through **Fly platform** Sprites Connectors instead. Both exist; without a ruling the agent will conflate them. (b) Studio's approval authority (approve/ TTY ceremony + WebAuthn per ADR-0016) vs the Distance operator UI's takeover/approve controls. The NSP W5 rule ("no new authority without proven consumer") applies from day one.
**Fix:** prompt states: Fly Sprites Connectors = production credential custody for Slack/model provider; the Studio `fly/` connector code = the pattern + local-dev equivalent (local adapter holding creds under the existing secrets/broker discipline); Studio-level deploy/config approvals stay in the Studio authority path; the Distance UI owns only business-operations takeover — never deployment authorization.

**B6 — The owner's business-value loop is absent from plan.md.**
The locked owner workflow from this conversation — one-sentence intake; Gate 1 approving a one-pager that arms a budget cap; autonomous build with auto-pause on budget breach; Gate 2 ship/no-ship; three self-collecting metrics (cash-in, all-in cost, owner-minutes per shipped unit); weekly one-word digest; automatic kill/sunset proposals — appears nowhere. plan.md has agent-level limits (turns/tokens/spend) but no owner-level budget enforcement, no revenue ledger, no digest. Shipping without it means building the product and forgetting the point.
**Fix:** add an explicit workstream to the prompt: budget cap armed at Gate 1 and enforced in Role 2b; payment-webhook → revenue ledger keyed to the miniapp; gate timestamps → owner-minutes metric; weekly digest message with the ratio + one recommendation. These are Role 1/2b deliverables with acceptance evidence, not aspirations.

## Part 3 — Must-add specifications (lesser, but the implementation plan will flounder without them)

1. **Agent-runtime contract v1:** promote role2a.md's six tools into a versioned frozen-style spec (envelope pattern like `studio-plan/v1`): per-tool authority class (bounded read / proposed effect), error taxonomy, UNKNOWN-outcome semantics, fencing token. plan.md's §4-E authority model is right but prose-only.
2. **Evaluation + adversarial deliverables with evidence paths:** takeover race (plan.md §4-F, mandatory — keep), prompt injection via customer message, knowledge poisoning via training sources, escalation forgery/suppression, duplicate-send under retry, credential-reachability probe. Versioned transcript corpus + regression eval named as deliverables.
3. **mTLS identity:** who issues/rotates the Sprite↔2b certs (Fly platform certs vs self-managed) — a real decision the plan defers by mentioning mTLS without an issuer.
4. **Tenant/authz model:** "tenant/project-scoped authorization on every read" — bind it to the existing grants/capability-envelope discipline rather than inventing a second model.
5. **Statelessness on wake:** verified "processes start fresh" after full stop → the agent process must reconnect-on-boot and hold no local state of record; conversation state stays in 2b (the plan already implies this — make it a requirement).
6. **CI/evidence:** the standing "Actions silent since Nov 27" issue from the NSP baseline applies to any new repo too — first-phase acceptance should include one real hosted CI run.

## Part 4 — What plan.md gets right (keep as-is)

Takeover fencing as a first-class architectural test (§4-F) — matches the adversarial battery from this conversation; the propose/authorize split (§4-E) mirrors "agent proposes / Studio disposes"; knowledge governance with digests + retrieval provenance (matches the essence plan R1-2, and closes the website/Google-profile poisoning hole); Item-as-projection-not-authority; the framework-vs-product acceptance split (§4-G — the right idea, just needs B3's mechanism); local-first principle (consistent with vision §12 Docker-local default, and this time applied to the product, not just dev); no nested Go modules; the PgBouncer transaction-mode caveat; the Fly6PN security caveat (now refinable to the official path); inbox/outbox + per-conversation serialization + UNKNOWN reconciliation in the essentials table.

## Bottom line

The platform layer is sound — every verifiable claim verified. The blockers are all governance/design-decision gaps: an unwritten amendment (B1), an undefined repo relationship (B2), a stress test with no mechanism (B3), a transport that fights the platform's own lifecycle (B4), two unmapped authority/credential systems (B5), and a missing business-value loop (B6). None of them invalidate the plan; all six belong as explicit requirements or decisions in the coding-agent prompt. A prompt issued without them will either halt at the first frozen-conflict check (B1/B3) or produce an implementation that drifts from the owner's locked intent (B2/B4/B5/B6).

## Sources consulted

- fly.io/changelog/introducing-sprites-fly6pn-connect-your-sprite-to-your-fly (Nov 18, 2026)
- fly.io/changelog/use-sprites-connectors-and-flyctl-to-add-sprites-to-your-6pn (Nov 9, 2026)
- fly.io/connectors; docs.fly.io/sprites/concepts/connectors; fly.io/blog/slack-bots-on-sprites
- fly.io/sprites; docs.fly.io/sprites/concepts/lifecycle; community.fly.io threads on idle timeout (Jan 2026)
- neon.com/docs/postgresql/postgres-version-support (Nov 20, 2026); neon.com/docs/reference/compatibility
- upload/plan.md; upload/vision2.2.md; upload/next-sprint-implementation-plan.md (frozen-chain cross-checks)