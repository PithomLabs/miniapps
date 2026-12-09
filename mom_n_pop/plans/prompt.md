One important distinction emerged from the roadmap materials: **Class A–D are execution-semantics categories, not risk levels.** The reference Miniapp should exercise all applicable classes without incorrectly assigning one class to the entire application.

The plan must use these definitions:

| Class | Meaning             |
| ----- | ------------------- |
| A     | Synchronous         |
| B     | One-shot background |
| C     | Bounded batch       |
| D     | Durable workflow    |

Risk (`none`, `read`, `draft`, `reversible`, `irreversible`), trust (`dry-run`, `confirm`, `autonomous`), and placement (`local`, `sprite`, `machine`, `hybrid`) are independent axes. The agent must verify the precise classification granularity against the actual type definitions, validator, and admission implementation.

Here is the coding-agent prompt.

# Planning Assignment: Mom-n-Pop Reference Workload — Miniapp Studio Primitives and Class A–D Enablement

## Role

Act as the Principal Platform Architect for Miniapp Studio.

Your assignment is to produce an implementation plan that uses the Mom-n-Pop-Skills repository as a realistic reference workload to determine:

1. What reusable platform/framework primitives Miniapp Studio must expose to generated Miniapps.
2. Whether the existing frozen Miniapp Kernel v0 primitives are sufficient.
3. Whether the current Miniapp framework, SDK, specification, runtime, validator, and admission process can correctly support application workflows across execution Classes A–D.
4. What generation workflow allows a local OpenCode coding agent to produce robust, rails-guarded Miniapps using those capabilities.
5. What changes, if any, are required to make this possible within the ratified roadmap 8.3 architecture.

**This assignment is planning only. Do not implement the Mom-n-Pop application or any other business application. Do not implement platform primitives.**

Produce a concrete, evidence-based implementation plan for Owner review.

---

## 1. Reference repository

The local reference repository is the canonical input:

`/home/chaschel/Documents/go/Mom-n-Pop-Skills-main`

Use this exact local checkout. Do not substitute GitHub `main` or assume it is identical to the local version.

Inspect the complete repository:

- README and license.
- All 16 `skills/*/SKILL.md` files.
- All reference documents.
- All executable scripts.
- Examples.
- Environment/configuration examples.
- Cross-skill references and dependencies.

Understand the repository's actual business operating pattern:

**Agent drafts → owner approves → agent executes.**

The repository is a reference implementation of a real-world small-business automation operating model. It is not an implementation specification to copy mechanically. Its scripts, business rules, provider integrations, and operational assumptions are evidence to analyze.

Preserve its MIT licensing and source attribution in the planning artifacts where relevant.

Do not assume its example rates, fake customer details, credentials, or provider configuration are production requirements.

## 2. Reference application boundary — one Miniapp

The agreed reference model is **one independently executable Miniapp**, not 16 separate Miniapps.

Treat the business capabilities as internal modules of one generated Go application:

- Lead intake and CRM.
- Estimation and pricing.
- Owner approvals and policy evaluation.
- Payments and invoices.
- Customer communications.
- Marketing.
- Accounting and financial analysis.
- Construction/field-service coordination.
- Operational reporting and owner-facing guidance.

These are reference workload capabilities, not a requested set of Studio products or separate deployables.

The generated application is intended to demonstrate that a single Miniapp can compose several business capabilities while consuming a bounded set of platform primitives.

Do not introduce inter-Miniapp communication as a requirement for this exercise.

Do not build the application.

## 3. Existing architecture is authoritative

Read and follow:

- `plans/roadmap8.3.md` — frozen architecture and product boundary.
- `plans/roadmap8_plan.md` — companion implementation plan and carried-forward conditions.
- `plans/mode.md` — local-first modes, execution classification, and framework admission principles.
- `spec/types.go` — existing Miniapp specification and classification types.
- `spec/validate.go` and related validation/admission implementation.
- Existing Miniapp framework, SDK, examples, and tests.
- `docs/DBOS.md` and ADR-001.
- Relevant implementation cards, status reports, and prior architectural decisions.

Inspect actual code and tests. Do not rely exclusively on documentation or prior assistant summaries.

### Frozen architecture

Preserve the roadmap 8.3 architecture:

- Three planes: Studio control plane, coding-agent generation plane, and delivered Miniapp data plane.
- Two orchestration loops: Studio's durable outer loop and the harness's native inner reasoning loop.
- Studio is a software-development and DevOps platform, not a business-process runtime after handoff.
- Generated Miniapps are deterministic Go programs and do not run an autonomous reasoning loop by default.
- Miniapp userland owns domain behavior, business workflows, provider adapters, credentials, and provider-specific reconciliation.
- Kernel v0 is a closed, versioned Go library with exactly eight primitives.
- Miniapps extend Kernel capabilities by composition, never by copying, forking, patching, or privately extending Kernel source.
- Miniapp-owned business data and runtime effects remain separate from Studio's authoritative control-plane state.
- The runtime contract, Kernel pins, conformance evidence, and named post-handoff operator remain mandatory.

