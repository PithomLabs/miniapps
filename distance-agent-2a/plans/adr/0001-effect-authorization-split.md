# ADR-0001 — Split-transaction effect authorization (corrects A-09/A-13 single-tx shape)

**Date:** 2026-12-09. **Status:** accepted (D-P4-01). **Scope:** P4 effect path only.

## Context

A-09 §"Effect commit" and A-13 step 4 specify a single `pgx.Tx` that locks
the conversation row, checks generation, performs the K6 claim, checks
budget, calls the provider, and records the outcome + receipt — all atomically.

## Verified conflicts (D-P4-01 evidence, not assumptions)

1. **K6 claims cannot join a caller transaction.** `kernel/pgstore` runs every
   K6 operation as standalone pool statements (`Claim` =
   `INSERT..ON CONFLICT DO NOTHING`; `Adopt`/`Renew` = single conditional
   `UPDATE`s), and the pool is unexported by rule RU-A8 ("no Miniapp-reachable
   accessor returns pools or transactions"). There is no tx-join API, so a
   claim "INSIDE the same tx" after the generation check is unimplementable.
   (`river`'s `EnqueueTx` DOES join caller transactions — verified at upstream
   `client.go:1946` — so the A-09 *outbox* half of the design stands; only the
   K6-inside-tx half falls.)
2. **Provider calls must not run under held row locks.** A single tx spanning
   `FOR UPDATE … provider call … record` holds the conversation lock across
   unbounded network I/O (connection loss, slow providers, retries). Under
   contention this serializes all conversation work behind the slowest
   provider and risks lock pile-ups; under failure it couples tx abort to
   ambiguous external state. The authorization prompt explicitly requires
   proving this safe or adopting claims + reconciliation instead.

## Decision

Split effect execution into short transactions coordinated by K6 claims,
lease renewal, generation re-checks, and reconcile-gated adoption:

1. **Authorize (short tx, no I/O):** lock conversation row → compare envelope
   generation (mismatch ⇒ record refusal row, commit, return typed
   `stale_generation`) → budget check-and-debit (OCC) → record attempt row →
   commit. Locks held for microseconds of local SQL only.
2. **Claim (outside tx):** K6 `Claim(distance/effect/{effect_id}, ttl)`.
   Decided ⇒ return the recorded outcome (replay, no execution). Live lease
   held elsewhere ⇒ stand down (no steal). Won ⇒ proceed with a `Fence`
   bound to (key, generation); renew the lease across long calls.
3. **Execute (outside tx):** call the provider exactly as authorized (stable
   provider idempotency key = full `tenant/namespace/key` identity).
4. **Record (short tx, fenced):** re-check fence + current generation BEFORE
   deciding the K6 key. Fresh ⇒ `Complete(outcome)` + receipt row.
   Stale ⇒ record the `stale_generation` marker in domain rows, return it,
   and leave the K6 key undecided (no `Complete`/`Fail`: a stale worker
   must neither decide the effect nor poison the key for the legitimate
   owner; expiry + adoption govern handoff).
5. **Adopt path reconciles first:** any worker that `Adopt`s an expired,
   undecided claim MUST reconcile (provider query or stable-key lookup,
   evidence evaluated per K6 `ReconcileEvidence.Evaluate`) before executing,
   and executes only on qualifying evidence (`IdempotentSafe`, or
   `AuthoritativeAbsent` with fence advancement + lease expiry, or bounded
   owner attestation). Adoption never blind-fires.

## Amendment (D-P4-04): adoption routes through reconciliation

Step 5 is refined: a worker that finds an expired, undecided claim
does NOT adopt-and-execute. It adopts ONLY with a recorded
authorized-retry naming the live K6 generation (single-use binding in
`reconcile_records`); otherwise it enqueues `reconcile.unknown` and
stands down. The reconciler is the sole adoption-for-quiescence path
(auth-absent evidence) and the sole re-drive path (authorized-retry
records + execution re-enqueue). Rationale: an adopter can never
prove what the dead holder did, so only recorded evidence — never the
adopt itself — unlocks re-execution. Fresh claims still execute via
steps 1–4 unchanged.

## Consequences (invariants preserved, test obligations)

- Stale workers can neither pass fencing (double generation check: authorize
  + pre-record) nor steal claims (gen-check precedes claiming; record-time
  staleness leaves the key undecided; adoption is single-winner + reconciled).
- No lock is ever held across network I/O; every tx is bounded local SQL.
- Provider executes at most once per effect absent qualifying reconcile
  evidence; duplicates converge via decided-key replay.
- Required proofs (D-P4-05/08): forced takeover race (delayed provider +
  mid-flight takeover ⇒ late completion records `stale_generation`,
  provider ≤ once), adopt-reconciles-first (no blind re-fire after
  expiry), concurrent-claim single-winner, replay-returns-original.
- A-09's job taxonomy, queues, uniqueness strategy, and outbox
  (`EnqueueTx`) shape are unchanged. A-13's fencing/budget *invariants*
  are unchanged; only the transaction *mechanics* move to this shape.
