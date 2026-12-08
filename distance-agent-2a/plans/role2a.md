## What Role 2a actually is

Role 2a is **a Miniapp whose runtime behavior is an AI agent loop** — the deployed service itself receives input, calls an LLM with a tool set, decides what to do, and executes actions under its own policy, all inside the Miniapp's runtime. Doorman is the exemplar: its home Sprite runs the agent loop, its workers execute code, and the loop *is* the product. In Studio terms, the Miniapp would embed an LLM client, tool definitions, a gate/policy layer, and a receipt writer — governed by Studio at deploy time (spec approval, credential grant, admission), but autonomous at runtime within those bounds.

It is distinct from both siblings:

- **Role 1** is Studio authoring — the MCP server that guides the coding agent and governs the build.
- **Role 2b** is a deterministic service — state machines, tickets, routing, CRM sync. No model in the critical path.
- **Role 2a** is the agent *as the product's runtime* — conversation agents, voice agents, triage agents, coding agents-as-services.

## Why it is deferred (the sourced reasons)

**1. It collides with a frozen contract.** vision2.2 §2.2 says "Studio never invokes the agent" — the MVP model is external-harness-drives, Studio-governs. Role 2a inverts that: the Miniapp *contains* the agent. That touches §14.4 and ADR-0004, and the sprint plan's rule is that frozen contracts don't reopen for non-essential features (§18, §4-D). The plan is explicit: embedded loop REJECTED for the sprint, not just deferred (§19).

**2. The governance foundations aren't proven yet.** An embedded loop needs a gate *inside* the Miniapp — meaning the Miniapp implements its own policy enforcement, which either duplicates Studio's authority or requires a governance SDK that doesn't exist. It also needs runtime LLM credentials, and the custody model (W7) is already the weakest track: env vars visible to the process. An agent loop with provider keys in env is a much larger blast radius than a deterministic service with one CRM token. The audit chain (W4) and sandbox completion (W6) are prerequisites, and W6's verdict is still open.

**3. It's unvalidatable with today's tools.** `admit/` validates deterministic behavior with fixtures. An agent loop is non-deterministic, has an adversarial prompt-injection surface *inside* the Miniapp, and produces unbounded tool-call sequences. There is no fixture suite for that yet — the O2 matrix forbids local trust, and the malicious-`go.mod` execution test (W6) isn't green.

**4. No MVP demand.** Both goldens — document summarizer and Slack notifier — are Role 2b. The Distance clone's agent is a *qualifier*, not a pipeline component; the deterministic fallback proves the pipeline. So 2a adds the largest possible scope for the least MVP value, which is the exact thing the sprint plan's "smallest coherent scope" thesis rejects.

**5. Unanimity.** All five attachments, the vision review, the roadmap amendment, and the plan itself defer it. That's consensus, not one opinion.

## The disadvantages of keeping it deferred

This is where it gets uncomfortable, because the deferral is correct *for the MVP* and directly costly *for the business you said you want to build* — "a general-purpose tool to build robust durable miniapps as services **and AI agents**." That second half is Role 2a. The costs, ranked:

**1. You cap the product at the deterministic lane.** Governed deterministic automation is a real market, but the fastest-growing category — conversation agents, voice agents, triage agents — requires an embedded loop. Without 2a, Studio competes against Temporal-plus-audit, not against the agent platforms. The marketing story you articulated cannot be told honestly until 2a exists.

**2. Customers build it anyway, ungoverned.** If Studio offers no governed way to embed an agent loop, owners will bolt an LLM call into a Role 2b Miniapp — credentials in env, no gate, no receipt. Deferring 2a doesn't prevent agent loops; it prevents *governed* agent loops. That is the worst outcome: the risk arrives without the controls.

**3. The seam rots.** The plan preserves the seam ("`fly/` Sprite/connector surface stays intact"). But an untouched seam in a fast-moving codebase decays — APIs drift, tests get skipped, the D2b.7 handoff contract becomes speculative. Deferral without a cheap spike risks the seam being theoretical rather than proven.

