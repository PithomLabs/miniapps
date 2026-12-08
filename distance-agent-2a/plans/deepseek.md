# Prompt for Coding Agent — Next Sprint Scope Summary

## Role and mission

You are the sprint-planning agent for the Miniapp Studio repository. Your task is to produce a **single, authoritative summary of what must be implemented in the next sprint**, reconciling three workstreams that emerged from recent architecture review:

1. **Role separation** — distinguishing Studio-as-Authoring-MCP-Server from Studio-as-Embedded-Runtime (in two deployment modes).
2. **Authorization and declarative policy** — folding the Doorman and Custodian Kernel patterns into Studio's control plane.
3. **MCP streamlining** — reducing the MCP surface to authority transitions plus dynamic context reads, and moving the development iteration loop out of MCP.

You are **not implementing anything**. You are producing the sprint scope document that will become the execution source of truth for the sprint. The output is what a senior engineer or coding agent reads to know exactly what to build.

## Governing context — read in this order

Treat the following documents as authoritative inputs. Read them before forming any conclusions about scope.

**Primary sources (must read fully):**
- `docs/vision2.2.md` — canonical product vision and phased plan
- `docs/plan.md` v1 — implementation plan (Phases 0–4)
- `docs/todo.md` — live tracker with all V2P*-** work items
- `docs/todo_plan.md` — tracking workflow
- `docs/architecture.md` — Doorman and Custodian analysis (the source of the authorization/policy patterns)
- `docs/adr/` — any existing ADRs (0001–0003 at time of writing; Phase 0 ADRs may not exist yet)

**Secondary sources (consult for context only, do not re-litigate):**
- `docs/vision2.1.md`, `docs/vision2.md`, `docs/vision.md` — superseded; contradictions resolve to v2.2
- `docs/interface_consolidated_v3.md` — frozen Miniapp API contract
- `docs/DBOS.md` — ADR-001 selective adoption policy

**Repository inspection — verify, do not assume:**
- `mcp/` — current MCP server, tools, transports, auth
- `approve/` — approval ceremony, binding, owner check
- `admit/` — admission validation
- `kernel/` — K1–K8 execution contracts
- `t1/` — T1 catalogue
- `store/migrations/` — SOS schema
- `secrets/`, `dbenv/` — credential custody
- `cmd/studio/` — CLI entry points
- `skills/catalog/` — existing skill seed
- `fly/` — Fly adapter surface
- `docs/evidence/` — evidence register
- `.agents/skills/studio-ops/` — operational skills

If any file cited above does not exist, note that explicitly in the deliverable. Do not silently substitute.

---

## Sprint scope — what the summary must cover

The sprint summary must address all three workstreams below. These are not optional; each must have a concrete section with decisions, not just discussion. Where a decision requires owner input, mark it explicitly rather than deciding unilaterally.

### Workstream A — Role separation (Role 1 vs Role 2a vs Role 2b)

The sprint must produce clarity on three distinct entities that have been conflated under "Studio":

| Entity | What it is | Where it runs | MVP scope |
|---|---|---|---|
| **Studio-as-Authoring-Server (Role 1)** | Custodian-style MCP server that guides the coding agent to produce validated, deployable miniapps | Local (MVP) or Fly Machine (hosted later) | **In MVP** |
| **Studio Framework embedded in Sprite (Role 2a)** | A miniapp whose runtime behavior *is* an AI agent loop (Doorman-shaped) | Fly Sprite | **Deferred post-MVP** |
| **Studio Framework embedded in Machine (Role 2b)** | A miniapp that is a standard service — HTTP endpoint, worker, or both | Fly Machine or any production runtime | **In MVP** |

For each of the three, the summary must specify concretely:

- **Purpose** — one-sentence statement of what it does.
- **Authority scope** — what it is permitted to decide or execute.
- **Credential model** — how it accesses external providers.
- **Deployment substrate** — where it runs and why that substrate (not an alternative).
- **Template needs** — what the Miniapp template must contain for this mode.
- **Validators needed** — what validation gate ensures this mode is correctly built.
- **Post-deploy lifecycle** — what responsibility (if any) Role 1 retains after handoff.
- **What does NOT apply to it** — explicit exclusions to prevent scope creep.