Do not reopen these decisions.

## 4. Kernel v0 — perform an evidence-based sufficiency assessment

The eight frozen Miniapp-facing primitives are:

| ID | Primitive                                  |
| -- | ------------------------------------------ |
| K1 | Workload/platform identity context         |
| K2 | Tenant context                             |
| K3 | Miniapp-local grant/authorization contract |
| K4 | Miniapp audit/evidence sink                |
| K5 | Effect journal/ledger                      |
| K6 | Business-operation idempotency             |
| K7 | Typed retry/backoff                        |
| K8 | Miniapp effect receipts                    |

Assess the reference workload against each primitive.

For every relevant capability, establish:

- Which primitive it needs.
- What public contract it consumes.
- What the primitive guarantees.
- What the Miniapp must implement in userland.
- What persistent state is required.
- What failure/recovery behavior is expected.
- What conformance tests prove correct use.

Be precise about the boundary.

For example:

- Kernel K3 is a reusable local authorization contract, not a generic business policy engine.
- Business-specific standing policies, thresholds, approval rules, proposal contents, and business lifecycle semantics belong in the Miniapp.
- Kernel K5–K8 provide generic effect-safety mechanics; provider-specific operation reconciliation belongs in the Miniapp.
- Provider clients, OAuth flows, secret management, and endpoint-specific behavior are not Kernel primitives.

The reference workload must not be used to justify expanding Kernel v0 merely because a capability appears useful.

If a genuine gap is found, classify it as one of:

1. Existing Kernel primitive is sufficient but documentation/example coverage is missing.
2. Existing primitive is sufficient but Miniapp userland must implement a composition pattern.
3. A missing Miniapp framework/runtime capability is required outside Kernel v0.
4. A genuine proposed Kernel contract change requiring the formal §3.7.6 ADR and Owner-ratification process.
5. An existing implementation or admission defect.
6. A reference-specific business capability that must remain in userland.

For category 4, document the evidence, alternatives, and consequences. Do not implement or presume approval.

## 5. Execution Classes A–D — make all categories usable

The objective is to enable generated Miniapps to use the existing execution categories correctly.

Use the authoritative definitions and verify them from the repository:

- **Class A:** synchronous execution.
- **Class B:** one-shot background execution.
- **Class C:** bounded batch execution.
- **Class D:** durable workflow execution.

Execution class is not a risk scale.

The other classification axes are independent:

**Risk**

- none
- read
- draft
- reversible
- irreversible

**Trust**

- dry-run
- confirm
- autonomous

**Placement**

- local
- sprite
- machine
- hybrid

Inspect the actual contracts and establish the classification granularity. In particular, reconcile any differences between:

- `CapabilityOp.ExecutionClass` in `spec/types.go`.
- Workflow definitions and their triggers.
- Per-operation execution behavior.
- The execution-class language used by `plans/mode.md`.
- Validator and runtime/admission enforcement.

Do not silently assume that an entire Miniapp has one execution class. Determine whether its individual workflows, operations, or other execution units can carry distinct classes and whether the current schema enforces that consistently.

The single Mom-n-Pop reference Miniapp should exercise all applicable execution classes within its internal capabilities.

### Required classification exercise

Analyze real workflows from the source and classify them based on actual temporal and execution behavior.

Use representative examples such as:

- Synchronous input validation and CRM lookup.
- Synchronous pricing calculation.
- One-shot inbound notification or background polling.
- One-shot payment-status check.
- Bounded import or reconciliation batch.
- Large but bounded marketing or customer-record batch.
- Owner-approval wait.
- Lead-to-payment lifecycle.
- Payment effect execution and uncertain-result reconciliation.
- Durable follow-up or externally dependent workflow.

Do not assign classes based on names or apparent business importance.

For every classification, explain:

- Why that class is correct.
- What execution contract is needed.
- Whether the operation has a wait, retry, batch, or recovery boundary.
- Which durable state is necessary.
- What would make the classification incorrect.
- How the framework detects and rejects a mismatch.

A durable human wait must not be disguised as a synchronous call or one-shot background job. A bounded batch must not conceal an unbounded workflow.

### Class D and DBOS

Follow ADR-001 and `docs/DBOS.md`.

The default should remain the established Postgres-native durable execution design. DBOS is not the default merely because a workflow is durable.

For any Class D slice, assess the established durable requirements:

- Operation journal/outbox.
- Idempotency.
- Leases/fencing.
- Restart recovery.
- UNKNOWN quarantine.
- Provider Describe/list reconciliation.
- Durable wait and resumption.
- Concurrency and cancellation behavior.

Only recommend DBOS where the documented ADR-001 test is satisfied with evidence. Do not introduce another workflow engine.

## 6. Reference authority model — incorporate agreed decisions

The reference workload uses explicit approval plus standing policies.

The agreed model is:

- Consequential actions may require individual owner approval.
- The owner may establish bounded-category standing policies for narrowly defined routine operations.
- Standing policies must specify enforceable boundaries and conditions.
- Only the business owner may create, activate, modify, or revoke standing policies.
- An agent may recommend a policy change, but cannot activate it or grant itself additional authority.

Analyze this as a workload requirement.

Determine how these responsibilities map to:

- Kernel K3's local grant/authorization contract.
- K4 audit/evidence.
- K5–K8 for consequential effects.
- Miniapp-owned policy data, approval records, and business rules.
- Manifest/runtime declarations and admission evidence where relevant.

Do not turn these decisions into a new Kernel policy engine.

Do not assume unanswered details about revocation, in-flight actions, or exceptional approval semantics. Record them as specific business-level design decisions only if they materially affect the implementation plan. Do not interrupt the planning task with routine questions.

The framework must never interpret an agent recommendation as authorization.

## 7. Determine the platform primitives and developer-facing surface

The main output is a reusable primitive and framework-surface assessment.

Identify what a coding agent must be able to consume when generating a Class A, B, C, or D Miniapp.

Investigate and map these areas:

### A. Miniapp specification and manifest

- Application identity and metadata.
- Business capability declarations.
- Workflow and operation declarations.
- Class/risk/trust/placement classification.
- External dependencies.
- Permissions and connector requirements.
- Limits and budgets.
- Data ownership and tenant boundaries.
- Kernel primitive selections and version pins.
- Runtime contract.
- Human approval and operator requirements.

Establish which are already represented, which are incomplete, and which are merely advisory.

### B. Go framework and SDK

Identify existing public Go APIs and the smallest additional surface, if any, required for generated applications to consume the frozen contracts safely.

Do not invent a large abstraction catalog.

### C. Admission and validation

Determine how generated code is validated against its declared behavior.

Inspect current mechanisms for:

- Class declaration versus actual execution behavior.
- Risk/trust compatibility.
- Placement constraints.
- Effect and idempotency requirements.
- Kernel conformance.
- Prohibited imports and paths.
- External dependency allowlisting.
- Compilation and test evidence.
- Runtime contract completeness.
- Class D durability requirements.
- Dry-run and fixture behavior.

Document whether the admission step can actually reject unsafe or inconsistent applications, instead of merely checking manifest fields.

### D. Execution runtime

For each class, identify the applicable runtime contract and what must be provided by the Miniapp framework versus userland.

### E. Durable behavior

Explain the exact boundary between Studio control-plane durability and Miniapp runtime durability.

Do not conflate Studio's approval/implementation/deployment workflow with the generated Miniapp's business workflow.

### F. Developer experience

The intended baseline is local-first Prompt → Go Miniapp using local OpenCode.

The agent writes Go code against the framework, including manifest, tests, and fixtures. The framework provides deterministic validation/admission.

The plan may discuss other work modes from `plans/mode.md`, but do not expand the initial implementation scope unnecessarily.

The agent should have access to a repeatable validation loop:

Generate → Validate → Read precise failures → Correct → Test → Validate again.

Do not assume a user-facing Studio UI is required.

Taskfile-first development, build, testing, and verification remain important.

## 8. Required end-to-end reference workflow analysis

Trace the source's `lead-to-payment` flow in detail.

Model its behavior without implementing it:

Inbound lead → CRM record → estimate → owner decision → payment request → customer message → payment result → CRM update.

Identify:

- Synchronous steps.
- One-shot background tasks.
- Bounded batches.
- Durable waits and workflows.
- Consequential effects.
- Approval checkpoints.
- Standing-policy opportunities.
- External provider boundaries.
- Business state and effect state.
- Restart/retry/reconciliation requirements.
- Evidence and audit requirements.

Produce a sequence diagram or equivalent structured flow where useful.

The purpose is to expose what the framework and Kernel must support, not to produce the business application's architecture or source code.

## 9. Required deliverables

Write a focused implementation plan under the Miniapp Studio repository's existing `plans/` conventions. Choose a descriptive filename such as:

`plans/mom_n_pop_primitives_plan.md`

Respect existing repository naming conventions if a better-fitting location is evident.

The plan must contain:

### 1. Executive assessment

State whether the existing eight Kernel primitives appear sufficient for the reference workload and whether the current framework can express all four execution classes. Separate findings from unverified assumptions.

