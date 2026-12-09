# Mom-n-Pop Reference Workload: Primitives & Class A–D Enablement Plan v1

Planning-only deliverable (prompt assignment, no implementation).
Reference: `/home/chaschel/Documents/go/Mom-n-Pop-Skills-main` (local
checkout, canonical — 16 skills, MIT). Architecture: `plans/roadmap8.3.md`
(frozen). All file:line citations verified against the tree at HEAD.

## 1. Executive assessment

**Kernel v0 sufficiency: YES at contract level, 0% implemented.**
Every reference capability maps onto the frozen K1–K8 contracts plus
documented userland composition. No ninth primitive is needed; no
§3.7.6 ADR is recommended. The gap is construction, not contract:
no Kernel library, no `kerneltest`, and no Postgres adapters exist
in the repository today.

**Class A–D support: PARTIAL.** The schema declares per-operation
classes with enum validation, and the Class A interpreter exists.
There are no Class B/C/D Miniapp runtimes, no class-vs-behavior
enforcement, and no Go-code admission — the `plans/mode.md`
rails-guarded vision (agent proposes, framework validates, user
reviews, admission rejects) is documented but unimplemented.

**Framework verdict:** the one-Miniapp reference workload is
expressible but not yet generatable end-to-end: spec lane works for
declarations, `studio app new/validate` exists as a CLI surface, but
validation cannot reject unsafe Go, cannot check crash behavior, and
the B/C/D runtimes it would admit against do not exist.

Unverified assumptions: provider API shapes are taken from the
reference SKILL docs, not live provider docs; DBOS-vs-native has no
measured evidence yet (verdict below defaults to native per ADR).

## 2. Reference workload map

Source: 16 skills (3,793 SKILL.md lines) + 4 Python scripts (1,311
lines, construction-agent) + README catalog + `.env.example`
(per-provider env credentials) + 1 example. Operating pattern
throughout: **draft → owner approves → execute** (README invariant;
approval checkpoints in 8 skill bodies; money/comms/accounting
writes always gated).

| Capability (one-Miniapp module) | Source skills | Depends on |
|---|---|---|
| Lead intake + CRM | crm-lite (SQLite customers/leads/activities), grasshopper-voicemail-monitor (cron IMAP poll → lead), construction-agent triage | estimator (qualification), comms log |
| Estimation + pricing | estimator-engine (tiered rates, config-driven, 6 calc rules) | CRM record, rate config |
| Approvals + policy | lead-to-payment (master flow), marketing (subject/approve/send) | estimate/payment drafts, standing-policy store |
| Payments + invoices | stripe-payments, stripe-link-cli, quickbooks-online (OAuth, sandbox) | approved estimate, CRM customer |
| Customer comms | outlook-graph / himalaya-IMAP (provider variants), grasshopper notify | drafts, approval |
| Marketing | mailchimp-integration, marketing-campaign-builder (draft→A/B→test→approve→send) | audience segments, approval |
| Accounting + analysis | quickbooks-online, financial-analysis (CSV import; API later) | paid invoices, CSV |
| Field coordination | construction-agent (Drive→JobTread, briefings) | email, PM API |
| Reporting + guidance | agent-cheatsheet-builder (capability report), financial-analysis | all of the above |
| Non-convertible process docs | small-business-ai-transformation, small-business-website-spec, hermes-production-ops | — (methodology, not behavior) |

Why one Miniapp fits: every capability shares the lead/customer
record, the approval checkpoint, and the effect ledger; splitting
into 16 deployables would invent inter-Miniapp communication the
architecture deliberately withholds (prompt §2). The modules above
are internal packages around one domain database + one journal.

## 3. Class A–D execution matrix

