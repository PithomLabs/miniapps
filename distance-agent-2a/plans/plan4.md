# Plan v4 — Implementation Plan for Distance Miniapps (Plan v3)

**Status:** Implementation-planning deliverable. **No implementation, Studio change, Fly/Slack/Neon operation, commit, or deployment is authorized by this document.** Awaiting owner instruction (GO or revisions).

**Date:** 2026-12-08
**Scope:** Convert `plan3.md` (§16 phases P0–P13) into dependency-ordered, evidence-gated work units for the coding agent.

## Inputs (all read in full)

- `plans/plan3.md` (888 lines) — frozen architecture authority. Product: Distance-essence reference Miniapp proving Role 2a (bounded conversational agent in a persistent Fly Sprite) + Role 2b (deterministic Core authority) + minimal operator UI, authored entirely through the real Miniapp Studio lifecycle.
- `plans/plan3_review.md` — **APPROVED for coding-agent handoff.** All six prior structural blockers resolved. Carries binding P0 obligations (see P0 under Steps below); approves planning/handoff, not implementation or deployment.
- Fresh local ground truth (observed 2026-12-08, planning turn): `PithomLabs/miniapp-studio` local `vision-v2.2 @ e3710849`; local tag `v0.1.3 → e3710849`; origin tags `v0.1.2 → eee6993`, `v0.1.3 → a9764b7`; **`origin/vision-v2.2` absent** (branch deleted or renamed since the v0.1.2 release); `origin/main @ 3b92290`. Local `miniapps/` contains only planning folders (`distance-agent-2a/`, empty `distance-agent-2b-ui/`); no canonical monorepo, `go.mod`, or `distance/` code exists locally yet.

## Goal

Produce the Distance essence reference Miniapp in the canonical `PithomLabs/miniapps` monorepo (`module github.com/PithomLabs/miniapps`, §3.1) by executing plan3's P0–P13 phases in dependency order, with every phase gated on named evidence and every owner-controlled decision explicitly approved — proving both the product (two golden workflows, two-way Slack, human-takeover fencing) and the framework (Studio authors, approves, admits, deploys, and evidences both roles with no manual bypass).

## Success criteria

The work is done when plan3 §22 exit criteria 1–19 are each satisfied with on-disk evidence, in particular: Role 2a amendment approved; migration matrix approved; zero Studio-`internal` imports; stateless-per-turn Sprite with Core-owned durable state; durable outbox + wake/reconnect + reconciliation specified and tested; demo vs production topologies separately gated; Slack inbound/outbound paths separately proven; model Connector verified against the real org; takeover/budget/idempotency invariants deterministic; zero-CLI local setup on Docker PG18; both roles built via the real Studio lifecycle (P8); G1/G2 budget loop evidenced; Studio-managed networking with installer audit, negative-connectivity tests, and automatic private-HTTPS fallback.

## Key decisions (carried, not reopened)

1. **P0-first gating (from both reviews).** Nothing proceeds past P0 without: revalidated Studio baseline, resolved `v0.1.3` SHA, approved Role 2a amendment, dependency map, migration matrix, Fly6PN audit, and Connector verification. These are discovery gates, not hidden assumptions.
2. **Baseline divergence is expected, not exceptional.** The review asked to verify `v0.1.3` against `origin/vision-v2.2 @ 1239434`. Observed state already diverges: `1239434` is v0.1.1-era, `v0.1.3 → e3710849` locally, and the remote branch is absent. P0-0 records the divergence, verifies local-vs-origin tag agreement (peel `a9764b7`), revalidates W0/Phase 0–5 against the tagged baseline per §16, and names the canonical live baseline. No silent substitution of `main` or an untagged checkout (Addendum D).
3. **Budget authority (review recommendation, owner to confirm at P0-7).** Role 2b owns the budget cap and authoritative spend evidence; Gate 1/Gate 2 are human decisions surfaced as `pending` items in Distance's Needs-you bucket. No new Studio authority unless P0 proves one is required.
4. **Three-lane Studio refinement (Addendum D).** Role-2a lane, Role-2b lane, and shared-platform/networking lane run concurrently only after shared interfaces and the roadmap amendment are frozen; file ownership stays disjoint; integration happens on a common branch with cross-lane regression gates. The `v0.1.3` tag is never moved; refined Studio code is released/tagged separately after green acceptance.
5. **Fallback preserves the contract.** If custom-6PN Sprite peering cannot prove least privilege, Studio automatically selects the private-HTTPS wake/callback provider with zero Miniapp code change (§10.2). Availability alone never selects Fly6PN.
6. **Demo proves function, never isolation.** Combined UI+Core Machine (demo) and three-unit topology (production-like) have distinct security claims and test gates (§5.1, §18.2, §22.7).

## Approach

