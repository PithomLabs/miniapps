Use this prompt with the coding agent. I recommend making this a **forensic, read-only audit first**. The agent must establish exactly what previous PRs introduced before attempting to relocate or refactor anything.

# Task: Forensic Role Ownership Audit — Previous Pull Requests and Code Placement

## Objective

Conduct a comprehensive audit of the previous pull requests, their commits, and the current repository to determine whether Role 2b/Core implementation code has been placed in Role 2a, whether Role 2a code has been placed in Role 2b, and whether any files mix responsibilities belonging to both roles.

The goal is to establish and enforce clear, permanent code ownership boundaries.

**Every implementation must reside in the correct role-specific location. Shared contracts must remain in the shared contracts area. Neither runtime may absorb the responsibilities or authority of the other.**

This is an investigation and reporting task only. Do not modify code.

## 1. Repository and baseline

Repository: `PithomLabs/miniapps`

Canonical workspace: `/home/chaschel/Documents/go/miniapps/`

Expected baseline from the P4 execution instructions:

`main` at `7f9e8a1`

First establish the actual repository state:

- Verify the repository, remotes, current branch, working tree, and HEAD.
- Verify whether `7f9e8a1` is an ancestor of the current HEAD.
- Identify relevant branches and tags.
- Establish whether the local repository and GitHub history agree.
- Do not silently change branches or reset the working tree.

The owner-locked directory structure is:

```
miniapps/
  contracts/
  distance-agent-2a/       # Role 2a
  distance-agent-2b-ui/    # Role 2b/Core and operator UI
  plans/
```

The existing `distance-agent-2b-ui/` directory is intended for Role 2b/Core and UI work. Do not interpret the `ui` suffix as permission to put Core authority inside UI packages.

Consult the latest approved architectural documents and decisions, particularly:

- Distance Miniapps technical handbook.
- Distance Plan v3.
- Distance Plan v4.
- P0-8 inventory.
- Any subsequent approved amendments, ADRs, and owner decisions.

Reconcile conflicting documents using the latest explicit owner decisions. Do not invent architectural decisions.

## 2. Establish the definitive responsibility matrix

Use these ownership definitions when classifying every relevant file and change.

### Role 1 — Miniapp Studio

Owns the software authoring and governance lifecycle:

- Miniapp specification and approved plans.
- Approval and admission.
- Registration and deployment.
- Connector grants and revocation.
- Deployment evidence and provenance.
- Studio-level lifecycle and governance.

Do not accidentally classify Studio's coding agent as Distance Role 2a.

### Role 2a — Bounded conversational-agent runtime

Correct location: `distance-agent-2a/`

Owns:

- Bounded AI conversational loop.
- Model/provider invocation through approved Connectors.
- Prompt construction and conversation reasoning.
- Approved knowledge retrieval.
- Customer-language understanding and extraction.
- Tool selection and argument generation.
- Structured business-action proposals.
- Agent-side Core API client.
- Agent-side callback emission.
- Per-turn execution and usage reporting.
- Agent runtime evaluations.

Role 2a must NOT own:

- Direct PostgreSQL access or authoritative database persistence.
- Transactional inbox/outbox.
- Durable workflow scheduling or worker authority.
- Business authorization.
- CRM/calendar/payment credentials.
- Booking execution.
- Authoritative idempotency and effect records.
- Conversation generation ownership or fencing decisions.
- Budget enforcement.
- Durable reconciliation and audit receipts.

Role 2a is a bounded conversational agent, not a general-purpose coding agent or an autonomous business authority.

### Role 2b — Deterministic business authority and durable Core

Correct location: Core implementation under `distance-agent-2b-ui/`.

Owns:

- Business domain models and authoritative database access.
- Contacts, conversations, messages, tickets and booking requests.
- Agent-run records and lifecycle.
- Transactional inbox/outbox and deduplication.
- Durable workflow and River worker integration.
- Stable run IDs, attempts, leases, deadlines and retries.
- Callback reception, validation, persistence and idempotency.
- Tool-call and effect records.
- Authorization at the point of effect execution.
- Booking hold, confirmation and expiry.
- CRM/webhook execution adapters.
- Generation fencing and human takeover correctness.
- Race-safe budget enforcement.
- UNKNOWN outcomes and reconciliation.
- Provider receipts, audit history and authoritative status projections.

