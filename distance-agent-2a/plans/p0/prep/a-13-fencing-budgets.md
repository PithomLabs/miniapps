# A-13 — Fencing + budget enforcement design (P4 input)

**Date:** 2026-12-08. Grounding: plan3 §7.3/§6.4; K6 `idempotency.Store` (read);
A-09/A-10. DRAFT — P4 implements after P0-EXIT + GO.

## Takeover fencing (atomic, at the effect boundary — never run-start-only)

1. Takeover/hand-back: `UPDATE conversations SET generation = generation + 1 …
   WHERE id = $1` (row lock held; A-10 transition row).
2. Every effect envelope carries the `generation` observed at proposal time.
3. Effect execution tx (single tx, A-09 shape): lock conversation row → compare
   envelope.generation to current → mismatch ⇒ `refused{stale_generation}`, zero
   provider contact, zero state change except the refusal row.
4. K6 claim on `distance/effect/{effect_id}` happens INSIDE the same tx after the
   generation check: a stale worker can neither pass fencing nor steal the claim.
5. Forced-race test (A-24): delay the provider call, take over mid-flight, assert the
   late completion records `stale_generation` and the provider was called at most once
   (reconcile, never re-execute).

## Race-safe budgets (Core is the enforcement point)

- `budget_ledgers` rows per scope (run / conversation / tenant+window) with `version`
  optimistic concurrency: check-and-debit in one conditional `UPDATE …
  WHERE version = $n AND spent + cost <= cap`; contention ⇒ retry-or-refuse (never overdraft).
- Run-start reserves the run envelope; each authorized tool/model call debits actuals
  from the usage report (A-11); exhaustion ⇒ `budget_exhausted` + hard pause
  (A-23): in-flight run drains, no new dispatch, Needs-you item emitted.
- Concurrent runs on one conversation serialize debits on the conversation ledger row
  (lock ordering per A-10: conversation → K6 claim → budget row — same order everywhere).

## Repeat-signature + rate caps

Tool-call loop detection: `(run_id, tool, args_hash)` counted in-run; repeats past
the cap ⇒ `refused{loop_guard}` + run flagged for owner review. Message rate and
response bytes enforced at the `respond` proposal check (A-11).

## What this design refuses (negative requirements)

- No fencing by timestamp comparison (clock skew is not authority).
- No budget check-then-act across two statements (TOCTOU overdraft).
- No agent-side budget trust: the contract's `budget_remaining` is advisory;
  Core's ledger is authoritative.