Execute §16 phases P0–P13 strictly in dependency order. Each phase below names its work units, gate, owner (agent vs owner-terminal), and evidence. Two cross-cutting rules:

- **Studio lifecycle is the build path (P8), not a wrapper.** Both roles must pass intent → plan → approval → register → validate → PR → deploy through actual Studio operations. Anything hand-built around Studio counts as product exploration, never framework acceptance (§18.2).
- **Requirement-G claims name four things** (§18.2): the artifact/config, the Studio operation that changes it, the runtime behavior that changes, and the evidence proving it. No claim without all four.

## Steps

### P0 — Authority, repo, and contract discovery (FIRST DELIVERABLE, gates everything)

| ID | Work unit | Owner | Evidence |
|---|---|---|---|
| P0-0 | Revalidate live Studio baseline: resolve `v0.1.3` local-vs-origin (peel `a9764b7` vs `e3710849`), explain absent `origin/vision-v2.2`, name canonical baseline SHA, revalidate W0/Phase 0–5 status against it | agent | baseline record with SHAs, divergence note, W0 revalidation |
| P0-1 | Draft `roadmap-amendment-02-distance-role2a.md` per §4 (Distance-only bounded pilot; all frozen exclusions preserved) | agent drafts, **owner approves** | amendment text + approval record; **no Role 2a implementation before approval** |
| P0-2 | Dependency map: inspect real `go.mod`/public surfaces of Studio `kernel/`, `t1/`, River/workflow, `admit/`, `approve/`, projection/Item, SDK; certify zero `internal` imports; file smallest SDK-export proposal for any gap | agent | dependency map + gap proposals |
| P0-3 | Migration matrix: file-by-file old→new path, ownership, history treatment, Studio refs to update, acceptance proof; **no blanket `mv`** (§3.2) | agent matrix, **owner approves** | matrix + Studio test/CI proof plan |
| P0-4 | Audit supplied Fly6PN `install.sh`/README: license/provenance, token scope+expiry, `/48` route breadth, DNS mutation, peer ownership, Sprite-gen compatibility, teardown; verify custom-6PN Sprite-peering support and `fly wireguard create --network` currency | agent | audit report + provider recommendation for the §10.2 selection gate |
| P0-5 | Verify real org state: Slack Bot Connector identity/workspace/scopes/allowed Sprite; model Connector availability (OpenAI/Anthropic) and tool-calling support | agent inspects, **owner confirms** dashboard facts | connector record (identities, never secrets) |
| P0-6 | Name Sprite↔Core mTLS issuer/rotation mechanism and monorepo CI provider (review residuals) | agent | ADR entries |
| P0-7 | Resolve budget-authority ownership (Decision 3); **owner confirms** | owner | recorded decision |
| P0-8 | Inventory existing `distance/` code, `miniapp-studio-ui` patterns, Appendix B inputs; record scope boundary with sibling `distance-agent-2b-ui/` (currently empty) | agent | inventory + boundary note |

**P0 exit:** all rows evidenced; amendment and matrix owner-approved. Dependent phases stay locked until then.

### P1 — Monorepo foundation and example migration

Initialize `PithomLabs/miniapps` per §3.1 (single root module; no nested modules without owner-approved exception), root `Taskfile.yml`, `AGENTS.md`, `README.md`, `plans/tracker.md` + `plans/cards/` (stable IDs, dependencies, evidence paths, §13.3), CI (provider from P0-6). Migrate canonical examples per the approved matrix; update Studio refs to pinned immutable commit/tag; prove Studio build/test/CI green before removing any old Studio example content. **Gate:** matrix fully executed + Studio compatibility proof.

### P2 — Local-first foundation

Docker PG18, migration tree, local secrets (approved OpenBao pattern), synthetic seed, fake Slack/model/calendar adapters, one guided `setup`/`doctor`, local UI+Core+agent startup with forced kill/restart simulating Sprite sleep/wake. **Gate:** full local loop with zero Fly/Neon credentials (§12.1).

### P3 — Contracts and Role 2b data model

Version `distance-agent-runtime/v1` (§6.2 six tools with schemas, authority classes, timeouts, idempotency keys, fencing tokens, UNKNOWN semantics); conversation state machine (§6.5, serialized transitions + generation); domain schema (separate entities per §7.1 — never one generic `items` table); Item read-model projection contract (§3.4, adapter only if no public Studio API); API versioning. **Gate:** schema/migration tests + contract compatibility tests.

### P4 — Core durability and effects