The summary must explicitly record the **handoff boundary**: what Role 1 produces and what Role 2 consumes, and where Role 1's authority ends.

**Critical clarity required:** The MVP's two golden intents (document summarizer, Slack notifier) are **Role 2b** miniapps. The summary must confirm this and cite the reasoning. Role 2a is deferred unless a golden intent specifically requires agent-runtime behavior, which neither does.

### Workstream B — Authorization and declarative policy

The sprint must fold the Doorman and Custodian patterns into Studio's control plane. These are **additive disciplines**, not architectural changes — no frozen contract reopens, no new primitive is introduced. The sprint summary must address each of the following:

**B1 — Declarative per-project policy files.** Studio must have a single operator-owned `policies/<project>.json` schema (versioned in SOS) that declares: allowed MCP tools, permitted execution classes, capability envelope, approval requirements per approval type, validation sandbox policy (egress allowlist, golden checkpoint, privileges profile, resource caps), model allowlist, and degraded-mode behavior. The policy file is loaded by Role 1 at project registration and enforced consistently across every MCP tool. The summary must specify the schema shape and the enforcement point.

**B2 — Five-layer proposal pipeline.** Every MCP write tool must follow the same internal shape:

1. **Propose** — schema-validated request from the caller
2. **Channel** — auth, scope resolution, tool allowlist (from policy file)
3. **Decide** — policy evaluation: allow / deny / escalate
4. **Execute** — per-action-type executor (DB write, validator run, provider adapter)
5. **Receipt** — hash-chained audit event at each stage transition

No tool may hand-roll its own pipeline. The summary must specify the shared helper structure and enumerate which existing tools already follow this (likely none fully) and which need refactoring.

**B3 — Hash-chained audit ledger.** `audit_events` gains `prev_hash` and `this_hash` columns. A new `studio.audit.verify` tool walks the chain and reports validity. Periodic Merkle roots published to a separately-hardened table or signing service. The summary must specify the schema change (migration), the verification tool, and the test that proves tamper detection.

**B4 — Two-track credential custody.** This is the correction the plan must record explicitly:

- **Track A (Role 2a, Sprites):** connector gateway. Provider credentials stay in Fly's vault; Sprites never see the token; the gateway injects at request time. Strongest custody.
- **Track B (Role 2b, Machines):** app-scoped env-var secrets. Studio Core mints derived per-miniapp credentials, calls `fly secrets set` against the miniapp's own Fly app (one-app-per-miniapp is a hard invariant), records the audit event (names and digests only, never values), and never persists the derived secret. Rotation is an explicit `studio secrets rotate` operation. The miniapp *does* see its token in `os.Getenv` — this is a weaker custody model than Track A and must be documented as residual risk with mitigations: app-per-miniapp isolation, derived credentials, secret-exfiltration validator, `fly secrets list` returns names+digests only.

The summary must state explicitly: **there is no Sprites-connector equivalent for Fly Machines**, and Track B's guarantees are bounded by this fact. A sidecar-proxy option (Track C) exists as a deferred Phase 5+ alternative for high-assurance Miniapps and must be named in the anti-bloat register.

**B5 — Degraded-mode fail-closed matrix.** When a subsystem is unavailable, the platform must fail closed, not fail open. The summary must enumerate at minimum: approval surface offline → protected operations deny; validator suite incomplete → status is INCOMPLETE, never PASS; policy file unreadable → all protected operations deny; Neon unreachable during deploy → halt with typed error; agent-supplied field contradicts stored state → deny with `conflict`; local toolkit version mismatch → submission refused at `code.register`. Each row must have a planned test.

**B6 — Validation sandbox with egress lockdown.** Validation of generated/untrusted code runs in a disposable sandbox with: DNS-level egress allowlist (Go registries, GitHub, provider domains as approved), `noNewPrivileges`, resource caps, and a golden checkpoint restored per validation run. The summary must specify the sandbox policy file, the golden checkpoint identity, and the malicious-`go.mod` test that proves credentials are unreachable.

