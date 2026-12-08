# Autonomous-work backlog (alongside the owner-gate tracker)

**Date:** 2026-12-08. Classification: `AUTONOMOUS` (do now) / `OWNER-GATED` (needs
human decision) / `PHASE-GATED` (needs phase authorization) / `DEPENDENCY-BLOCKED`
(needs another task first). Preparation never assumes gate outcomes: where a design
needs a gated value it is parameterized, and where it needs a gated *decision* the
assumption is marked with its fallback delta.

## AUTONOMOUS (prioritized; dependency order)

| ID | Task | Output | State |
|---|---|---|---|
| A-01 | Backlog + dependency analysis | this file | DONE |
| A-02 | Example-import audit: exact Studio imports per example (sharpens matrix rows) | `prep/a-02-example-imports.md` | … |
| A-03 | `third_party/sdk` fork analysis (what each fork carries; dedup target) | `prep/a-03-sdk-forks.md` | … |
| A-04 | River semantics verification: `t1/river` adapter read + upstream docs (tx, retry, uniqueness, outbox fit) | `prep/a-04-river-verification.md` | … |
| A-05 | Slack Events API contract verification (signature, retries, ack deadline; upstream docs) | `prep/a-05-slack-contract.md` | … |
| A-06 | Fly Sprite/6PN/connector docs revalidation vs plan3 App. A snapshot | `prep/a-06-fly-revalidation.md` | … |
| A-07 | Studio lifecycle operation map: real ops for intent→…→deploy (P8 de-risking) + gaps | `prep/a-07-studio-ops-map.md` | … |
| A-08 | studio-ui pattern extraction (server/render/session/reader; P7 reuse list) | `prep/a-08-ui-patterns.md` | … |
| A-09 | Outbox/worker design on verified `t1/river` (P4) | `prep/a-09-outbox-design.md` | after A-04 |
| A-10 | Conversation state-machine design (P3) | `prep/a-10-state-machine.md` | … |
| A-11 | `distance-agent-runtime/v1` contract draft (P3/P5; DRAFT, G1-fenced) | `prep/a-11-runtime-contract.md` | … |
| A-12 | Domain schema draft (P3; entities → tables/keys/migration strategy) | `prep/a-12-domain-schema.md` | … |
| A-13 | Fencing + budget enforcement design (P4; tx shapes, takeover races) | `prep/a-13-fencing-budgets.md` | … |
| A-14 | Slack ingress/egress design (P6; parameterized by G3 values) | `prep/a-14-slack-design.md` | after A-05 |
| A-15 | UI route + Core read-API design (P7) | `prep/a-15-ui-design.md` | after A-08 |
| A-16 | Studio-managed networking capability design (lane C / P10; mapped to real `fly/` interfaces) | `prep/a-16-network-capability.md` | after A-06 |
| A-17 | P9/P10 deployment topology + manifest designs (parameterized by G3) | `prep/a-17-deploy-design.md` | after A-06, A-16 |
| A-18 | Tracker/cards schema design (P1) | `prep/a-18-tracker-schema.md` | … |
| A-19 | CI workflow design (P1; G6-substitutable provider) | `prep/a-19-ci-design.md` | … |
| A-20 | Taskfile surface design (P1/P2) | `prep/a-20-taskfile-design.md` | … |
| A-21 | P1 work package (composes matrix + A-02/A-03/A-18/A-19/A-20; execution-ready spec) | `prep/a-21-p1-work-package.md` | after A-02,A-03,A-18,A-19,A-20 |
| A-22 | Neon-readiness procedure (P11; branch/TLS/PgBouncer/recovery checklists) | `prep/a-22-neon-procedure.md` | … |
| A-23 | Business-loop design (P12; G4-assumption marked + fallback delta) | `prep/a-23-business-loop.md` | … |
| A-24 | Adversarial test-case catalog (§17 → executable specs) | `prep/a-24-test-catalog.md` | … |
| A-25 | Failure-model / FMEA doc (sleep/wake, UNKNOWN, revocation, races, outages) | `prep/a-25-failure-model.md` | … |
| A-26 | G3 request refinement (exact dashboard paths from A-06) | update `p0/p0-owner-gates.md` | after A-06 |

## OWNER-GATED (see `p0/todo-owner-actions.md`)

OWNBLOCK-G1 (amendment), G2 (matrix), G3 (connectors), G4 (budget), G5 (SDK tags),
G6 (scope/CI/mTLS). No preparation proceeds *through* any of these gates.

## PHASE-GATED (locked)

P1–P13 execution: needs P0-EXIT + explicit phased GO. Designs above are the
execution-ready inputs, not execution.

## Dependency graph (blocking edges only)

A-09←A-04; A-14←A-05; A-15←A-08; A-16←A-06; A-17←A-06,A-16; A-26←A-06;
A-21←A-02,A-03,A-18,A-19,A-20. All other AUTONOMOUS items are dependency-free.

## Extension (2026-12-08, post-P1-now approval): A-27…A-30 ALL DONE

| ID | Task | Output |
|---|---|---|
| A-27 | P1-later work package (lane/host migration spec) | `prep/a-27-p1-later-package.md` |
| A-28 | G7 rename execution spec (inventory + procedure + tag plan) | `prep/a-28-g7-rename-spec.md` |
| A-29 | Local-gate miniapps provisioning proposal + coverage-gap record | `prep/a-29-localgate-miniapps.md` |
| A-30 | P2 entry checklist (prerequisites, not execution) | `prep/a-30-p2-entry.md` |

No further autonomous preparation exists: everything not done is owner-gated
(G3b, G7, merges, local-gate-lane + P2 authorizations) or phase-gated (P1-later
execution, P2+). Next: owner acts; agent resumes on authorization.

## Completion ledger (2026-12-08)

A-01…A-26: ALL DONE (see above for the A-27…A-30 extension). Evidence: `prep/a-02…a-25` (24 docs) + gate-file amendments
(G5 scope ×3 files, G3 paths, G2 spec link). Residuals closed during execution:
A-04 ByState (→ A-09 dispatch amendment), A-07 register op (`codeRegister`/
`RegisterCode`), A-02 G5 scope (runtime tag + root pseudo-pin). Open by design
(owner/phase territory, NOT autonomous): OWNBLOCK-G1–G6, P0-EXIT, P1–P13 execution.
No further AUTONOMOUS item exists: every preparation that is outcome-independent is
written; everything else needs a gate decision or phase authorization. Next: owner
resolves G1–G6 (G5 critical path), then phased GO starts P1 from A-21.