Transactional inbox/outbox + dedup (§7.2, single-transaction inbound commit); River/approved worker integration (only after P0-2 verification of module path, tx semantics, retry/uniqueness); stable `run_id` dispatch; idempotent callbacks by `(run_id, tool_call_id)`; leases/attempts/deadlines; dead-letter + replay/reconcile; UNKNOWN reconciliation (never blind retry); booking hold/confirm/expiry + generic signed-webhook CRM first (§7.4, SSRF/TLS/size/timeout/signing enforced); generation fencing at the atomic effect boundary (§7.3, forced takeover-race test); race-safe budgets (§6.4). **Gate:** crash/replay/concurrency suite green.

### P5 — Role 2a agent runtime

Bounded turn loop per §6.1 (digest-pinned knowledge, scoped context via `StartAgentTurn`, budgeted tool choice, structured proposal, usage reporting); provider-neutral model adapter bound to the P0-5-verified Connector (Sprite-scoped grant, "Allow all Sprites" off); per-turn statelessness (§6.3 — no authoritative state on Sprite disk; cold wake re-registers and drains Core queue); transcript eval harness over a versioned corpus. **Gate:** prompt-injection, credential-isolation, and tool-authority refusal tests; untrusted-output schema validation.

### P6 — Two-way Slack (mandatory, §8)

Inbound: Events API webhook on UI/Edge — signature + timestamp/replay verification, challenge handling, DM + allowlisted-mention scope, `event_id` dedup through Core before ack, short-deadline ack with async processing, loop/oversize rejection, narrow service capability to Core. Outbound: Core-authorized send-scoped envelopes executed via the Fly Slack Bot Connector; delivery references recorded; ambiguous sends → UNKNOWN + reconcile. **Gate:** §8.3 acceptance incl. real-connector round trip in a dedicated test workspace (owner-approved), duplicate-delivery convergence, takeover-during-response fencing.

### P7 — Minimal UI (§11)

Server-rendered Go UI reusing `miniapp-studio-ui` visual patterns (no Studio data-access coupling): three buckets, conversation/thread, agent status + knowledge digest + escalation reason, takeover/hand-back, receipts, Slack source indication, outage/UNKNOWN/retry states. Security: Core read-API only, server-side session/tenant, CSRF + idempotent POSTs, `html/template` escaping, no arbitrary tool invocation. **Gate:** UI security + read-separation tests.

### P8 — Real Studio lifecycle (framework proof, §18.2)

Author/configure **both** roles through Studio Role 1 workflow; Studio plan/spec/manifest as the source of deployment and policy digests; policy/knowledge/threshold changes via approved artifact/ceremony without Core source edits (threshold-flip test per §18.2 example); admission checks on agent manifest/tool surface; independent role deployment/versioning; evidence records digests/versions/grant identities/approvals; Connector/capability revocation → tested fail-closed. **Gate:** end-to-end authoring + governance proof with zero manual bypass.

### P9 — Demo Fly deployment

One UI+Core Machine (separate processes/ports, process-scoped secrets) + independent persistent Sprite; Studio-managed connectivity provisioned/reconciled with zero developer CLI (§10.3.4); real Slack round trip. **Gate:** functional demo acceptance; explicitly **not** a production-isolation claim (§22.7).

### P10 — Production-like security topology

Separate public UI Machine, private Core Machine on a dedicated custom 6PN, independent Sprite peer; narrow UI→Core route (Flycast/relay) proven non-public; Studio-managed peer rotation (make-before-break, never auto-`REPLACE_PEER`) and ownership-verified revocation; positive + negative connectivity tests; app-level mTLS + request auth regardless of route (§10.2). **Gate:** three-unit security proof; no org-default-network assumption. Falls back to private-HTTPS provider automatically if least privilege is unprovable (Decision 5).

### P11 — Neon readiness (§12.2)

Branch-scoped PG18 (never production branch for destructive tests); same migrations/SQL; `sslmode=verify-full` with fail-closed endpoint guard; migration-vs-pool separation honoring PgBouncer tx-mode limits; connection-loss/branch-reset/retry/lock tests. **Gate:** Neon acceptance tier green; local remains credential-free.

### P12 — Owner business loop (§14)

Gate 1 (one-page plan → armed budget cap; no spend before approval); autonomous execution with all-in cost accounting (model, Fly, Neon, Slack, provider); hard pause at cap (pending Needs-you item, no continue-and-notify-later); Gate 2 ship/no-ship on verified evidence; three ledger-backed metrics (cash-in from verified webhooks/synthetic events only, all-in cost, owner-minutes); weekly digest + kill/sunset **proposals** (owner authorization required for any destructive action). **Gate:** budget-race, hard-pause, and no-ship tests; figures traced to ledger evidence, never model estimates.

### P13 — Final acceptance and evidence (§18, §19, §21, §22)