Granularity verdict (code-verified): class lives **per-operation**
(`CapabilityOp.ExecutionClass`, `spec/types.go:321`; validated
`spec/validate.go:315-318`; restrictive defaults via
`EffectiveAxes()`, `spec/types.go:341-355`). `Workflow`
(`spec/types.go:249-254`) carries NO class field; no app-level
class exists. Whole-app labeling is therefore unsupported by the
schema — and nothing enforces behavior match anywhere (see §5).

Risk/trust/placement are independent per-op axes with the same
defaults (risk read, trust confirm, placement local).

| Workflow slice | Cls | Risk | Trust | Place | Why this class (temporal behavior) |
|---|---|---|---|---|---|
| Input validation + CRM lookup | A | read | autonomous | local | Single synchronous request/response, no wait/retry/batch/recovery boundary; restart = re-issue request |
| Pricing calculation | A | read | autonomous | local | Pure deterministic compute over config + request; no I/O beyond reads |
| Voicemail-poll tick (one cron fire) | B | read | autonomous | local | One-shot background poll; each fire independent; dedup on message-id makes redelivery safe |
| Payment-status check | B | read | autonomous | local | Single provider read; retryable; no multi-step state |
| CSV transaction import | C | draft | confirm | local | Bounded file, N rows, per-row idempotent upsert; batch completes or fails as a unit of work with resume offset |
| Contact-list import / batch upsert | C | reversible | confirm | local | Bounded set, per-record idempotent provider writes; partial failure resumes by cursor |
| Marketing send (approved) | C | irreversible | confirm | local | Bounded audience; each send idempotent by campaign+member key; approval precedes batch start |
| Owner-approval wait | D | none | confirm | local | Durable human wait: days-long, must survive restarts, resume at the checkpoint — must NOT be a sync call or fire-and-forget job |
| Lead-to-payment lifecycle | D | irreversible | confirm | local | Multi-day, multi-effect journey with waits (approval, payment); identity + progress persist across restarts |
| Payment effect + UNKNOWN reconciliation | D | irreversible | confirm | local | PENDING→ATTEMPTING→CONFIRMED/FAILED/UNKNOWN with Describe-reconciliation; ambiguity quarantines, never blind-retries |
| Durable follow-up sequence | D | reversible | confirm | local | Timer-driven multi-step outreach with per-step state and cancellation |

Misclassification tripwires: an approval wait coded as Class A
(blocks a request thread forever) or Class B (loses its place on
restart); a batch without a resume cursor coded as Class C (replay
duplicates effects); a three-step saga coded as Class D without
crash tests (determinism violations).

Framework detection required (all missing today — §5): class-vs-API
mismatch lint, determinism lint, crash-boundary test gate, cursor/
idempotency presence checks.

## 4. Primitive traceability matrix

Conventions: K*=frozen contract (sufficient, implementation pending
unless noted); U=userland; S=Studio/generation plane. Gap codes
from prompt §4 (1 doc/example, 2 composition pattern, 3 missing
framework/runtime outside Kernel, 4 §3.7.6 ADR, 5 implementation
defect, 6 stays userland).

