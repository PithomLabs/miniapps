# Execution plan for the Mom-n-Pop reference-workload planning assignment v1

Plan-only deliverable. It plans the execution of
`miniapps/mom_n_pop/plans/prompt.md` (the Principal Platform
Architect planning assignment). No implementation, Neon, credential,
commit, or push authorization is granted by this file.

Target deliverable of the assignment: `plans/mom_n_pop_primitives_plan.md`
(per prompt §9; respects repo `plans/` conventions).

## 0. Verified inputs (grounded in planning)

- Reference repo: `/home/chaschel/Documents/go/Mom-n-Pop-Skills-main`
  accessible — 16 `skills/*/SKILL.md` (~3,800 lines), 4 Python
  scripts under `construction-agent/scripts/`, README + examples +
  `.env.example` confirmed present. Local checkout is canonical; no
  GitHub substitution.
- Architecture baseline present: `plans/roadmap8.3.md`,
  `plans/roadmap8_plan.md`, `plans/mode.md`, `docs/DBOS.md`.
- Class types exist: `spec/types.go` (`ClassA`–`ClassD`,
  `CapabilityOp.ExecutionClass`, default-A rule ~line 347).
- `miniapps/mom_n_pop/plans/model.md` (prior model answer) is INPUT
  context only — aligned with the one-Miniapp boundary, but every
  claim it makes must be re-verified against the local checkout.
- ADR-001 has no standalone file found by name search; prompt §5
  pairs it with `docs/DBOS.md` — locating its exact text is step 1
  of Phase P2, not an owner question.
- No clarifications required from the Owner: scope (planning only),
  boundary (one Miniapp), authority model, and output path are all
  settled in the prompt.

## 1. Phases (dependency-ordered, planning-only throughout)

### P1 — Source survey (reference repo, read-only)

Read all 16 SKILL.md files, references, scripts, examples, env
template, and the README's skill catalog + cross-references.
Extract per skill: business capability, trigger/inputs, draft vs
execute steps, approval checkpoints, provider deps, data model,
failure modes. Record the operating pattern
(draft → approve → execute) with file:line citations.
Output: private survey notes (not a deliverable); feeds P4/P7.

### P2 — Architecture baseline lock

Read roadmap8.3 (three-plane/two-loop, Kernel §3.6–3.7 incl. §3.7.6
ADR gate, runtime contract, handoff), roadmap8_plan (carried
conditions), mode.md (modes, class language, admission principles),
DBOS.md + ADR-001 text, `spec/types.go` + `spec/validate.go` +
admission implementation, existing framework/SDK/conformance tests.
Reconcile the prompt's Class A–D table against the actual types and
`mode.md`; record any drift as a finding, not a silent fix.

### P3 — Kernel v0 sufficiency assessment (prompt §4)

Map each reference capability to K1–K8: needed primitive, public
contract consumed, guarantee, userland remainder, persistent state,
failure/recovery, conformance proof. Classify every gap into the
prompt's six categories (doc-missing / composition-pattern /
framework-gap / §3.7.6-ADR / implementation-defect / userland).
Category 4 needs evidence + alternatives + consequences; no
presumed approval. Zero new primitives without that bar.

### P4 — Execution-class matrix (prompt §5)

Classify the prompt's representative slices (validation, CRM lookup,
pricing, notification polling, payment-status check, import/
reconciliation batches, marketing batch, approval wait,
lead-to-payment lifecycle, effect+UNKNOWN reconciliation, durable
follow-up) by actual temporal behavior — each with: why this class,
required contract, wait/retry/batch/recovery boundaries, durable
state, what would invalidate it, how the framework detects
mismatch. Verify classification granularity in code (op vs
workflow vs app) — the prompt's core trap is whole-app labeling.

### P5 — Authority model mapping (prompt §6)

Map individual approvals + bounded standing policies (owner-only
lifecycle; agent-recommends-never-authorizes) onto K3/K4/K5–K8 +
Miniapp-owned policy/approval records + manifest/admission
evidence. Record revocation/in-flight/exceptional semantics ONLY
where they change the plan; never invent a policy engine.

### P6 — Surface + admission gap assessment (prompt §7 A–F)

Audit spec/manifest coverage, Go SDK surface, admission/validation
enforcement (can it REJECT, or only check fields?), per-class
runtime contracts, Studio-vs-Miniapp durability boundary, and the
local OpenCode Generate→Validate→Correct loop + Taskfile DX. Every
gap cites file + symbol/line; each labeled genuine-gap vs
missing-example-vs-missing-docs.

### P7 — Lead-to-payment trace (prompt §8)

Model inbound lead → CRM → estimate → owner decision → payment
request → message → payment result → CRM update as a structured
flow with sync/background/batch/durable/effect/approval/provider/
state/recovery/evidence annotations. Proves what the framework
must support; produces no business code.

### P8 — Write the deliverable

`plans/mom_n_pop_primitives_plan.md` with the prompt's 10 required
sections (§9.1–§9.10): executive assessment, workload map, class
matrix, traceability matrix, gap assessment, developer workflow,
work breakdown (dependency-ordered units with purpose, reuse,
files, scope, deps, acceptance, tests/tier, evidence artifact,
risks/rollback), ADR candidates, phased recommendation, adversarial
acceptance criteria. One coherent plan, traceable evidence, no
review-series sprawl.

### P9 — Self-audit before handoff

Re-read prompt §§10–11 as a checklist: nothing implemented, no
files modified outside the one deliverable, no plans overwritten,
uncommitted work preserved, architecture decisions un-reopened
without defect evidence, final 6-item report ready (path, Kernel
sufficiency verdict, A–D support verdict, top gaps, first work
unit, inspected-vs-unverifiable).

## 2. Boundaries (binding, from prompt §10 + standing rules)

- Read-only inspection + non-mutating checks only. No business-app
  code, no primitives, no framework/SDK/validator/runtime/admission
  edits, no migrations, no provider integrations or credentials, no
  live infra, no commits/pushes, no destructive Git ops.
- Single new file: the §9 deliverable. Never overwrite existing plans.
- Standing session principles apply: versioned artifacts, SKIP≠PASS
  evidence discipline, stop-and-report on unexpected deltas; owner
  questions only for genuinely undecidable items (none foreseen).
