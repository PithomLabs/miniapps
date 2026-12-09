# M2 implementation note: estimator-pro (Mom-n-Pop conversion 1 of N)

Conversion-program workspace: `/home/chaschel/Documents/go/mom_pop_miniapp`
(governed by `PLAN.md`, copy of the Studio conversion plan).
Source: `skills/estimator-engine/SKILL.md` v1.0.0 (tiered pricing
rules, calculation rules 1–6, pitfalls 1–7, verification checklist).

## Selected slice

Port the deterministic pricing engine as a Go CLI Miniapp:
property input → tier/flat pricing → addons → total ± range →
persisted DRAFT estimate with sequential EST-YYYY-NNNN number.
Zero external dependencies (pure compute + Miniapp-owned Postgres).

## Purpose / users / inputs / outputs

- User: workspace operator (realtor ballparks, website-form pricing,
  pre-visit qualification).
- Input: property JSON (address, type rescomm|apartment, sqft or
  bedrooms 1–3, region standard|premium, addons[]) + idempotency key.
- Output: estimate number, line items (desc/qty/unit/unit-price/
  total/notes), subtotal=total, ±range, confidence, assumptions,
  valid_days, DRAFT-marked; persisted + JSON to stdout.
- External deps: NONE. Postgres in a Miniapp-owned local container.

## Acceptance criteria

1. Rescomm tier lookup, minimums, per-sf addons, tier-based
   cigarette-ext flat fee — all per SKILL calculation rules.
2. Apartment flat-by-bedroom + premium surcharge + flat addons.
3. Unknown addon code ⇒ actionable error (never invented pricing).
4. Same key twice ⇒ same estimate number + result, single record.
5. Estimate numbers sequential per year (EST-YYYY-NNNN), gap-free:
   counter bump + insert share one tx; duplicates roll back before
   consuming a number (fast-path SELECT + errDuplicate rollback).
6. Range = ±configured %; confidence + assumptions recorded.
7. Invalid input ⇒ field errors, nothing persisted (exit 2).
8. Kill/restart mid-write ⇒ zero partial rows; re-run completes once.

## Key assumptions (explicit, reversible)

- A1: sample rate card = SKILL's EXAMPLE numbers transcribed to
  cents, marked SAMPLE (structure ported, values illustrative).
- A2: confidence rule (SKILL gives no formula): high = all inputs
  complete + standard region; medium = premium region or addon
  present; low = NEEDS_REVIEW inputs. Documented here as Miniapp
  policy, not source truth.
- A3: region is an explicit input (is_premium_region), not
  address-derived (no geocoder; address stored for the record).
- A4: module path `github.com/PithomLabs/miniapps/mom_n_pop` (migrated from `mom-pop-miniapps/...`)
  is a placeholder until the owner creates the repo.
- A5: Studio checkout path in the lane `replace` directive is
  this machine's; owner adjusts if Studio moves.

## Exclusions (NOT in this slice)

- CRM writes, QuickBooks estimates, emails/PDFs, batch realtor
  lists (later Miniapps / Studio orchestration).
- Website form frontend; agent/Telegram mediation.
- Any UI; any Studio runtime linkage.

## Kernel posture

Same as Miniapp 1: no K5–K8 library exists; this slice needs none
(no external effects, no retries). Domain Postgres + per-tenant
idempotency keys + append-only events, shaped for the future swap.
Recorded dependency, no forked semantics.

## Layout (new convention: Miniapp runtime is its OWN module)

- `estimator/` — own `go.mod` (stdlib + pgx only): CLI, domain,
  store, migrations, config, tests, README. Structural proof of
  zero Studio imports (`go list -m all` shows no Studio module).
- `spec/` — intent.md, generation-input.json, miniappspec.json,
  provenance.json for estimator-pro.
- `specbuild/` + root `go.mod` — lane tooling with a `replace`
  directive to the Studio checkout (runs genbuild validation).
- `Taskfile.yml` — `estimator:*` namespace mirroring Miniapp 1
  targets (env, db:up/down, build, test, test:db, check, spec, demo).

## Verification (T1→T2→T3)

T1: tier/minimum/addon/surcharge/range unit matrix from the SKILL's
worked examples (2500sf standard+pet+surface=$4,875;
2-bed premium+cigarette=$1,650; 2000sf=$3,900) + config + strict
input + boundary tests. T2: disposable Postgres — submit/dedup/
concurrency/invalid-atomicity/sequence/kill-restart/secret-hygiene.
T3: full regression + CLI behavior + deps proof. Live-provider N/A
by construction (zero deps).