Product scorecard (§18.1) + framework scorecard (§18.2); machine-readable proof manifests (exact SHA, tool/image digests, command, exit status, pass/fail/skip counts, artifact paths); PASS/FAIL/UNPROVEN/NOT RUN/OWNER ACTION labels; cost/latency baselines (§19, recorded not invented); reproducible teardown; explicit residuals (wake latency, cold-start, Connector availability, Fly6PN status, Neon gate, unproven isolation). **Gate:** §22 criteria 1–19 all evidenced.

## Validation plan

- **Adversarial program (§17):** every bullet becomes a test naming security boundary, attacker capability, expected refusal, and evidence artifact — injection, poisoning, forged Slack signatures, unauthorized tools/destinations, budget/turn excess, stale-generation effects, concurrent runs, duplicate outbox/lost callback/crash/hibernation, UNKNOWN reconciliation, revocation/outage, DNS/egress denial, UI session/CSRF/tenant, secret-leakage sweep (logs/traces/evidence/prompts/dumps/UI), budget-race + hard pause.
- **Acceptance tiers:** local Docker (default, complete) → Fly demo → production-like → Neon; each tier gated independently; lower tiers never blocked on higher-tier credentials.
- **Evidence discipline (§21):** stable-ID tracker cards, ADRs (amendment, stateless Sprite, wake model, connector custody, projection boundary, demo-vs-production), proof manifests bound to exact SHAs; historical evidence preserved; no transcript claim without its artifact.

## Risks and open questions

- **R1 — Studio baseline fluidity.** Remote branch absent; W0/sprint status must be re-read at P0-0, not assumed from older plans (§16 sequencing rule). Mitigation: P0-0 is the first deliverable; Addendum D lanes start only after it.
- **R2 — Tag agreement.** Origin `v0.1.3 → a9764b7` vs local `v0.1.3 → e3710849` peel-check pending at P0-0. If they disagree, stop for owner direction (re-tag vs re-baseline); never move the published tag silently.
- **R3 — Fly6PN provability.** Custom-network Sprite peering and narrow-enough isolation are unverified until P0-4 + P10 probes. Mitigation: automatic private-HTTPS fallback, same app contract.
- **R4 — Connector availability varies by org.** If no suitable model Connector exists, stop per §9: owner enables a Connector or approves a narrow alternative; never long-lived model keys in Sprite env.
- **R5 — Scope magnitude.** P0–P13 plus a new Studio networking capability is large. Mitigations are structural: amendment/matrix gates, dependency-ordered phases, fallback provider, per-phase evidence. No phase starts until its gate predecessors are green.
- **OQ1.** Owner confirmation of budget-authority placement (P0-7).
- **OQ2.** mTLS issuer/rotation + CI provider naming (P0-6).
- **OQ3.** Sibling `distance-agent-2b-ui/` is empty: confirm whether 2b/UI implementation planning stays in this plan or splits there (if split, P3/P4/P6/P7 units move with gates intact). **RULING 2026-12-09 (R-0, ADR-0002): implementation placement is decided — the canonical tree is `distance/` (2a → `distance/agent/`, 2b → `distance/core/` + `distance/db/`, UI → `distance/ui/`, contracts → `distance/core/runtime/v1/`); no relocation. The *planning-split* half of OQ3 keeps its consolidated default (planning stays in `distance-agent-2a/plans/`) unless separately decided.
- **OQ4.** Calendar/CRM providers stay fake/generic-webhook until owner names live providers (§20); revenue stays synthetic until a live provider is approved.

## Execution rules and boundaries

Taskfile-first and zero-CLI throughout (§13, §10.3.4): setup, tests, tracking, evidence, and deployment prep are agent/Studio-operated tasks; only credentials, approvals, and deployment authorizations are owner actions, each delivered as one frozen human-action request. Secrets never enter chat, repo files, Taskfile args, or unredacted evidence. Labels stay honest (PASS/FAIL/UNPROVEN/NOT RUN/OWNER ACTION). No `curl | bash`, no unpinned artifacts, no Miniapp-side WireGuard code, no Studio-`internal` imports, no second credential store or approval authority, no production-branch mutation, no third business vertical. plan3's planning-only notice remains in force until the owner issues phased GO instructions; this plan4 requests none by itself.

## Sources (all inspected this run)

- `/home/chaschel/Documents/go/miniapps/distance-agent-2a/plans/plan3.md` (lines 1–888, full read)
- `/home/chaschel/Documents/go/miniapps/distance-agent-2a/plans/plan3_review.md` (lines 1–90, full read)
- `git` state in `/home/chaschel/Documents/go/miniapp-studio` (tags, `ls-remote`, log, status) and directory listings of `/home/chaschel/Documents/go/miniapps/` — read-only probes, 2026-12-08
- Platform facts beyond these (Fly/Slack/Neon docs, dashboard state) are explicitly **not** asserted here; P0-4/P0-5/P11 revalidate them per plan3 Appendix A.
