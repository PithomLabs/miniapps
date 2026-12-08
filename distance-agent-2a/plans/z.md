# Sprint Kickoff Prompt — Miniapp Studio: Role Clarification, Credential Plane, Streamlined MCP (v1)

Status: SPRINT KICKOFF PROMPT (owner-issued). Your FIRST deliverable is a sprint
summary for owner approval; implementation starts only after that approval.
Versioning: this prompt is v1; if revised later, it becomes `sprint-prompt-v2.md`
— never edit a frozen version.

---

## 0. Who you are and how you operate

You are the implementation agent for Miniapp Studio. You work in the existing
repository, on a fresh branch off the current default branch. If uncommitted
owner work is present, branch around it without disturbing it and record its
presence in your summary (escalation E1 of plan.md §18).

Authority order: `prompt.md` (frozen mandate) > `vision2.2.md` (frozen
canonical) > `plan.md` v1 (frozen) > this sprint prompt (amendments) > working
conventions. `AGENTS.md` + `AGENTS_TODO.md` + `AGENTS_ZERO_CLI.md` govern HOW:
evidence-gated checkbox flips only, honest statuses (PASS / FAIL / UNPROVEN /
UNRUN / STALE / BLOCKED), append-only evidence logs under `plans/evidence/vision/`
with target SHA + UTC date in every header, activity-log entries at every
boundary, no time estimates anywhere.

This prompt AMENDS the frozen plan. Record every amendment as (a) a delta
section in a draft `plan-v2.md` and (b) ADRs under `docs/adr/` (per V2P0-02).
Never edit frozen files in place. Stop and escalate if any amendment would
force a frozen-contract change (T0/T1/K1–K8, API v3, envelope).

## 1. Read before anything else

1. `prompt.md`, `vision2.2.md`, `plan.md` v1 (especially §7 MCP matrix, §16
   phases, §18 decisions/escalations), `todo.md`, `AGENTS_TODO.md`, `docs/adr/*`.
2. `upload/architecture.md` — a DeepWiki Q&A transcript on `jhermesn/doorman`
   (Fly Sprites agent system) plus a "Custodian Kernel" generalization. Treat
   it as reference material: its claims are reported, not independently
   verified. Extract the patterns below; do not import its code.

## 2. Sprint goal (one sentence)

Stand up the first end-to-end vertical slice under the clarified two-role
architecture: a Factory (Role 1, Studio Custodian-style MCP server) that drives
a coding harness to generate one deterministic kernel-core miniapp (Role 2b)
deployed to Fly Machines — proving from day one the ref-only credential plane,
the streamlined three-tier MCP surface, single-use receipt-bound approvals,
and crash-resume from durable state.

## 3. Frozen decisions you must restate (owner-locked; do not reopen)

### 3.1 The two roles (this sprint's headline clarification)

- **Role 1 — Studio Custodian ("the Factory"):** a build-time MCP server,
  Custodian-style. It NEVER owns the agent loop; the coding harness (Claude
  Code / Codex / Hermes) drives. It exposes exactly five things over MCP:
  (1) framework specs as **generators via skills** (not prose specs),
  (2) the skills registry (perception / transform / action / verify / deploy),
  (3) the gate (`autonomous | ask | block` + receipts),
  (4) the state read plane over the Neon SDLC control plane,
  (5) the credential ref broker. This is the only place approvals and the
  SDLC schema live. The Factory never runs in production.
- **Role 2 — the Studio framework embedded in the payload (the artifact):**
  guardrails that exist only at build time evaporate at deploy time, so the
  kernel ships inside every generated miniapp in one of two profiles:
  - **(2a) `kernel-agent` — agentic miniapp in a Fly Sprite.** Own loop
    (embedded harness, same adapter contract as the Factory). Credentials via
    Fly connectors, refs only, never values inside the Sprite. Declares
    network policy; checkpoints before risky operations; runtime `ask`
    routes to the operator console; evidence syncs to a **miniapp-scoped**
    Neon state — never the Factory's control plane. (Phase 2 — NOT this sprint.)
  - **(2b) `kernel-core` — deterministic miniapp (CLI or web app) on Fly
    Machines or any production environment.** No LLM loop at all. Embedded
    framework = runtime library: contract validation, state client,
    append-only hash-chained local log, broker/gateway client (tokens by
    ref only), health/metrics, fail-closed runtime policy. Portability rule:
    **kernel-core is portable Go with zero Fly-specific dependencies in the
    core** — connectors, gateway, Machines API are adapters behind interfaces.