Role 2b remains the sole authority for consequential business effects, even when Role 2a proposes those effects.

### Shared contracts

Correct location: `contracts/`

Owns shared, versioned public definitions:

- Agent runtime contracts.
- Tool schemas.
- Run-start and completion payloads.
- Callback schemas.
- Idempotency identities.
- Capability/envelope definitions.
- Generation/fencing semantics.
- Shared error and UNKNOWN semantics.
- Public API and compatibility definitions.

Shared contracts must not become a location for duplicated business logic or a second authorization implementation.

### Operator UI and edge adapters

Within `distance-agent-2b-ui/`, distinguish UI/edge code from Core code.

The UI:

- Reads authorized information through Core APIs.
- Issues narrow authenticated commands.
- Does not directly access the database.
- Does not independently authorize business effects.
- Does not possess agent or business-provider authority.

Inbound Slack ingress may perform signature verification, replay protection and request validation at the edge. However, durable event acceptance, deduplication, business-state changes and dispatch remain Core responsibilities.

A single directory may contain separate subcomponents, but that must never result in mixed authority.

## 3. Audit all previous pull requests

Inspect the relevant GitHub pull-request history and local Git history.

Include:

- Merged PRs.
- Closed but unmerged PRs.
- Open PRs.
- Draft PRs.
- PRs that were subsequently amended or superseded.
- Squash merges and cherry-picked commits.
- Changes that are now part of the current branch but originated in earlier PRs.

For each relevant PR, establish:

1. PR number, title and URL.
2. Source and target branches.
3. Author and status.
4. Head SHA and merge commit SHA, where applicable.
5. Files changed.
6. Relevant commit history.
7. Whether the changes are present in the current baseline.
8. Which architectural responsibility each changed file implements.

Do not classify a PR solely by its title, author, branch name or original directory.

Classify the actual implementation, file by file.

Also examine the current tree independently. A correct PR does not guarantee that subsequent changes have preserved the boundary.

## 4. Identify responsibility violations

Look particularly for the following patterns.

**Potential Role 2b code misplaced in Role 2a:**

- SQL queries, migrations or database repositories.
- Database connection configuration.
- Inbox/outbox persistence.
- River worker registration and lifecycle.
- Durable run scheduling.
- Callback persistence or deduplication.
- Booking execution.
- CRM mutation.
- Effect authorization.
- Generation/fencing enforcement.
- Budget enforcement.
- Provider reconciliation.
- Authoritative audit or receipt persistence.

**Potential Role 2a code misplaced in Role 2b:**

- LLM reasoning and agent-loop orchestration.
- Prompt-specific conversational logic.
- Model-specific conversation decision-making.
- Agent tool-selection reasoning.
- Customer-language interpretation.
- Model response construction.

**Potential cross-role leakage:**

- Role 2a importing private Role 2b implementation packages.
- Role 2b depending on the agent's internal reasoning implementation.
- Shared business logic duplicated across both roles.
- Model-generated output directly mutating authoritative business records.
- Unrestricted authority or credentials available to the agent.
- UI code bypassing the Core API.

Pay particular attention to files that combine multiple responsibilities. A file should not be considered correctly placed merely because part of its functionality belongs to the directory where it currently resides.

## 5. Produce a file-level ownership inventory

Create a comprehensive classification table.

Required columns:

| Field                  | Description                                                          |
| ---------------------- | -------------------------------------------------------------------- |
| File path              | Current repository path                                              |
| Origin                 | PR number and introducing commit                                     |
| Current responsibility | What the file actually implements                                    |
| Correct owner          | Role 1, Role 2a, Role 2b, UI/Edge, Shared Contract or Infrastructure |
| Current placement      | Correct, incorrect or ambiguous                                      |
| Evidence               | Code-level justification                                             |
| Dependencies           | Important imports and architectural relationships                    |
| Recommended action     | Retain, relocate, split, refactor or investigate                     |
| Priority               | Critical, high, medium or low                                        |

Classify tests alongside implementation code. A test's ownership should normally follow the invariant it verifies.

Distinguish actual violations from legitimate cross-role integration tests.