### 2. Reference workload map

Inventory the reference capabilities and their workflow dependencies. Show why one generated Miniapp is an appropriate test workload.

### 3. Class A–D execution matrix

For every meaningful workflow slice, provide:

- Workflow/operation.
- Class.
- Risk.
- Trust.
- Placement.
- Reason for classification.
- Required runtime contract.
- Required Kernel primitives.
- Required durable state.
- Admission checks and tests.

### 4. Primitive traceability matrix

Map every requirement to:

- Existing Kernel v0 primitive or existing framework surface.
- Miniapp userland responsibility.
- Studio/generation-plane responsibility, if any.
- Identified gap.
- Proposed work item.
- Acceptance evidence.

### 5. Framework and admission gap assessment

Identify concrete gaps in specification, SDK, validator, admission, runtime, fixtures, conformance tests, or Taskfile developer experience.

For each gap, cite the actual local source files and symbols/line ranges.

Distinguish a genuine implementation gap from missing examples or documentation.

### 6. Proposed developer workflow

Describe how local OpenCode would generate this reference Miniapp using the exposed framework surface, how the framework would validate it, and what the user would review.

The user should see a clear application summary, its class/risk/trust/placement axes, external dependencies, approval requirements, and limits.

### 7. Implementation work breakdown

Create a dependency-ordered set of bounded implementation work units.

Each work unit must include:

- Purpose.
- Existing code to reuse.
- Files/packages likely affected.
- Scope and exclusions.
- Dependencies.
- Exact acceptance criteria.
- Tests and verification tier.
- Evidence artifact.
- Risks and rollback/containment.

Keep work focused on reusable Studio/Framework/Kernel-consumer capabilities. No business application implementation.

### 8. ADR and escalation candidates

Identify only genuine architectural or Kernel contract changes.

Do not describe ordinary userland or framework implementation gaps as new Kernel primitives.

Any Kernel addition must be explicitly marked as blocked pending the full roadmap 8.3 §3.7.6 ADR and Owner ratification.

### 9. Phased implementation recommendation

Prioritize the smallest work sequence that enables local OpenCode to generate and validate a Miniapp with meaningful Class A–D coverage.

Avoid broad redesign or speculative future modes.

### 10. Acceptance and adversarial verification

Define how to demonstrate:

- Correct class classification.
- Rejection of mismatched class declarations.
- Independent risk/trust/placement enforcement.
- Safe dry-run and fixture behavior.
- Correct approval and standing-policy boundaries.
- K1–K8 conformance.
- Durable Class D waits and restart recovery.
- Correct Class C boundedness.
- Idempotent Class B execution.
- Synchronous Class A behavior.
- No unauthorized side effects.
- No Studio dependency after handoff.
- No Kernel duplication or private imports.

Distinguish what can be proven locally from what requires external live infrastructure.

---

## 10. Planning discipline and restrictions

This is a plan-writing assignment.

You may inspect files, tests, manifests, schemas, source, and existing documentation. You may run read-only inspection commands and non-mutating checks if necessary to understand actual state.

You must not:

- Implement the Mom-n-Pop business application.
- Generate a working business Miniapp.
- Implement or modify Kernel primitives.
- Modify the Miniapp framework, SDK, validator, runtime, or admission code.
- Add migrations or change database state.
- Create provider integrations or credentials.
- Modify live infrastructure.
- Commit or push.
- Perform destructive Git operations.
- Replace or overwrite existing plans.
- Reopen ratified architecture decisions without concrete evidence of a defect.

Preserve all existing uncommitted work.

Do not create a series of plans and reviews. Produce one coherent implementation plan with traceable evidence.

Do not repeatedly ask the Project Owner for routine decisions. Use the agreed reference boundary and authority model. Document genuinely unresolved decisions instead of stalling.

If the local reference checkout or target repository cannot be accessed, report the exact blocker. Do not silently substitute a different source.

## 11. Final response

When the plan is written, report:

1. Exact plan path.
2. Whether Kernel v0 is sufficient for the reference workload.
3. Whether Class A–D are all supported by the existing framework, partially supported, or unsupported.
4. The most important framework/admission gaps.
5. The recommended first implementation work unit.
6. What was inspected and what could not be verified.

Do not implement anything.

**Success means Miniapp Studio has a credible, evidence-backed implementation plan for exposing the right reusable capabilities and enabling local OpenCode to generate rails-guarded Miniapps across Classes A–D. The Mom-n-Pop application itself remains only the reference workload.**

The critical safeguard in this prompt is that it asks the agent to distinguish **Kernel primitives (frozen K1–K8)** from **framework/admission capabilities**. It should not turn every missing SDK or validator feature into a ninth Kernel primitive.