**4. You lose the implementation feedback loop.** Building 2a early teaches you what an embedded loop actually needs from governance — gate SDK shape, credential brokering for LLM calls, receipt schema for agent actions. Deferring means those primitives get designed speculatively later, or retrofitted under pressure. Studying Doorman isn't the same as building against it.

**5. The Distance clone is half a product.** With `distance-agent` deferred, the clone's "AI answers your leads" pitch is really "rules answer your leads until we build the agent." For that use case the agent *is* the value proposition; the deterministic fallback is a stopgap that caps the conversion story.

**6. Positioning tax.** "AI agents" is the market's language. A platform that explicitly cannot run an agent loop reads as legacy RPA-plus-audit to buyers and partners unless the deferral has a public story and a date.

**7. It's an unhedged bet on external harnesses.** The D1 model assumes Claude Code/OpenCode drive and Studio governs. If the harness ecosystem consolidates or builds its own governance, Studio's leverage weakens. 2a is the hedge: a governed runtime you control.

## What I'd recommend instead of indefinite deferral

Keep 2a out of the current sprint — the frozen-contract and foundation arguments are correct. But make the deferral **gated and time-boxed**, not open-ended:

- **Prerequisites named explicitly:** W4 (audit chain), W6 (sandbox verdict), W7 (Tier-2 custody) green. No 2a before those, because 2a on unproven foundations is a liability.
- **A cheap spike now, not a build:** implement the D2b.7 handoff contract against a mock agent, so the seam is proven rather than asserted. One week, not one quarter.
- **A public return criterion:** the first approved requirement that needs agent-runtime behavior in the critical path — voice, conversation qualification, triage — triggers a scoped 2a design, not a vision amendment.
- **A governance SDK sketch:** define the gate/receipt/credential primitives an embedded loop would consume, so they're designed once and reused, not retrofitted per Miniapp.

The honest summary: **deferring 2a is right for the MVP and wrong as a permanent posture.** The plan treats it as out-of-scope with a return criterion — the discipline is to actually honor the return criterion rather than let "deferred" quietly become "never." Your marketing ambition is the strongest argument for putting a date and a trigger on it.


## prompt

so basically coding agents are ideal for single-user on a local device, not for multi-tenant use from a Web UI, is that right posture? I am weighing the importance of Doorman-style role 2a vs Custodian-style


## answer

**Half right, and the missing half matters.**

Coding agents as shipped today — Claude Code, Codex CLI, OpenCode, Hermes — are indeed single-user local tools. They assume a terminal session, a working directory on the user's machine, interactive approval prompts, credentials in the user's environment. Running them multi-tenant from a web UI is a real engineering problem: per-tenant filesystem isolation, per-tenant credential injection, routing approval prompts to a browser instead of a TTY, session persistence across drops.

But that's a *packaging* problem, not a *pattern* problem. The hosted coding-agent market already exists — Cursor Background Agents, Devin, Replit Agent, Jules, Copilot Workspace. Multi-tenant coding agents work. They're just built by the harness vendors on their own infrastructure, because the multi-tenancy is tightly coupled to the harness's own workspace model.

**The bigger issue is a category error worth naming: Role 2a isn't "bundle a coding agent in a Miniapp."** A coding agent is a *specific* agent — optimized for editing files in a repo with a rich terminal. A Role 2a Miniapp for the Distance clone is a *conversation agent* — reads a message, asks qualifying questions, drafts a ticket. Different tool set, different loop, different model. Bundling Claude Code to qualify a plumbing lead would be absurd.

So when you weigh "Role 2a vs Custodian," you're actually weighing three postures, not two:

1. **Doorman-style (own the loop).** Write the loop yourself against a hosted model API. Full control, narrow domain, bounded tools. Right for business agents — lead qualification, triage, monitoring.