## 6. Evaluate the P4 implementation specifically

P4 is Core durability and effects. It belongs to Role 2b.

Review all previous PRs and changes related to:

- Transactional inbox/outbox.
- River worker lifecycle.
- Idempotent callbacks.
- Run IDs and dispatch.
- Leases, retries and deadlines.
- Dead-letter and replay.
- UNKNOWN reconciliation.
- Booking and webhook adapters.
- Generation fencing.
- Race-safe budgets.
- PostgreSQL 18 failure and concurrency tests.

Determine whether any of this work was inadvertently implemented inside `distance-agent-2a/`.

Also determine whether the P4 implementation improperly depends on Role 2a internals.

P4 must remain operable and correct when the agent is unavailable, duplicated, delayed, restarted or returns an invalid response.

## 7. Recommend a safe remediation plan

For every misplaced or mixed-responsibility file, recommend:

- Current location.
- Correct destination.
- Whether the file should move intact or be split.
- Required interface changes.
- Required import/dependency changes.
- Required tests.
- Required migration or compatibility considerations.
- Whether Git history preservation is important.
- Whether any existing PR needs a follow-up correction.

Do not propose wholesale directory rewrites when smaller corrections are sufficient.

Do not duplicate an implementation simply to make both directories appear complete.

Preserve working, verified code and existing architectural decisions.

## 8. Required deliverables

Produce the following reports under `plans/role-ownership-audit/`:

1. `executive-summary.md` — overall findings and verdict.
2. `pull-request-inventory.md` — relevant PRs, commits and their implementation scope.
3. `file-ownership-matrix.md` — exhaustive file-level ownership classification.
4. `boundary-violations.md` — concrete architectural violations, evidence and severity.
5. `remediation-plan.md` — dependency-ordered correction plan.
6. `p4-role2b-assessment.md` — explicit assessment of whether P4 changes are correctly located and architecturally owned.

Every finding must reference actual files, PRs, commits, packages or tests. Avoid speculative accusations.

## 9. Audit restrictions

This is strictly an investigation task.

DO NOT:

- Modify or move implementation files.
- Refactor packages.
- Modify interfaces or contracts.
- Create commits.
- Push branches.
- Merge or close PRs.
- Rebase, cherry-pick or rewrite history.
- Delete branches.
- Change database schemas or data.
- Change secrets, credentials or deployment settings.
- Start P4 implementation work.

You may create the six audit reports described above.

Use existing repository and GitHub access where available. Follow the project's Taskfile-first and zero-CLI operating principles. Do not ask the owner to execute ordinary investigation commands.

If GitHub history or repository access is unavailable, explicitly identify the missing access and mark the relevant findings UNPROVEN. Do not pretend an incomplete history review is comprehensive.

## 10. Final acceptance criteria

The audit is complete only when:

1. All relevant historical PRs have been inventoried.
2. Current code has been classified independently of PR history.
3. Every relevant file has an explicit ownership classification.
4. Role 2a and Role 2b responsibilities are unambiguous.
5. Shared contracts are distinguished from implementation.
6. UI/Edge code is distinguished from Core authority.
7. All misplaced and mixed-responsibility implementations are identified.
8. P4 ownership and placement have been explicitly assessed.
9. A safe, non-destructive remediation plan exists.
10. All unknowns and access limitations are documented.

End with one of these verdicts:

- **PASS** — no structural role-ownership violations found.
- **PASS WITH REMEDIATIONS** — violations found, but their boundaries and correction paths are fully identified.
- **BLOCKED** — incomplete access or unresolved architectural ownership prevents a reliable conclusion.

The ultimate objective is not merely to organize directories. It is to ensure that the software architecture enforces the intended separation:

**Role 2a thinks, interprets and proposes. Role 2b owns durable truth, authorizes and executes. Role 1 governs the creation and deployment of both.**

Do not allow implementation convenience, PR history or shared deployment infrastructure to blur these boundaries.

**My recommendation:** Do not authorize any file relocation or refactoring until this audit returns its file-level inventory. This prevents the agent from moving legitimate shared interfaces or integration tests merely because they appear in the wrong-looking directory. Afterward, we can authorize a narrowly scoped remediation phase based on actual evidence.