| Requirement | Kernel | Userland | Studio/gen | Gap | Work item | Acceptance evidence |
|---|---|---|---|---|---|---|
| Lead/contact/estimate domain records | — (domain data, userland per §3.6) | Postgres schema + repo | — | 6 | (Miniapp work, not platform) | n/a (reference impl) |
| Tenant-scoped access | K2 context propagation | Bind tenant to Miniapp identity; RLS/policy | — | 2 (K2 lib missing; pattern documented) | WU-KLIB (build K1/K2) | kerneltest K2 suite green |
| Local permission checks (owner vs reader) | K3 grant vocabulary + eval interfaces | Standing-policy tables, thresholds, approval rules | — | 2 | WU-KLIB (K3) + userland policy module | conformance + policy tests |
| Activity/audit trail | K4 evidence sink | Emit per action; retention config | — | 2 | WU-KLIB (K4 PG sink) | append-only + query proofs |
| Payment intent lifecycle | K5 journal (PENDING→ATTEMPTING→terminal + fencing) | Stripe calls, webhook verification, Describe-reconcile | — | 2 (mechanics) + 6 (provider) | WU-KEFFECT (K5 PG adapter) | journal transition + fence tests |
| Duplicate-safe ingest/send | K6 stable op identity + dedup | Key derivation (message-id, campaign+member) | — | 2 | WU-KLIB (K6) | double-delivery tests |
| Bounded provider retries | K7 pure backoff/deadlines | Retry classification per provider | — | 2 | WU-KEFFECT (K7 lib) | bound + deadline proofs |
| Attempt receipts | K8 immutable attempts | Attach provider refs | — | 2 | WU-KEFFECT (K8) | receipt chain tests |
| Cron poll ticks (voicemail, briefing) | — (scheduling is runtime, not K1–K8) | Job handlers (idempotent) | — | 3 | WU-RTB (Class B runner + scheduler) | tick + redelivery tests |
| Import/batch cursor runs | — (batch runtime) | Per-record handler | — | 3 | WU-RTC (Class C runner) | resume-offset + partial-failure tests |
| Durable waits + resume | K5 states used BY the pattern; wait mechanics are runtime | Workflow definitions | — | 3 | WU-RTD (Postgres-native waits) | kill/restart resume proofs |
| Agent-proposes/user-reviews/admission-rejects loop | — (generation plane) | — | mode.md hybrid + `studio app` CLI | 3/5 | WU-ADM (admission MVP) | mismatch rejection fixtures |
| Determinism + import + crash-test gates | — | — | admission lints | 3 | WU-ADM | lint fixtures (pass+fail pairs) |
| Dry-run + fixtures + approved modules | — | Fixture data per Miniapp | harness + allowlist | 3 | WU-DRY | dry-run diff proofs |
| Manifest review surface (summary, axes, deps, limits) | — | Manifest content | renderer | 1/3 | WU-DX (summary renderer) | golden-file review tests |
| Stripe/QB/Mailchimp/Graph/Grasshopper clients, OAuth, secrets | — (provider boundary §3.6.3) | Adapters, creds, reconcilers | — | 6 | (Miniapp work) | contract tests, live NOT RUN |
| Tiered pricing math, pipeline statuses, campaign content | — (domain) | Pure domain logic + config | — | 6 | (Miniapp work) | unit oracles from SKILL examples |
| Business standing-policy engine as shared service | — (would violate §3.6.1/3.7) | Per-Miniapp policy module | — | 6, explicitly NOT 4 | — | composition doc + example |

No row requires category 4. The two nearest misses — durable
wait/resume mechanics and batch cursor mechanics — are runtime
patterns composed FROM K5/K6, not new primitives: K5's contract
already names claim/version/fencing semantics, and waits are
durable timers over journaled state, not a new authority or
persistence contract.

## 5. Framework and admission gap assessment

All paths verified in-tree. Severity: BLOCKER (reference Miniapp
cannot be generated/admitted without it), MAJOR (manual workaround
exists), MINOR (docs/hygiene).

**G1 — No Kernel v0 implementation (BLOCKER).** Zero packages
implement K1–K8; no `kerneltest`; no Postgres adapters; no versioned
import boundary. Contracts frozen in `plans/roadmap8.3.md` §3.7 only.
Genuine implementation gap (not contract gap — see §1). Unblocks:
everything durable a Miniapp does.

**G2 — No Go-code admission (BLOCKER).** `studio app validate`
(`cmd/studio/appreview.go:74-104`) admits `apps/<id>/miniappspec.json`
via `runner.Admit` (spec-validate + tenant bind + hash pin,
`runner/admission.go:27-43`) and reports `Test: "not_run"`. Missing
vs `plans/mode.md` §§4–5: class-vs-behavior mismatch lint (e.g.
Class A using `WaitUntil`), determinism lint (`time.Now`/`rand` in
D bodies), import lint (private/foreign frameworks, direct
`net/http`), crash-boundary test gate, effects/idempotency presence
checks, approved-module allowlist. Admission today checks manifest
fields, never code behavior.