**B7 — Classifier signals are not access control.** If any classifier (Jev-style or LLM-based) is used to score proposals, it is one input among deterministic policy rules — never the authority. The summary must state this explicitly and cite the Doorman gap ("Jev is a classifier, not access control").

### Workstream C — MCP streamlining

The sprint must record the decision that **the development iteration loop moves out of MCP** and the MCP surface narrows to authority transitions plus dynamic context reads. The summary must specify:

**C1 — The reduced MCP write surface** (~10 tools, not 15+):

```
intent.submit           plan.submit           approval.request
approval.status         code.register         validate.run
validate.details        pr.prepare            deploy.request
handoff.get
```

Any new write tool proposed in future must be justified as a new **authority transition** — rare — or rejected. Iteration-oriented tools are not allowed.

**C2 — Dynamic context as MCP resources** (~5):

```
studio://project/{id}/state      — the session resume entry point
studio://project/{id}/audit      — provenance stream
studio://budget/{project-id}     — spend and caps
studio://contracts/api-v3        — static contract, discoverable via MCP
studio://contracts/kernel-summary — static
```

The first three are **load-bearing** — they are the only way to reconstruct context after a session restart. The last two are convenience; agents that can read local files should prefer the `studio setup`-installed copies.

**C3 — Static framework content moves to local artifacts.** `studio setup` installs: framework contracts (`contracts/*.md`), skill procedures (`skills/*/SKILL.md`), template scaffolds, and local validator binaries. All versioned and hash-verified by `studio doctor`. The agent reads these natively — no MCP round-trip needed. Skill *citations* in `intent.submit` and `plan.submit` remain provenance-only (unchanged).

**C4 — Local advisory validator.** New `studio validate-local` CLI runs the same binaries as `validate.run` against the agent's working directory. Results are **advisory only** — never an audit artifact. Studio's `validate.run` re-runs them against Studio's own immutable snapshot and produces the canonical verdict. The summary must state this distinction unambiguously and specify the parity test that proves local and authoritative results match (mismatches are tooling bugs).

**C5 — Deprecation of `skill.get` / `skill.list` MCP tools.** Mark deprecated but retain for one major version (D2 migration discipline). Replacement: local `SKILL.md` files installed by `studio setup`. The MCP tool remains available for harnesses that cannot read local files, but is no longer the primary path.

**C6 — Session resumption via `project.state` alone.** Phase 1 exit must prove: kill the Studio process mid-flow, restart, reconnect the agent, and resume correctly with one `project.state` read and no conversational memory. This is the "MCP is load-bearing for dynamic context" proof.

**C7 — Metric shift.** Track **authoritative transitions per miniapp** (target: 6–9 for Class A, 7–10 for Class B) and **dynamic resource reads per session** (target: 1–5 at start, 1–3 at end) as the sprint's success metrics. Replace "MCP calls per miniapp" as the overhead measure — that metric was measuring the wrong thing.

---

## Deliverable specification

