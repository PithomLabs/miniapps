# Mom-n-Pop Skills → Miniapp Studio conversion plan v1

Plan-only deliverable. No implementation, Neon, credential, commit,
or push authorization is granted by this file.

Source: `/home/chaschel/Documents/go/Mom-n-Pop-Skills-main`
(16 Hermes-format SKILL.md prompt modules ≈3,800 lines + 4 Python
scripts, zero tests, MIT). Target: Miniapps under `miniapps/`
following the Miniapp 1 (`leadestimate`) precedent.

## 0. Source triage (evidenced)

| Class | Skills | Convertible? |
|---|---|---|
| Pure deterministic | estimator-engine (tiered pricing, config-driven), financial-analysis (compute over data) | YES — Go CLI + operator config, like Miniapp 1 |
| Domain-datastore | crm-lite (SQLite customers/leads/activities/estimates/comms) | YES — Miniapp-owned Postgres, pipeline statuses preserved |
| Provider-coupled | stripe-payments, stripe-link-cli, quickbooks-online, mailchimp-integration, outlook-graph, grasshopper-voicemail-monitor | YES, bounded — userland adapter + contract + contract tests; live = NOT RUN without owner creds |
| Orchestrator | lead-to-payment (draft→approve→execute chain) | NOT a Miniapp — orchestration + approvals stay Studio-side (orch/, approve/, K2 ceremonies); its STAGES become Miniapps |
| Agent-behavior prompts | agent-cheatsheet-builder, small-business-ai-transformation, small-business-website-spec, hermes-production-ops | NO — process docs, not deterministic behavior; keep as references |
| Provider scripts | construction-agent (4 Python: Gmail/Drive/JobTread) | PARTIAL — study as adapter references when that provider is scheduled |

Key invariant to preserve (source README): **draft → owner approval →
execute** for anything spending money, communicating externally, or
writing accounting. Maps to: Miniapps produce DRAFT artifacts +
approval-ready evidence; execution authority stays with Studio
approval surfaces (existing `approve/` + K2 activation ceremonies).

## 1. Conversion sequence (one Miniapp per slice, Miniapp 1 first as reference)

- **M2 — estimator-pro.** Port estimator-engine tiers (regions,
  sqft bands, minimums, addons, severity multipliers). Pure
  computation; operator rate card (SAMPLE-marked). Option: extend
  Miniapp 1's pricer instead of a new binary — decide at
  implementation from duplication cost; default separate (small,
  focused, composable).
- **M3 — crm-pipeline.** Port crm-lite data model to Miniapp-owned
  Postgres (customers, leads, activities, pipeline statuses);
  lead ingest + status transitions + comms log; idempotent ingest.
- **M4 — pay-link (Stripe, bounded).** Userland Stripe adapter:
  draft payment-link creation as pure request-builders + contract
  tests against Stripe API docs/SDK types; live execution NOT RUN
  without owner test-mode keys; records link drafts durably.
- **M5+ — quickbooks/mailchimp/outlook/grasshopper.** Same bounded
  adapter pattern, scheduled by owner value. Construction-agent
  scripts inform the Google/JobTread adapters when scheduled.
- **Orchestration (deferred, Studio-side).** lead-to-payment stages
  wire into Studio `orch/` + approvals only after M2–M4 exist. NOT
  a Miniapp; no Miniapp-to-Miniapp calling.

Each slice gets its own Step-B implementation note (purpose,
acceptance, assumptions, exclusions) before code — one page max.

## 2. Per-Miniapp machinery checklist (how Studio compliance is ensured)

Every conversion MUST produce all of these; a slice missing any
item is not done:

1. **Spec lane:** `intent.md` + `generation-input.json` → existing
   `genbuild` lane (`specbuild/` runner) → strict-validated
   `miniappspec.json` + `provenance.json` (spec digest pinned,
   model step labeled RUN or NOT RUN — never implied).
2. **Layout convention:** `miniapps/<slug>/` with README, `config/
   *.sample.json` (SAMPLE-marked), `migrations/`, tests, and a
   `Taskfile.miniapp<N>.yml` included from root (namespace per
   Miniapp; targets: env, db:up/down, build, test, test:db, check,
   spec, demo).
3. **Zero Studio linkage:** `TestNoStudioImports` equivalent in
   every Miniapp + `go list -deps` proof (stdlib + pgx only);
   `specbuild/` alone may import Studio (lane tooling, documented).
4. **Miniapp-owned Postgres:** docker-disposable for T2; DSN from
   env, never logged (canary test); migrations embedded + versioned;
   single-tx writes; per-tenant idempotency keys; append-only
   domain events; NO Studio Neon reads/writes.
5. **No invented business rules:** every price/threshold/policy from
   operator config with validated shape; samples marked SAMPLE.
6. **Draft-first provider posture:** no live provider call without
   owner credentials + explicit authorization; contract tests prove
   request shapes; live legs labeled NOT RUN.
7. **Kernel posture:** no K5–K8 reimplementation (domain schema +
   UNIQUE keys + append-only log only, shaped for the future swap);
   recorded per-Miniapp dependency note.
8. **T1→T2→T3 gates:** unit/static → disposable-DB integration
   (incl. duplicate, invalid-leaves-nothing, kill/restart recovery
   where a tx exists) → full-slice regression; PASS/FAIL/SKIP/
   NOT RUN distinguished; versioned `tee` logs for owner batches.

## 3. Boundaries

- Frozen roadmap8.3 + Kernel v0 respected; no new Kernel
  primitives; no platform abstractions for one Miniapp; provider
  logic in Miniapp userland; no first-party UI; no GitHub/deploy
  authority in Miniapps.
- prompt62 owns `server/` + `e2e/` (read-only); K2 re-review is
  APPROVED but owner acceptance is separate — no dependency either
  way; K3 remains unauthorized (no admission shortcuts).
- Standing principles apply: Taskfile-first, affected-tests-only,
  owner-terminal for Neon/credentials/live/model-spend, SKIP≠PASS,
  no commits/pushes, stop-and-report on §7-class blockers only
  (missing creds/sandboxes = bounded NOT RUN, not blockers).
- Source repo is READ-ONLY input: never modify Mom-n-Pop-Skills;
  license (MIT) + attribution recorded in each Miniapp README.

## 4. Definition of done (per Miniapp)

Runnable binary via Taskfile; documented inputs/rules/outputs/limits;
state persisted with duplicates + recovery proven; no false effect
success; boundaries intact (import lint + deps proof green); honest
evidence table; nothing incomplete called production-ready.
Program done when M2–M4 are delivered or the owner reprioritizes.
