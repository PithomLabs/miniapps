# API v3 booking-slice readiness-gap report (Gate 1 STOP)

**Date:** 2026-12-09. **Branch:** `distance/p4-core-durability` @ `c0b360e`
(verified live; tree clean). **Outcome: STOP — do not implement.**
Zero booking-path files changed. Gate 0 (dependency readiness) PASSED;
Gate 1 obligation (i) (business-state write) FAILED. All other Gate 1
obligations passed or were proven at the mechanism level (see
`v3-gate1-mapping.json`).

## The gap (precise)

The AP1-B1 slice, as pinned (`sdk v0.1.3`, `runtime v0.1.4`,
`kernel/t1 v0.1.4`), provides **no supported mechanism for Distance
to durably record or observe the booking business outcome**:

1. Task `Tx`/`Load` exist in code but are **outside the authorized
   slice** (binding `fx/NONCLAIMS.md` #1; AP1-B-01/SG-1-gated).
2. Handler-owned SQL / standalone pools are **contract-excluded**
   (spec §7.2: direct writes outside `Tx` are outside the contract;
   untracked side effects must not drive replay-relevant decisions).
3. No exported recorded-response readback exists (`recordedResponse`
   unexported; journal lookup needs the internal `EffectID` hex;
   `StepKey` belongs to the SG-1 step protocol, unused by the fx
   path; `fx` files no receipts; intake rows carry no outcome —
   all verified in pinned code, partly probed live in S4).
4. River completion and `Invoke` returns carry **no response value**,
   so the provider reference required by AGENTS.md §7.7 is
   unrecoverable through them.
5. Class A `Command`+`Tx` composition is outside the authorized B1
   slice and has no B1 completion trigger (signals/triggers are
   B-full/C/D scope) — rejected as approximation per instructions.

Without (i), the booking row can neither be confirmed with its
provider reference nor fenced against stale results at write time,
so end-to-end generation enforcement (iii) is also unprovable even
though its grant-revocation mechanism works (spike S3).

## What passed (resumption starting point)

- **Gate 0:** exact immutable set resolves, verifies, and builds
  `-mod=readonly` with zero replaces and no Studio checkout
  (`v3-gate0-proof.json`).
- **Budget (ii):** delivery-gate debit-once proven (S6: 8 racers →
  1 debit); pay-once-at-delivery design matches P4 single-payment
  semantics with no v3 debit surface needed.
- **K6 fencing (iv-a):** same-EffectID single-application,
  held-not-failed losers, replay convergence, redrive-past-expiry
  (S1); adopted-away workers cannot issue new mutations.
- **K3 permission (iv-b):** row-UPDATE revoke denies subsequent
  attempts with same-EffectID resume after restore (S3); R-GAP3
  residual explicitly carried (row-UPDATE only; no TTL/external
  reliance; no atomic-revocation claim).

## Smallest-change directions (proposals only — Studio decision required)

Any one of these, ratified and released, would reopen Gate 1; all
cross the repository boundary and need separate authorization:

- **(a)** A supported B1-scoped business-result observation verb or
  recorded-response read API keyed by logical business identity
  (not internal `EffectID`).
- **(b)** Ratifying Task-`Tx` for the booking write (crosses into
  SG-1/full-B scope — an architecture decision, not a patch).
- **(c)** A documented, conformance-tested Command+Job composition
  pattern with a supported completion signal (new scope ruling).

No Studio change was made or requested. No booking-path file was
touched. PR #6 remains at `c0b360e`, unmerged, CI untouched.

## Evidence

- `v3-gate0-v1.log`, `v3-gate0-proof.json` — dependency gate PASS.
- `v3-gate1-spike-v1.log` — S1/S3/S4/S6 transcripts (all green;
  S4 records the absent readback path).
- `v3-gate1-mapping.json` — per-obligation verdicts with proof
  pointers. Spike source is disposable (`/tmp/v3spike`, module
  cache only, containers reaped); rerun from the transcript if
  needed.