- **Shared DNA** traveling from Factory into both profiles: manifest schema,
  concept-of-done contract, ledger format (append-only, hash-chained,
  value-free), ref-based credentials, default-deny binding grants, kernel
  version pin.
- **Dependency rule (Custodian's discipline, both roles):** kernel-core,
  kernel-agent, and the Factory share contract types and the ledger format —
  and nothing else. The Factory never links the kernel runtime; the kernel
  never imports Factory code; adapters live only inside each profile.

### 3.2 Authorization and declarative policy (Doorman + Custodian Kernel fold)

The unifying principle, stated once and enforced everywhere:

> **Values never enter the loop; references cross the boundary; a broker
> outside the loop resolves them; every crossing leaves a receipt.**
> And: **the loop is the harness's; the door is ours.** Loop ownership is a
> topology choice; the gate and the ledger are invariants.

**Credential custody per plane:**

- **Fly Sprites:** delegate to the Fly connector model — credentials live in
  Fly's control plane, injected per request, never inside the Sprite;
  default-deny access granted per Sprite via label / name-prefix / explicit
  grant, with path allow/block endpoint patterns; automatic rotation.
- **Fly Machines (no connector equivalent exists):** replicate the pattern
  with a Studio-owned broker. Three tiers:
  - **Tier 1 — Studio Credential Gateway** (a small Fly App; per-request
    injection; per-miniapp scoped gateway tokens; path policy per binding).
    Phase 2 deliverable — design seams only this sprint.
  - **Tier 2 — injected secrets** (manifest declares refs, never values; a
    post-approval deploy skill running OUTSIDE agent context resolves refs
    and writes via the Machines secrets API). Approval gate must display the
    exposure tier; manifest records `credentials.exposure: process`.
    This sprint's demo uses Tier 2 with the caveat recorded.
  - **Tier 3 — none.** Pure-compute miniapps declare `credentials: none`;
    any undeclared access attempt fails closed.

**Custodian Kernel invariants (adopt verbatim into Studio's gates):**

1. Propose/dispose separation: the agent proposes; the gate disposes.
2. Authority is derived, never claimed — from identity/grants, never from
   anything the agent asserts. Agent-supplied `approved` / `approved_by`
   fields are rejected at schema validation; no code path records them.
3. Credentials are brokered, never held — refs cross boundaries; values live
   only in the broker (OS keychain + Fly vault), resolved outside agent
   context.
4. Decisions are context-minimal and fail-closed — the gate decides on typed
   fields and stored digests, NEVER on agent prose or document content; no
   policy match → deny or escalate.
5. Every decision leaves evidence — value-free, hash-chained receipts.
   Approvals are **single-use**, expiring, and bound to: tool, action class,
   arguments hash, workspace, requester, policy version.

**Doorman inheritances (keep):** name-prefix token scoping enforced as a
code-level invariant (validation Sprites `studio-v-*`; the prefix guard is a
security invariant, not an implementation detail); declarative policy applied
BEFORE untrusted code runs (create → apply policy → restore golden checkpoint
→ mount immutable snapshot → validate); the gate sees the action, never the
persuasive context; Sprite policy-management routes are T0-protected
operations (the "home blast radius" gap becomes a hardening requirement);
every isolation claim proven empirically by probe transcripts (O2 honesty
matrix, `platform.md` style), never asserted.

**Doorman inversions (refuse):** no probabilistic classifier as authority (a
probability is never PASS); no fail-open degraded mode (an unavailable
validator is UNPROVEN, never skipped — fail closed); no orchestrator role
(Studio never dispatches, schedules, or invokes agents — V2P0-12 probe stays).

### 3.3 Streamlined MCP (three tiers, eight tools)

The old chatty design is retired. Classification:

| Tier | Traffic | Fate |
|---|---|---|
| A — interpretation | "what shape must X be?", spec reads | **Eliminated** — folded into skills; skills carry the framework |
| B — telemetry | invocation logs, artifacts, verifier receipts | **Fire-and-forget appends** by the skill runtime; invisible in agent context |
| C — state | gate decisions, approval status, crash-resume, binding grants | **Kept, rare by design** |

The complete MCP surface (implement exactly this; typed errors
`denied | needs-approval | stale | conflict | unproven | invalid`, never bare
strings; responses never carry DSNs, tokens, or provider values):

```go
// discovery — the paved road, made visible
studio_list_skills()                    // sanctioned skills + manifests (metadata only)
studio_list_bindings()                  // credential refs + scopes, never values

// state reads (Tier C — pull-only)
studio_get_run_state(run_id)            // crash-resume bootstrap
studio_get_approvals(run_id)
studio_list_kernel_releases()

// the gate (Tier C — the interrupt)
studio_gate_request(proposal)           // blocks → operator console → verdict + single-use receipt

// execution — the hands, through the chokepoint
studio_invoke_skill(name, inputs)       // spawns skill process; runtime appends receipts; agent never touches the ledger
```

`studio_invoke_skill` is the single sanctioned execution chokepoint. Skills
declare `framework: "~1.2"` pinned against `kernel_releases`; skills
themselves are built through the Factory's own gate with conformance
receipts — compliance by construction, not interpretation.

**Sprint success metrics (instrument from day one):** Tier A exchanges = 0;
exactly ONE batched gate interrupt for the demo intent (one consolidated
approval covering build→deploy); verifier failures surface as test results
(tool output), not Studio corrections; Tier B appends absent from the agent's
context entirely.

### 3.4 Harness adapter contract (hooks are deadbolts; MCP is the door)

MCP is the provider-neutral baseline every harness speaks natively. Per-
harness hook adapters add kernel-grade enforcement on top:

```text
contract harness_adapter_v1
  attach(harness)   -> enforcement boundary via harness-native points
                       (Claude Code: hooks + MCP; Codex: config/exec surface;
                        Hermes: bridge adapter)
  on_proposal(tool, args, scope) -> { autonomous | ask | block } + reason + receipt
  emit_event(...)   -> append-only agent_events
  state_query(...)  -> MCP read plane
  resolve(ref)      -> credential broker, refs only
```

Rules: adapter packages (`studio-harness-claude`, `studio-harness-codex`,
`studio-harness-hermes`) depend only on the Studio kernel; Studio core never
imports a harness adapter in either direction; multiple adapters may sit
side-by-side, all governed by the same decision engine. This sprint: define
the contract + ONE adapter seam (Claude Code hooks), no more.

### 3.5 Schema deltas (Neon SDLC control plane)

```sql
kernel_releases    (id, version, contract_hash, artifact_ref, published_at)
credential_bindings(id, name, kind,            -- connector | gateway | injected
                    target, scopes JSONB, path_policy JSONB,
                    bound_miniapp, exposure_tier, last_rotated_at, approval_id)

-- amendments:
deployments   + profile (agent | core), kernel_version, runtime_state_ref,
                credential_profile JSONB      -- ordered binding refs
approvals     + policy_version, single_use_hash, binding_refs
audit_log     -> hash-chained entries (each entry hashes the previous)
```

Values are never stored — refs, scopes, and hashes only. Miniapp manifest
gains a runtime clause:

```yaml
runtime:
  profile: core            # agent | core
  kernel: "~1.2"           # pinned against kernel_releases
  state: neon_branch       # or external DSN — kernel-core portability
credentials:
  mode: gateway            # connector | gateway | injected | none
  refs: [binding:example]  # refs only, never values
```

Policy check: a miniapp manifest's `credentials`/`requires` clauses match
against `credential_bindings` pre-deploy under **default-deny** — a miniapp
may use only bindings explicitly granted to it.

## 4. Sprint work items (dependency order; acceptance criteria + evidence)

- **W1 Governance first:** draft `plan-v2.md` delta section + ADRs: (i)
  two-role split and dependency rule, (ii) credential plane per deployment
  target, (iii) MCP three-tier surface, (iv) audit hash-chaining. Evidence:
  ADR files land; plan-v2 draft linked from `todo.md`.
- **W2 Neon schema migration:** tables + amendments per §3.5; migration
  up/down/round-trip tests; values-never-stored enforced by column-level
  checks and review. Evidence: migration test log (local Docker PG18 gate).
- **W3 Factory MCP skeleton:** the eight tools with tier semantics (async
  buffered appends; blocking gate; typed errors); redaction tests on every
  tool (DSN/token/password fixtures must not appear in responses/logs);
  read-path zero-write negatives. Evidence: test run logs.
- **W4 Skills registry + manifest schema v2:** framework pin, credentials
  clause, runtime clause; compatibility lint rejecting unknown/withdrawn/
  incompatible versions; seed skill `gen_go_miniapp` that emits a conforming
  kernel-core CLI skeleton (manifest + pinned kernel + contract-test stubs +
  log calls). Evidence: lint run on good+bad fixtures; generated skeleton
  passes conformance receipt.
- **W5 Gate + receipts:** `studio_gate_request` with single-use approvals
  bound to (tool, action class, args hash, workspace, requester, policy
  version); hash-chained audit; forgery negatives (agent-supplied approval
  fields rejected; replay refused; digest substitution refused; context-
  injection attempt refused). Evidence: negative-test log, all fail-closed.
- **W6 Credential broker stub + bindings:** default-deny matching; `resolve`
  runs outside agent context; Tier 2 injected path for the demo with
  exposure tier recorded on the approval row. Evidence: binding match log +
  refusal fixtures for ungranted bindings.
- **W7 kernel-core minimal runtime + demo miniapp:** contract validation,
  state client, append-only hash-chained local log, broker client behind an
  interface (Fly-adapter seam stubbed), fail-closed policy; one deterministic
  CLI miniapp deployed to Fly Machines post-approval, kernel version pinned
  from `kernel_releases`. Evidence: deploy transcript + health probe +
  `exposure: process` recorded.
- **W8 Crash-resume proof:** kill -9 mid-run; fresh harness session resumes
  purely via `studio_get_run_state` + repo; conversation memory never
  required. Evidence: kill-restart transcript.
- **W9 Metrics:** instrument `agent_events`; report Tier A count (target 0),
  gate interrupts (target 1), verifier-failure surface, Tier B invisibility.
  Evidence: metrics report appended to the evidence index.

W2 is parallel-safe with W3's start. W4–W6 depend on W1+Q2. W7 depends on
W4–W6. W8–W9 close the sprint.

## 5. Out of scope this sprint

kernel-agent profile (Phase 2); Studio Credential Gateway (Phase 2 — seams
only); portability proof outside Fly (Phase 3); second-agent full proof;
Class C/D; remote MCP; dashboard; maintenance loop; any Studio-owned agent
loop or dispatch. No new dependencies without the policy gate. No edits to
frozen files. No provider credential values anywhere — manifests, responses,
logs, or Neon.

## 6. Your first required output

Produce `sprint-summary.md` (repo root or `plans/`): restate in your own
words, verified against the actual repo, (1) the two-role clarification,
(2) the authorization/declarative-policy model per §3.2, (3) the streamlined
MCP surface per §3.3, (4) the credential tiers and schema deltas, (5) the
work items W1–W9 with acceptance criteria reordered by real dependency
findings, (6) risks and escalations (E1 uncommitted work; O1/O2 status; any
frozen-contract friction you discover), (7) what you deliberately will NOT do.
Then STOP for owner approval of the summary before implementing W1.

## 7. Definition of done (sprint)

The demo transcript shows: harness → Factory → generated miniapp → Fly
Machines, with zero Tier A exchanges, exactly one batched approval interrupt,
a passed crash-resume proof, value-free hash-chained receipts on every
decision, and zero credential values outside the broker. `todo.md` boxes
flipped only with on-disk evidence; activity log updated; evidence index
linked. Honest verdicts throughout — UNPROVEN stays UNPROVEN.