Produce a single file: `docs/sprint-next-scope.md` (or the repo's established sprint-scope path if one exists — check `docs/` and `plans/` conventions first).

The document must contain:

1. **Executive summary** (≤½ page) — the three workstreams, the MVP boundary, the metric shift in one paragraph each.
2. **Workstream A** — Role separation with a table per role (2a, 2b, Role 1) covering all nine characteristics listed in the Workstream A section above.
3. **Workstream B** — authorization and declarative policy, with one subsection per B1–B7, each stating: what exists today (cite files), what must change, the acceptance criterion.
4. **Workstream C** — MCP streamlining, with one subsection per C1–C7, each stating: what changes, the rationale, the migration path, the metric or test that proves it.
5. **Coverage matrix** — a table mapping each workstream subsection to a V2P*-** work item from `plan.md` v1, or noting that a new work item must be added (with proposed ID and justification).
6. **Out-of-scope** — explicit list of what is NOT in this sprint, with reasons (e.g., Role 2a, embedded agent loop, sidecar proxy, remote MCP, coarse-grained DAGs, Class C/D).
7. **Frozen contracts confirmation** — a short list confirming that no frozen contract reopens (K1–K8, API v3, T1, SG-1, OD-1, OD-2, approval-presence mechanism).
8. **Owner decisions required** — any decision the sprint cannot make unilaterally (e.g., golden intent choice if ambiguous, O1 mechanism selection if Phase 0 spike is unresolved, credential broker OS-keychain integration specifics).
9. **Sprint exit criteria** — the specific, falsifiable evidence that means this sprint is done.

The document is allowed to be long (3000–5000 words) — it is the execution source of truth for the sprint.

---

## Discipline requirements (non-negotiable)

**Evidence-based claims.** Every "already exists" claim must cite a file path and ideally a symbol or test. Every "must be built" claim must name what is missing. If you did not inspect a file, do not claim to know what is in it.

**No implementation.** You are producing the scope summary, not the code. If you identify a decision that requires implementation review (e.g., "should the policy file schema use JSON or YAML?"), state it as an owner decision or a Phase 0 ADR item, not as an assumption.

**No reopening frozen contracts.** If you find a contradiction with vision2.2 or the frozen contracts, **flag it explicitly in the document** under "Owner decisions required" — do not silently resolve it. The sprint scope must be buildable against the existing frozen contracts; if it is not, that is a finding, not something to fix by widening the contracts.

**No phase re-planning.** `plan.md` v1 remains the phase plan. This sprint is a subset of Phase 0 (plus the ADRs the three workstreams require). Do not propose a new phase structure.

**Uncertainty is honest.** Where you do not know how an existing tool behaves, say so. Where the correct design depends on a spike result, say so. The summary is useful because it is accurate, not because it is confident.

**MVP boundary is firm.** The MVP is one owner-operated local Studio producing Role 2b miniapps for two golden intents via the user's chosen coding agent, with the full security envelope from the start. Anything that expands this boundary belongs in the out-of-scope section with reasoning.

**Metrics must be targetable.** "Reduce MCP overhead" is not a target. "≤ 10 authoritative MCP transitions per miniapp" is. Every metric in the summary must be expressible as a number or a boolean that can be measured against evidence.

---

## Acceptance criteria for the sprint summary

The sprint summary is complete when a reviewer can answer all of the following from the document alone, without needing to re-read the full plan:

1. What are Role 1, Role 2a, and Role 2b, and why is only Role 1 + Role 2b in MVP scope?
2. What is the exact shape of the per-project policy file, and where is it enforced?
3. What are the five layers of the proposal pipeline, and which tools must be refactored to use them?
4. What is the hash-chained audit schema change, and how is tamper detection tested?
5. What are the two credential custody tracks, and why does Track B have weaker guarantees than Track A?
6. What happens (specifically) when each of the degraded-mode scenarios occurs?
7. Which MCP write tools survive the narrowing, and why can't the others stay?
8. Which dynamic resources are load-bearing for session resumption, and how is resumption proven?
9. Which static artifacts move to local files via `studio setup`, and how is drift detected?
10. What is the difference between `studio validate-local` and `validate.run`, and how is parity proven?
11. What are the authoritative-transition and dynamic-read metrics, and what are the target values?
12. What is explicitly NOT in this sprint, and why?
13. What frozen contracts are confirmed untouched?
14. What owner decisions must be made before the sprint can start?
15. What evidence marks the sprint as done?

If any question cannot be answered from the document, the summary is incomplete — revise it before stopping.

---

## Final instruction

Produce the sprint scope summary. Do not implement. Do not open PRs. Do not modify any file other than the summary document itself. Do not touch frozen contracts or migrations.

When the summary is complete, add a single line to the top of the document:

> **Status:** Sprint scope proposal — awaiting owner review. Implementation does not begin until the owner confirms scope and resolves the "Owner decisions required" section.

Then stop. The owner reviews, resolves decisions, and only then does the sprint begin.