2. **Custodian-style (wrap a harness).** Wrap Claude Code or Codex with a policy layer. Cheap, powerful, leaky seam — the harness can route around your guard via file writes, subprocesses, MCP servers. Right for *developer-facing* use cases where the harness's file-editing and repo-understanding capabilities are the value.

3. **Hosted-loop (call the model's own agent surface).** Use OpenAI tool use, Anthropic tool use, or similar. The vendor handles model-level multi-tenancy and tool calling; you own state, tools, credentials, gating. This is what most "AI agent platform" startups actually do, and it's neither Doorman nor Custodian — it's the pragmatic middle.

The right posture for Studio depends on which customer you're serving:

- **Business owners automating business processes** — Role 2a via hosted-loop, bounded tools. No coding agent anywhere. The agent's job is to classify, extract, draft, decide-within-bounds.
- **Developers using Studio as a build tool** — the coding agent is Role 1, not Role 2a. It drives authoring; it never ships in the Miniapp.
- **Developers using Studio to build *their own* coding agents** — this is where Custodian-style wrapping earns its keep, and it's a legitimate future product. But it's not what the Distance clone needs, and it's not what the current goldens need.

So the sharper answer to your framing: **coding agents are single-user local *as packaged*, not *as a category*. But the reason to keep them out of Role 2a isn't their packaging — it's that they solve the wrong problem.** A coding agent's value is codebase understanding and file editing. A business-owner agent's value is bounded classification, extraction, and decision support. Bundling the former into the latter makes governance impossible — the tool set is unbounded, the filesystem is arbitrary, the attack surface is enormous.

Custodian-style is the right pattern when the harness's power *is* the value and you can't rebuild it. For the Distance clone — and for any business-process agent Studio will sell — you don't need that power. You need a loop with five declared tools and a credential the agent can't exfiltrate.

That's why Role 2a deferred-but-real is the right call, and why the deferral shouldn't be permanent: **the moment Studio sells to a customer who needs a bounded business agent, Role 2a via hosted-loop is the answer. The moment Studio sells to a customer who needs Claude Code wrapped in governance, Custodian is the answer. They're different products, and conflating them is the thing to avoid.**


## prompt

again, elaborate to me the importance of role 2a and how it is going to be used for our minimal Distance clone


## answer

**Role 2a is not a later feature of the Distance clone. It is the clone.** Everything else — the ticket table, the routing rules, the CRM adapter, the three-bucket UI — is plumbing that exists to deliver the agent's output to a human decision. Without the agent, the clone is a web form with a ticketing system behind it. That's a real product, but it's not Distance, and it doesn't move the metrics you named.

Here's the case, concretely.

## What Role 2a actually does in the clone

A bounded conversational agent with six tools and no filesystem access:

- `kb_lookup` — search the business's knowledge base (services, pricing, service areas, availability)
- `extract_fields` — pull name, phone, address, job type, urgency from the conversation
- `check_availability` — read the calendar
- `book` — write to the calendar
- `escalate` — emit a `pending` item for the owner
- `respond` — send a message back to the customer

The loop is: customer message arrives → agent reads it, consults KB, asks qualifying questions if needed, extracts fields, decides (book / escalate), drafts a ticket, responds. That's it. No shell, no arbitrary code, no file editing, no external network beyond the KB and the calendar API. The credential footprint is one model API key. The CRM, the database, the tickets — all owned by `distance-core` (Role 2b), which the agent calls and which never hands over its own credentials.

This is the "hosted-loop with bounded tools" pattern. It is what Role 2a is *for*, and the Distance clone is the cleanest possible instance of it.

## Why it moves the metrics (which is why it's the essence)

The two metrics — speed-to-first-response and lead-to-booked conversion — are both dominated by the agent's quality:

**Speed-to-useful-response.** The deterministic fallback can acknowledge instantly ("thanks, someone will be with you"). It cannot *answer* the lead's actual question — "do you service 90210?", "how much for a water heater replacement?", "can you come tomorrow?" — because answering requires reading the question and matching it to the KB. Without the agent, the useful response waits for a human. The metric that matters isn't "speed to acknowledgment"; it's "speed to a response that keeps the lead engaged." Only the agent delivers that.

**Lead-to-booked conversion.** A form captures what the customer chose to type. A conversation captures what the customer actually needs — because the agent asks the follow-up ("is that gas or electric?", "is it leaking right now?", "do you own or rent?"). The conversion lift from conversational qualification versus structured form fill is well-documented across sales and service verticals. The deterministic fallback caps conversion at the form's ceiling. The agent removes the ceiling.

## Why it's what makes the exception-only workflow real

The three-bucket UI — Needs me, Running quietly, Done today — assumes the routine case is handled without the owner. But without the agent, *every* lead is an exception, because the deterministic spine can only route what the form captured. The owner's "Needs me" queue becomes the entire product. The 3-bucket premise collapses into "Needs me is everything."

The agent is what makes the routine case routine. It reads the inquiry, matches it to the KB, books the appointment if it's clean, escalates only if there's genuine ambiguity (out-of-area, emergency, pricing exception). The owner's queue empties because the agent handles the 80% that doesn't need judgment. That's the whole design premise: **the owner's attention goes only to what requires their judgment.** Without the agent, their attention goes to everything.

## Why it's the right *first* Role 2a on the platform

The sprint plan defers Role 2a because the governance foundations aren't ready for *arbitrary* embedded agent loops — unbounded tool sets, arbitrary code, filesystem access, provider credentials in env. All of that is correct as a general posture, and none of it applies here. The Distance agent is:

- **Bounded** — six tools, all declared at deploy time
- **Credential-light** — one model API key, no CRM, no DB, no owner secrets
- **Validatable** — the tool set and output schema are testable with fixtures; the LLM behavior is testable with a conversation transcript corpus, which `admit/` can grow into
- **Governed** — the agent's `book` and `escalate` calls pass through `distance-core`, which enforces the routing policy and records the receipt

This is precisely the shape the platform needs as its Role 2a pilot. It proves the pathway — gate, receipt, credential custody, `admit/` extension for LLM outputs — on a case small enough to reason about. Generalizing Role 2a to arbitrary agents is the post-MVP question. Building *this* agent is the prerequisite to answering it.

## Correcting the build sequence

My earlier plan called the deterministic fallback "the MVP" and deferred the agent. That framing was overcautious. The right sequence:

**Phase 1 — prove the pipeline.** Build `distance-core` (tickets, contacts, interactions, routing, CRM sync, the 3-bucket UI integration). Run it with the deterministic fallback. The fallback is not the product; it's the fixture that lets you validate the pipeline end-to-end before adding the brain. This phase is unchanged from the plan: DC-1 through DC-7.

**Phase 2 — ship the actual product.** Build `distance-agent` as a separate Role 2a Miniapp, integrate via the D2b.7 handoff contract. `distance-core` receives the agent's `ticket_draft`, runs the same ticket/CRM/receipt path it already proved in Phase 1. The 3-bucket UI doesn't change. The owner's workflow doesn't change. The metrics move because the agent now handles what the fallback couldn't.

The fallback stays in the codebase as a feature flag — `agent_enabled: false` for testing or for customers who want to start with rules and upgrade. It is not the shipped default.

## What it costs to build

Honest accounting: roughly two extra weeks over the fallback-only plan. The costs are (1) the agent loop itself, which is small — six tools, one model, a conversation state machine; (2) the tool-layer tests and the conversation transcript corpus for `admit/`; (3) the eval harness so agent changes can be regression-tested, since LLM outputs are non-deterministic; (4) the operational reality of a model dependency — retries, rate limits, cost per conversation. The last is the real operational cost, and the reason the deterministic fallback must stay: any customer who wants it, and any time the model provider is down, the pipeline still works.

But the cost is bounded, the domain is clean, and the product without it isn't the product you said you wanted to build. **Role 2a is the essence of the Distance clone. Deferring it past Phase 1 isn't deferring a feature — it's deferring the reason the clone exists.**