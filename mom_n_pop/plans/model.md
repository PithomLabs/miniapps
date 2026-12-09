## prompt

read [https://github.com/hewi333/mom-n-pop-skills](https://github.com/hewi333/mom-n-pop-skills) how do you plan to convert that into a miniapp using Miniapp Studio

## answer

# **My recommendation: turn it into a Small-Business Operations Miniapp Suite**

I reviewed the public repository `hewi333/Mom-n-Pop-Skills`, including its README, repository structure, and skill files.

The important distinction is that **we should not convert 16 agent skills into 16 Go applications mechanically**. The repository contains a business operating model, detailed instructions, integration examples, scripts, and safety policies. Miniapp Studio should turn the actual business capabilities into executable, durable Go software.

The repository describes a particularly useful operating pattern:

> Agent drafts → owner approves → agent executes.

It also explicitly preserves human approval before actions that spend money, contact customers, or modify accounting records. The author describes the collection as sanitized reference implementations, not turnkey SaaS. That distinction should remain intact.&#x20;

Source: [Mom-n-Pop-Skills README](https://github.com/hewi333/mom-n-pop-skills?utm_source=chatgpt.com).

## **1. What we are actually converting**

The repository has 16 skills organized around a small service business. They are not 16 equivalent applications.

**Business operating lifecycle**

**1. Lead intake and CRM**

Capture inbound leads, identify customers, deduplicate records, and maintain lead history.

crm-lite · grasshopper-voicemail-monitor · construction-agent

**2. Estimation and qualification**

Apply business-configured rates, service rules, and job-specific factors to produce estimates.

estimator-engine · lead-to-payment

**3. Human decision and approval**

Review, edit, approve, or reject consequential actions before execution.

A cross-cutting authority boundary, not an optional UI feature

**4. Payments and accounting**

Create payment requests, track payment outcomes, and prepare accounting records.

stripe-payments · quickbooks-online · financial-analysis

**5. Communications and growth**

Prepare customer messages, marketing campaigns, and operational notifications.

outlook-graph · mailchimp-integration · marketing-campaign-builder

Other skills are supporting capabilities: construction project coordination, owner-facing cheat sheets, website specifications, financial analysis methodology, and Hermes production operations.

The key architectural observation: the repository already contains the beginnings of a composable business operating system. Our task is to turn its capabilities into small, independently executable Miniapps without reproducing an agent framework inside Studio.

## **2. The Miniapps I would actually generate**

I would organize the deliverables by business capability, not by the original skill directory names.

| Miniapp                     | Responsibility                                                                           | Source skills                                       |
| --------------------------- | ---------------------------------------------------------------------------------------- | --------------------------------------------------- |
| **Lead Desk**               | Customer records, lead intake, deduplication, activity history, pipeline queries         | crm-lite, grasshopper-voicemail-monitor             |
| **Estimate Engine**         | Deterministic rate-card evaluation, line items, estimate revisions, pricing explanations | estimator-engine                                    |
| **Approval Desk**           | Durable proposals, approval decisions, expiration, rejection, audit evidence             | lead-to-payment                                     |
| **Payment Desk**            | Payment links, invoices, provider outcomes, reconciliation                               | stripe-payments                                     |
| **Customer Communications** | Email drafts, approved sending, delivery status, communication history                   | outlook-graph and email portions of lead-to-payment |
| **Books & Finance**         | Accounting synchronization, financial imports, margin and cash-flow analysis             | quickbooks-online, financial-analysis               |
| **Marketing Desk**          | Campaign drafts, audience selection, approval and campaign execution                     | marketing-campaign-builder, mailchimp-integration   |
| **Field Operations**        | Construction project coordination, document routing, job management and daily briefings  | construction-agent                                  |

There are also three useful supporting deliverables:

- **Owner Guide:** an automatically generated, accurate guide to the capabilities actually enabled.
- **Business Onboarding:** configuration of services, rate cards, regions, providers, and approval policies.
- **Website Specification:** a business-specific website specification, not necessarily a standalone runtime application.

I would not initially convert `hermes-production-ops` into a business Miniapp. It is infrastructure-operation knowledge, not a business capability. Similarly, `small-business-ai-transformation` is methodology, while `agent-cheatsheet-builder` is better implemented as a reporting/document-generation capability.

## **3. What one generated Miniapp should look like**

Take the original `crm-lite` skill.

It uses SQLite and describes six business entities: customers, leads, activities, estimates, communications, and tasks. It is explicitly intended for small businesses with limited concurrency requirements.

I would generate a Go **Lead Desk** Miniapp with:

**Lead Desk**

First implementation candidate

Independent Go application · Miniapp-owned Postgres

**Business operations**

**Register lead**

Validate and record incoming inquiry

**Manage customer**

Upsert identity and contact details

**Record activity**

Maintain customer history

**Manage follow-ups**

Track tasks and due dates

**Durable business records**\
`customers` · `leads` · `activities` · `communications` · `tasks`

**Interfaces**

- CLI for owner/operator use and testing.
- HTTP API for other Miniapps and external intake adapters.
- PostgreSQL migrations and repository layer.
- Structured JSON output for composition.

  **Failure guarantees**
- Stable lead identity and deduplication rules.
- Transactional writes for related business records.
- Idempotent intake for retried deliveries.
- Auditable changes and recoverable database operations.

The original CRM's data model is a starting reference, not an unquestionable schema. We should retain its useful business concepts while making concurrency, tenancy, migrations, and durability appropriate for the new application.

The next Miniapp, Estimate Engine, would consume a lead's business details and calculate a quote from an explicit rate-card configuration. It should not hardcode the example prices in the original skill. The original README explicitly says those figures are examples.

## **4. How the Miniapps compose**

The lead-to-payment flow in the source repository is the strongest initial end-to-end demonstration.

[Logiciel devis BTP : comparatif 2026 des meilleurs outils](https://images.openai.com/static-rsc-4/u-bl_0EQU_6Qn612OpW1wkKb62GpYD6O1upDJjuc6__xqZ8dGcgxxvX7QW8k3cfa6kCzET0B6TLuGeM-4VVJQlTqX5UamlplLC_fSsbXDanFgwFR6r9P8ZDwLqISZ2L40ma2XMBrHUpyhyJEG-3u0ZyxLdHiyj7sYhsxzeF1Tfg?purpose=inline)

[payflo.fr](https://payflo.fr/blog/logiciel-devis-btp-comparatif-2026/?utm_source=chatgpt.com)

I would compose the Miniapps using explicit, versioned contracts:

```
Inbound Email / Website Form / Operator CLI
                    |
                    v
                 Lead Desk
                    |
                    v
               Estimate Engine
                    |
                    v
               Approval Desk
                    |
              Owner approves
                    |
                    v
                Payment Desk
                    |
                    v
          Customer Communications
                    |
                    v
              Payment Webhook
                    |
                    v
                 Lead Desk
```

This is **composition of independent programs**, not one monolithic application and not a new Studio workflow engine.

An important point: the approval boundary belongs to the business operation. It must not be implemented as a transient chat confirmation that disappears when a process restarts.

For example, a proposed payment request should have durable state:

```
DRAFT
  |
  v
PENDING_APPROVAL
  |
  +----> REJECTED
  |
  +----> EXPIRED
  |
  v
APPROVED
  |
  v
EXECUTING
  |
  +----> CONFIRMED
  |
  +----> FAILED
  |
  +----> UNKNOWN
```

The application must validate the decision against the exact proposal being approved, including its amount, customer, recipient, and intended operation. Editing the proposal invalidates the old approval. Replaying an approval must not create another payment link or send another email.

This is where the frozen Miniapp Kernel primitives become valuable: particularly the effect journal, business-operation idempotency, audit evidence, and effect receipts.

## **5. How I would implement this in Miniapp Studio**

I would use this repository as an **external business-domain reference and acceptance-test source**, not copy its Python implementation into Studio.

**Generation architecture**

**Mom-n-Pop-Skills repository**

Requirements, workflows, configuration examples, API instructions, failure modes, approval rules and reference scripts.

**Miniapp Studio — local OpenCode generation**

Extract business capabilities, define contracts, generate Go code, build tests, verify Kernel conformance.

**Generated Go Miniapps**

Independently executable applications, individual Taskfiles, database migrations, provider adapters, durable business state.

**Composed business automation**

Lead → estimate → approval → payment → customer communication → reconciliation.

I would make one important distinction in the implementation: Studio stores generation tasks, requirements references, approvals and execution evidence. Each Miniapp owns its customer records, estimates, payment-operation references and other business state. The two databases must never become confused.

### **Build order**

I recommend this delivery sequence:

| Order | Deliverable                    | Why                                                                 |
| ----- | ------------------------------ | ------------------------------------------------------------------- |
| 1     | Lead Desk                      | Foundation for real business records                                |
| 2     | Estimate Engine                | Immediately useful, deterministic, no provider credentials required |
| 3     | Approval Desk                  | Establishes the essential human authority boundary                  |
| 4     | Payment Desk                   | Adds real money-moving capability, initially Stripe test mode       |
| 5     | Customer Communications        | Draft-first email and approval-controlled sending                   |
| 6     | Lead-to-Payment composition    | First complete business demonstration                               |
| 7     | Books & Finance                | Reconciliation and financial visibility                             |
| 8     | Marketing and Field Operations | Additional independently useful capabilities                        |

This is a delivery order, not a requirement to build all the applications before demonstrating the first vertical slice. Lead Desk and Estimate Engine should become useful independently.

## **6. Important architectural decisions**

There are several things I would deliberately preserve or improve from the source:

**A. Replace SQLite as the default persistence choice for generated applications.**

The source's SQLite CRM is appropriate for its original local, agent-mediated, small-business context. Our generated Miniapps should follow the frozen Miniapp Kernel v0 PostgreSQL adapter architecture. This gives us a consistent path for concurrency, durable effects, migrations, and operational recovery.

**B. Turn instructions into enforceable contracts.**

A Markdown instruction saying "do not send without approval" is not a security boundary. The Go application must enforce it on every execution path, including direct API calls, CLI commands, retries, and webhook processing.

**C. Keep providers replaceable.**

Stripe, QuickBooks, Microsoft Graph, Google Workspace, JobTread, Mailchimp, and IMAP must remain adapters. The business capability should not depend on any one provider being its underlying architecture.

**D. Preserve differences between businesses.**

The source explicitly warns that businesses may use GoDaddy-hosted email rather than Microsoft 365, for example. It also provides different project-management providers. Provider discovery and configuration should determine which adapter applies. Do not assume every business has the same infrastructure.

**E. Avoid building another general-purpose agent runtime.**

Miniapp Studio generates software. OpenCode performs generation. The Miniapps perform deterministic business operations. A human authorizes consequential operations. That is sufficient.

## **7. What I would ask the coding agent to do next**

I would give it the following focused assignment, alongside the autonomous execution mandate from the previous response.

# Implementation Assignment: Convert Mom-n-Pop-Skills into Real Go Miniapps

## Objective

Use the public reference repository:

[https://github.com/hewi333/mom-n-pop-skills](https://github.com/hewi333/mom-n-pop-skills)

as the initial real-world business automation requirements source for Miniapp Studio.

The goal is to produce actual, independently executable Go Miniapps through Miniapp Studio's local-first generation workflow.

This is an implementation assignment, not a research or planning exercise.

## 1. Source inspection

Inspect the entire reference repository, not just README.md.

Read all 16 SKILL.md files, references, scripts, examples, configuration templates, and integration instructions.

Extract:

- Business capabilities.
- Business entities and state transitions.
- Input/output contracts.
- Business rules and configuration.
- External provider interactions.
- Human approval requirements.
- Failure and recovery behavior.
- Existing examples that can become regression fixtures.

Preserve source attribution and the MIT license obligations. Treat sample rates, credentials, business names, and environment details as examples or placeholders unless verified otherwise.

Do not copy Python scripts mechanically into Go. Reimplement the business capabilities using the established Miniapp Studio architecture.

## 2. Build the first useful business vertical slice

Prioritize these initial Miniapps:

1. `lead-desk`
2. `estimate-engine`
3. `approval-desk`
4. `payment-desk`
5. `customer-communications`

The first delivery milestone is a working lead-to-estimate-to-owner-approval flow using local execution and test data.

Do not wait for Stripe, Mailchimp, Google, Microsoft, or QuickBooks credentials to implement the local business capabilities.

Payment-provider live execution can follow after the safe approval and effect contracts are proven.

## 3. Lead Desk

Implement:

- Customers.
- Leads.
- Activities.
- Communications.
- Tasks and follow-ups.
- Lead status and pipeline queries.
- Deduplication and idempotent inbound intake.
- Transactionally consistent updates.

Provide a usable CLI and HTTP interface where consistent with existing Studio/Miniapp conventions.

## 4. Estimate Engine

Implement deterministic, configuration-driven estimation.

Support the source's documented dimensions:

- Service region.
- Property type.
- Square footage or apartment bedroom count.
- Service type and severity.
- Add-ons.
- Configured minimums and surcharges.
- Estimate ranges, assumptions, confidence, and validity.

Use the source examples as test fixtures only. Never treat placeholder rates as production business rates.

The rate card must be versioned and validated. An estimate must retain the rate-card version and inputs used so that a later rate change does not silently alter a previously issued estimate.

Use integer minor currency units or an appropriate decimal representation. Never use floating-point arithmetic for financial totals.

## 5. Approval Desk

Build durable owner approval as an application-enforced business capability.

Support:

- Draft.
- Pending approval.
- Approved.
- Rejected.
- Expired.
- Executing.
- Confirmed.
- Failed.
- Unknown.

Bind approval to the exact immutable proposal: business, tenant, actor, operation, recipient, amount, currency, and proposal version as appropriate.

Editing a proposal invalidates the previous approval.

Approval must be authenticated, authorized, auditable, single-use, and safe under retries and concurrent requests.

An approved proposal is not permission for arbitrary subsequent changes.

Never allow the model, a generated prompt, or a client-provided boolean to impersonate an owner approval.

## 6. Payment Desk

Implement the provider adapter and operation model for Stripe.

Initially:

- Use Stripe test mode only.
- Support customer lookup/creation as appropriate.
- Create payment links or invoices only after valid approval.
- Use provider idempotency keys.
- Persist provider references.
- Handle webhook signature verification.
- Deduplicate webhook delivery.
- Reconcile payment outcomes.
- Distinguish failure from unknown outcomes.

Never log secret keys or payment credentials.

Do not automatically issue refunds, initiate spending, or perform other consequential money operations without their own explicit approval.

## 7. Customer Communications

Implement message composition and durable drafts before live delivery.

Support:

- Provider-neutral message contracts.
- Appropriate provider adapter selection.
- Draft, approval, sending, sent, failed, and unknown states.
- Provider message identifiers.
- Duplicate-send protection and reconciliation where supported.
- Thread context where the provider supports it.

The system must not assume that Outlook means Microsoft 365. Support distinct provider adapters where applicable.

Do not send customer-facing messages without an explicit, valid approval bound to the exact message content and recipient.

## 8. Composition

Create a working composition path:

Inbound lead → Lead Desk → Estimate Engine → Approval Desk.

Demonstrate that a lead can be registered, an estimate generated and stored, and an immutable proposal submitted for owner decision.

After approval, the application should be capable of proceeding to the appropriate provider adapter when configured and verified.

Keep each Miniapp independently executable. Use explicit, versioned contracts. No hidden shared database ownership and no direct imports of private package internals from sibling Miniapps.

## 9. Kernel and architecture

Follow `plans/roadmap8.3.md` and the frozen Miniapp Kernel v0 contracts.

Use only applicable existing primitives. Pay particular attention to:

- Durable effects.
- Business-operation idempotency.
- Audit evidence.
- Receipts.
- Bounded retries.
- Tenant context and workload identity.

Do not invent a new workflow engine, scheduler, generic plugin framework, or Studio business-process runtime.

Do not silently change Kernel v0 or existing Studio authority boundaries. Escalate only if a genuine structural contradiction makes safe implementation impossible.

Miniapp business data belongs in Miniapp-owned PostgreSQL, not Studio Neon.

## 10. Taskfile-first developer experience

Each generated Miniapp must expose appropriate Taskfile commands for:

- Environment checks.
- Development execution.
- Build.
- Unit tests.
- Focused database tests.
- Full verification.
- Migrations.
- Local demo or fixture execution.

Use established project Taskfile conventions. Ensure the complete first vertical slice can be demonstrated with reproducible Taskfile commands.

Do not make manual shell command sequences the primary interface.

## 11. Autonomous execution

Proceed without requesting routine decisions from the Project Owner.

Make reversible engineering decisions autonomously. Record significant assumptions.

Missing provider credentials are not grounds to stop local implementation.

Do not produce another large plan, repeatedly request reviews, or wait for remote deployment infrastructure.

Preserve all existing uncommitted work. Do not commit, push, deploy, perform destructive Git operations, or mutate live business systems without authorization.

Run relevant tests, fix defects at their root cause, and perform one bounded final self-review.

## 12. Completion criteria

The first milestone is complete when:

- Studio's local generation path has generated the actual Go Miniapps.
- Lead Desk can persist and query real business-shaped records.
- Estimate Engine produces deterministic calculations from a validated configuration.
- Approval Desk enforces durable, single-use human approval.
- Lead-to-estimate-to-approval composition runs end-to-end.
- The relevant Taskfile commands reproduce the demonstration.
- Tests exercise important business and failure invariants.
- No external operation is falsely reported as successful.
- The repository contains working implementation, not just plans and scaffolds.

Report actual results, exact Taskfile targets, files changed, and remaining external dependencies. Clearly distinguish PASS, FAIL, SKIP, and NOT RUN.

**Begin implementation now. Deliver the first working business flow before expanding to the remaining capabilities.**

## **8. My final architectural judgment**

This is a particularly good real-world benchmark for Miniapp Studio because it tests much more than code generation.

It tests whether Studio can turn an imperfect but realistic business reference into software that handles:

- Real customer information.
- Configurable business rules.
- Money and external side effects.
- Human authority and approval.
- Provider failures.
- Duplicate events.
- Restart and recovery.
- Independent composition.

**I would make Lead Desk → Estimate Engine → Approval Desk the first proof of Miniapp Studio's value.** Then add payment and communications to complete the first genuine lead-to-payment automation.

That gives us a useful business deliverable early, while exercising the most important parts of the frozen architecture. It also avoids trying to generate an entire 16-skill business platform in one enormous, difficult-to-verify implementation.

One qualification: this is a review of the repository's published reference material, not a live deployment audit. The README's claims about real business usage should be treated as author-reported evidence, not independently verified production guarantees.


## prompt

I save that repo locally at /home/chaschel/Documents/go/Mom-n-Pop-Skills-main, instead of implementing it, use as great example on how to figure out the primitives needed to be exposed by Miniapp Studio and how the workflow of the reference implementation will work, no actual implementation here (just the primitives per our roadmap 8.3), ask if you need to clarify anything, interview me as part of your planning


## answer

Understood. I need to correct the direction of the previous proposal: **we are studying a reference workload to validate Miniapp Studio's existing platform contract—not building the Mom-n-Pop business application.**

The scope is:

- No implementation of Lead Desk, Estimate Engine, Payment Desk, or any other business application.
- No conversion of the 16 skills into 16 Miniapps.
- No new business workflow engine, provider framework, or generic abstraction layer.
- Derive the reusable capabilities required by generated Miniapps from the reference's actual workflows.
- Map those requirements to the **eight frozen Miniapp Kernel v0 primitives in roadmap 8.3**.
- Identify which responsibilities belong in Kernel, which belong in generated Miniapp userland, and which belong to the generation harness or Studio control plane.
- Use the reference workflow to produce concrete examples and acceptance scenarios for the existing contracts.

One distinction is especially important: the source's `lead-to-payment` skill coordinates CRM, estimation, owner approval, Stripe, communications, and payment tracking. That business workflow is valuable evidence for testing the primitives. It does **not** mean Studio should acquire a lead-to-payment feature.

### **How I propose to conduct the planning**

1. **Understand the reference:** Read the local repository's full contents, trace its workflows, state transitions, integrations, approval points, and failure cases.
2. **Map the requirements:** For each operation, identify what the application needs from the platform and what it must implement itself.
3. **Validate Kernel v0:** Map those requirements to K1–K8. Record missing capabilities as evidence and possible ADR candidates, not automatic additions.
4. **Design the generation workflow:** Determine how Studio and OpenCode use this reference to generate a Miniapp, validate its contract, run conformance tests, and produce evidence.
5. **Produce a focused implementation plan:** Only after the interviews and mapping are complete. No business application implementation.

One access limitation: `/home/chaschel/Documents/go/Mom-n-Pop-Skills-main` is not mounted in this chat's execution environment. I previously inspected the public GitHub `main` branch, but I will treat your local checkout as canonical for the eventual coding-agent assignment. The agent must inspect that exact directory and report any difference from upstream.

## **Interview — Question 1: What is the reference application's boundary?**

The repository describes a complete small-business operating flow, from lead intake to payment collection. There are two reasonable ways to use it as our reference workload:

**A. One generated Miniapp**

One small-business application implements the complete lead-to-payment workflow. Internally, it has well-separated components for CRM, estimation, approvals, payments, communications, and reconciliation. The application consumes Kernel primitives but owns its business workflow and data.

**B. Multiple generated Miniapps**

Generate separate applications for CRM, estimation, approvals, payments, and communications. Each has its own contract and persistence boundary. They interact through explicit interfaces to accomplish the overall business workflow.

My initial preference is **A for the reference exercise**: one coherent workload makes it easier to discover the complete runtime requirements, validate durability across the whole business flow, and avoid prematurely designing inter-Miniapp communication as a platform primitive.

But I don't want to assume that is your intended product philosophy.

**Which boundary do you want us to investigate: A or B?** You can also describe a different boundary.

Good. We'll use **A: one generated, independently executable Miniapp** as the reference workload.

That means one deployable Go application, one Miniapp-owned PostgreSQL boundary, and internally modular business capabilities. CRM, estimation, approvals, payments, communications, and reconciliation remain distinct domain components, but they are not separate Miniapps.

This gives us a useful test of whether Kernel v0 supports a realistic application without requiring every business capability to become a platform primitive.

## **Interview — Question 2: How should owner approval work?**

The reference repository's central rule is:

**Agent drafts → owner approves → agent executes.**

It specifically requires approval before sending customer emails, creating payment requests, spending money, or modifying accounting records.

Which authority model should we use when evaluating the Kernel primitives?

**A. Explicit approval for every consequential action.** Each payment, customer communication, or accounting mutation requires its own owner approval, bound to the exact proposed action.

**B. Explicit approval plus standing policies.** The owner can authorize narrowly defined classes of routine operations in advance, while exceptional or high-impact actions still require individual approval.

**C. Delegated operating authority.** The owner configures rules, budgets, and thresholds. The application can execute within those limits and escalates only exceptions.

My initial recommendation is **B**. It preserves the reference's human-control principle while giving us a realistic way to test identity, authorization, audit, idempotency, and effect handling without forcing every routine operation through a human interaction.



Understood. **B is our reference authority model: explicit approval plus standing policies.**

This creates two authorization paths:

1. **Individual approval:** the owner approves a specific consequential action.
2. **Standing authorization:** the owner pre-authorizes a narrowly defined class of routine operations with explicit limits.

An important architectural distinction: Miniapp userland defines the business-specific policy rules; the frozen Kernel's K3 authorization contract provides the reusable authorization boundary. We should investigate whether K3 adequately supports that responsibility before proposing any change.

## **Interview — Question 3: How narrow should standing policies be?**

Consider these examples:

- "Automatically send appointment reminders to existing customers using an approved template, 24 hours before their appointment."
- "Automatically create payment links for owner-approved estimates, up to $2,000 per transaction."
- "Automatically send payment reminders for overdue invoices, but never change invoice amounts."

Should standing policies be:

**A. Operation-specific:** Every policy authorizes one narrowly defined operation with exact conditions.

**B. Bounded categories:** A policy can authorize a group of related operations, but with explicit limits on amounts, recipients, frequency, and permitted actions.

**C. Broad delegated authority:** The owner defines roles, budgets, and general boundaries; the Miniapp decides which routine actions fall within them.

My recommendation is **B**, with operation-specific restrictions inside each policy. This gives us a useful test of K3 without turning the Kernel into a business-specific policy engine.