**G3 — No Class B/C/D Miniapp runtimes (BLOCKER).** `runner/`
interprets Class A only (`runner/doc.go`; GET-only to allowlisted
endpoints). No scheduler/tick runner (B), no batch/cursor runner
(C), no durable wait/resume executor (D) for Miniapps. (Studio's
own `orch/` leases/outbox/journal are control-plane-internal and
correctly unshared — the Miniapp side needs its K5–K8-backed
equivalents, not access to Studio's.)

**G4 — Spec-lane expressiveness limits (MAJOR).** Proven while
building Miniapp 1 (`miniapps/leadestimate/`): only `trigger:manual`
admitted (`spec/primitives.go:49-57`); `data` entities require
connector-read sources (`genbuild/genbuild.go:244-246`) so
connector-less Miniapps cannot declare entities; workflow `inputs`
seed path templates, not step args (`genbuild/genbuild.go:278`,
`seenOutputs` starts empty) so transform-first workflows are
inexpressible; workflow IDs reject hyphens at spec-validate while
input validation allows them. Each is a small, bounded defect or
documented limitation — not a redesign.

**G5 — No dry-run/fixture harness for Go Miniapps (MAJOR).**
`runner/dryrun.go` covers interpreted specs only. No recorded-data
replay, no `studio run --dry-run` diff output, no fixture
conventions for Go Miniapps. mode.md §8 makes dry-run-first a
safety primitive; it does not exist for the M1 path.

**G6 — No manifest review surface (MAJOR).** No summary renderer
(one sentence + class/risk/trust/placement + deps + approvals +
limits). `studio app validate` emits an envelope
(`cmd/studio/appreview.go:92-97`), not a human review. mode.md §4
requires the review moment; unimplemented.

**G7 — DBOS doc drift (MINOR).** `docs/DBOS.md` still addresses
"OpenLevel" (predecessor name). Content (default-no-DBOS + earn-test
+ 10 rejection cases) is sound; needs a naming pass, not rethinking.

**G8 — Root binary artifact (MINOR).** `miniapp-studio` binary sits
in the repo root; builds belong in disposable paths. Hygiene only.

Not gaps (verified present): per-op four-axis schema + enum
validation (`spec/types.go:321`, `spec/validate.go:315-318`,
restrictive `EffectiveAxes` defaults); tenant-bound admission with
hash pinning + revalidation (`runner/admission.go`); `studio app
new/validate` CLI skeleton; `generate/` intent lane +
`genbuild/` deterministic assembly; Class A interpreter with
allowlisted GET.

## 6. Proposed developer workflow

Local-first M1 per mode.md §6, wired to real commands:

1. `studio app new moms-daily --owner <tenant>` scaffolds
   `apps/moms-daily/` (spec, manifest, Go skeleton, fixtures dir).
2. Owner describes the automation; local OpenCode drafts spec +
   Go + tests + fixtures against the framework.
3. Agent proposes per-operation classes; `studio app validate`
   enforces behavior match (post-G2) and prints mismatch errors
   the agent iterates on: generate → validate → correct → test.
4. Owner reviews the manifest summary (post-G6): one sentence,
   class/risk/trust/placement per workflow, external systems,
   approvals, limits. Dry-run first (`studio run --dry-run`,
   post-G5) against recorded fixtures.
5. Schedule/ship only after green admission + accepted review.

What the user sees: the summary, never a Go diff. What the agent
sees: precise admission failures. What the framework sees: a
validate/reject loop that runs in seconds.

## 7. Implementation work breakdown

(All units are platform/framework/Kernel-consumer capabilities. No
business-app code. No Kernel contract changes. Tiers: T1 unit/static,
T2 disposable-DB integration, T3 full regression/recovery/security.)

**WU-KLIB — Kernel v0 core library (K1/K2/K4/K6) + PG adapter + kerneltest skeleton.**
Purpose: smallest Kernel surface that makes a Class A Miniapp
durable and attributable. Reuse: roadmap8.3 §3.7 contracts;
Studio `receipts`/`broker`/`sessions` as design precedent only
(no shared imports). Likely files: new `kernel/` module tree
(`identity/`, `tenant/`, `audit/`, `idempotency/`, `pgstore/`,
`kerneltest/`). Excludes: K3/K5/K7/K8 (WU-KEFFECT), runtimes.
Deps: none. Acceptance: kerneltest K1/K2/K4/K6 suites green;
adapter installs into a scratch Miniapp DB; PG18 CI legs.
Tests: T1+T2. Evidence: conformance report + migration pair.
Risks: contract misread — contain by freezing API review before
store code; rollback = unused new module, zero blast radius.

**WU-KEFFECT — Kernel effects (K3/K5/K7/K8).**
Purpose: local authz vocabulary + journal/ledger + pure retry +
receipts. Reuse: K5 state machine mirrors proven Studio
outbox/journal semantics (reimplemented Miniapp-side per
architecture, not imported). Files: `kernel/authz/`,
`kernel/journal/`, `kernel/retry/`, `kernel/receipts/` +
adapter migrations. Excludes: provider clients (userland),
runtimes. Deps: WU-KLIB (store patterns). Acceptance:
PENDING→ATTEMPTING→CONFIRMED/FAILED/UNKNOWN transitions with
fencing proofs; UNKNOWN quarantine (no blind repeat); K3
allow/deny matrices. Tests: T1+T2 (+T3 race tests). Evidence:
transition + quarantine proofs. Risks: fencing subtlety —
adversarial concurrency tests required, not optional.

**WU-ADM — Go admission MVP.**
Purpose: make `studio app validate` actually reject.
Reuses: existing CLI skeleton + `runner.Admit` + spec validators.
Files: new `admit/` lints (determinism, imports, class-vs-API,
effects/idempotency presence, crash-test gate, module allowlist)
+ `appreview.go` wiring. Excludes: runtimes, dry-run.
Deps: none (parallel with WU-KLIB). Acceptance: fixture corpus
with pass/fail pairs for every mode.md §5 rejection; each
rejection names file:line + fix. Tests: T1 (+T3 corpora).
Evidence: rejection matrix. Risks: Go static analysis
overreach — contain with an explicit lint allowlist + escape
hatches that require justification strings.

**WU-RTB/C — Class B tick + Class C batch runners.**
Purpose: Miniapp-side one-shot scheduler + cursor batch executor
over K4/K6. Reuse: K6 op identity, K4 events. Files: new
`minirun/` (scheduler, batch cursor, per-record status).
Excludes: durable waits (WU-RTD). Deps: WU-KLIB. Acceptance:
redelivered tick = single effect; killed batch resumes at cursor;
partial-failure report. Tests: T1+T2 (+T3 kill tests). Evidence:
recovery proofs.

**WU-RTD — Class D Postgres-native waits + resume.**
Purpose: durable timers, human-wait checkpoints, restart resume,
cancellation — Miniapp-owned, K5-backed. Explicitly NOT DBOS
(see §8). Reuse: K5 journal, K6 identity. Files: `minirun/durable/`
(wait table, resume worker, lease). Excludes: cross-Miniapp
calls. Deps: WU-KEFFECT, WU-RTB/C. Acceptance: 3 restarts mid-wait
resume correctly; cancel wins over in-flight; UNKNOWN stays
quarantined. Tests: T1+T2+T3 (adversarial). Evidence: resume +
quarantine proofs. Risks: highest-complexity unit — prototype
behind the conformance suite, DBOS re-evaluation gate if
checkpoint complexity explodes (triggers defined in §8).

**WU-DRY — Dry-run + fixtures + review surface.**
Purpose: recorded-data replay, `--dry-run` diffs, manifest
summary renderer, fixture conventions. Reuse: `runner/dryrun.go`
patterns (spec side). Files: `minirun/dryrun/`, `appreview.go`
summary, fixture schema docs. Deps: WU-ADM, WU-RTB/C. Acceptance:
golden review summaries; dry-run/run diff parity on fixtures.
Tests: T1+T3. Evidence: golden files.

**WU-SPEC — Spec-lane unblockers.**
Purpose: close G4 defects (document-or-fix each: manual-only
triggers, connector-bound entities, input/arg split, hyphen
identifiers). Reuse: existing validators. Files: `spec/`,
`genbuild/`, `geninput/` + tests. Deps: none. Acceptance: each
G4 item either fixed with regression tests or documented as an
explicit limitation with a workaround. Tests: T1. Evidence:
before/after matrix. Risks: scope creep into redesign — forbid;
bounded list only.

## 8. ADR and escalation candidates

**No §3.7.6 ADR is recommended.** Nothing in the reference workload
requires a ninth primitive or a contract change. Standing-policy
storage, batch cursors, wait tables, and provider adapters are all
userland or framework-runtime concerns under the frozen rules.

**DBOS verdict: explicitly deferred, not adopted.** The D-slices
(approval waits, lead-to-payment lifecycle, UNKNOWN reconciliation)
are DBOS *candidates* under docs/DBOS.md §§5B/5D/5E (durable waits,
human-in-loop, expensive recovery). But the ADR test requires
evidence that Postgres-native checkpointing is inadequate, and no
such evidence exists — WU-RTD is the experiment that produces it.
Re-evaluation triggers (any one reopens the question with data):
(1) resume-correctness bugs recur across two milestones; (2) wait
fan-out exceeds what lease-table polling meets within latency SLO
with measurements; (3) K5 journal + wait tables duplicate into an
unmaintainable second orchestrator. Until then: Postgres-native,
K5-backed, no second workflow engine.

**Non-escalations (recorded so they stay closed):** standing-policy
engine (userland module, §6 of prompt); inter-Miniapp calls
(forbidden by prompt §2); Studio-grants-as-K3 (distinct authority
domains per roadmap §3.6.6–7); SQLite for K5/K6/K8 (frozen out by
§3.7 store freeze); M2 spec compiler as day-one requirement
(mode.md progression: M1→M6→M3, M2 probably never).

## 9. Phased implementation recommendation

Smallest sequence to local-OpenCode-generates-validated-A–D-Miniapp:

1. **WU-KLIB + WU-SPEC + WU-ADM (parallel).** Kernel core,
   spec-lane fixes, admission MVP. Exit: Class A Miniapps with
   durable idempotent behavior generate + validate + get rejected
   properly. No runtime changes needed for A.
2. **WU-RTB/C + WU-DRY.** Schedulers + batch + dry-run + review
   surface. Exit: B/C Miniapps runnable, reviewable, re-runnable.
3. **WU-KEFFECT, then WU-RTD.** Effects + durable waits. Exit: the
   full lead-to-payment D-slice runs with waits, resume, and
   UNKNOWN quarantine. DBOS gate evaluated here with evidence.

Nothing in phase 1 blocks starting the reference Miniapp's Class A
modules early against documented contracts; WU-ADM's fixture corpus
should include Mom-n-Pop-derived cases from day one.

## 10. Acceptance and adversarial verification

Each check names its tier and what infrastructure it needs. Local =
developer machine (docker Postgres allowed); live = owner-authorized
Neon/provider credentials, never faked.

| Check | How proven | Needs |
|---|---|---|
| Correct classification | Golden matrix review (§3 slices re-derived by a second analyst; disagreements adjudicated) | Local |
| Mismatch rejection | Fixture corpus: A-with-WaitUntil, D-without-crash-tests, D-with-time.Now, C-without-cursor — all REJECTED with file:line | Local |
| Independent axes | Mutations: A+irreversible still needs approval; D+read needs none; placement hybrid pins legs | Local |
| Dry-run + fixtures | Recorded-fixture replay; dry-run/run diff parity; no fixture ⇒ admission warns | Local |
| Approval + policy boundaries | Agent-recommendation replayed as authorization ⇒ denied; revoked policy ⇒ in-flight re-check denies; audit shows actor + policy version | Local |
| K1–K8 conformance | kerneltest suites per primitive ( matrices in §4) | Local (docker PG) |
| D waits + recovery | Kill -9 at wait/checkpoint/commit ×3; resume correct; cancel wins; clock-skew cases | Local |
| C boundedness | Million-row synthetic cap test: cursor completes exactly once; kill mid-batch resumes | Local |
| B idempotency | Same tick delivered 5× concurrently ⇒ single effect | Local |
| A synchrony | p99 latency budget on allowed GET paths; no background goroutine escape (lint) | Local |
| No unauthorized effects | Mutation-attempt corpus (unapproved send/charge) ⇒ all blocked + audited | Local |
| No Studio dep post-handoff | `go list -m all` + import lint show zero Studio modules; Miniapp boots with Studio down | Local |
| No Kernel duplication | Import lint + `kerneltest` negative cases (reimplemented journal ⇒ rejected with pointer to primitive) | Local |
| Live provider legs | Stripe/QB/Mailchimp sandbox runs (owner creds) | Live (NOT RUN until authorized) |

## Appendix: inspection log (P1/P2 evidence pointers)

- Reference repo: README catalog (16 skills), all SKILL.md headers +
  bodies sampled (lead-to-payment 207, estimator 330/331, crm-lite
  149, financial 301, grasshopper 214, mailchimp 265, marketing 377,
  outlook 271, quickbooks 216, stripe-link 227, stripe-payments 233,
  construction 189, cheatsheet 200, transformation 210, website 224,
  hermes-ops 180), construction scripts (1,311 Python lines),
  references (282 lines), `.env.example` (per-provider env keys),
  cheat-sheet example. Approval checkpoints in 8 bodies; invariant
  stated in README + lead-to-payment + marketing + stripe-link-cli.
- Architecture: roadmap8.3 §§3.6–3.7 (Kernel contract, store
  freeze, no-duplication, authority surfaces); mode.md §§4–8
  (hybrid classification, admission rejection list, M1→M6→M3
  progression, dry-run-first); DBOS.md §§5–7 (earn-test, 10
  rejection cases); roadmap8_plan.md + status docs (phase gates).
- Code: `spec/types.go:91-110` (four axes), `:321` (per-op class),
  `:341-355` (EffectiveAxes); `spec/validate.go:315-318`
  (enum check); `spec/primitives.go:49-57` (manual-trigger-only);
  `genbuild/genbuild.go:244-246` (entity-source rule), `:278`
  (empty seenOutputs); `runner/doc.go` + `admission.go:27-43`
  (Class A, tenant bind, hash pin); `runner/register.go:67,120`
  (framework `miniapp/contract` classes — distinct taxonomy, not
  execution classes); `cmd/studio/app.go:53-55`,
  `appreview.go:40-104` (`app new/validate`, Test: not_run);
  `generate/` + `genbuild/` + `geninput/` lane;
  `miniapps/leadestimate/` (Miniapp 1 G4 evidence);
  `orch/`, `grants/`, `receipts/`, `approve/` (Studio-internal
  precedents, correctly unshared).
- Could not verify: live provider API shapes (taken from SKILL
  docs); DBOS-vs-native performance (no implementation to
  measure — hence the deferral + triggers); owner approval UX
  preferences (review surface is specified, not user-tested).
