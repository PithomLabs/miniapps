# A-22 — Neon-readiness procedure (P11 input; execution is owner-terminal)

**Date:** 2026-12-08. Grounding: plan3 §12.2; `dbenv/neon.go` TLS policy (read:
verify-full mandatory remotely; loopback/pinned/explicit-disable locally).
DRAFT procedure — P11 executes after P0-EXIT + GO + branch authorization.

## Preconditions (owner-terminal, one time per branch)

1. Owner creates/confirms a NON-production branch-scoped PG18 database (P11 never
   touches a production branch; branch name recorded in evidence).
2. DSN delivered through the approved secret channel (never chat/repo); Studio
   `dbenv` binding carries endpoint identity + `sslmode=verify-full`.

## `neon:preflight` checks (fail fast, in order)

Endpoint identity matches binding · branch is the authorized non-prod branch ·
server reports PG18 · TLS verify-full handshake succeeds (lesser modes refused) ·
migration role vs app role separation holds · no conflicting sessions/migrations.

## `neon:test` legs (same suites as Docker, plus hosted-only proofs)

1. Full migration run on a fresh branch DB (River + domain, explicit migrate path).
2. Golden flows + fencing/budget concurrency suites (proves SQL-semantics parity).
3. PgBouncer transaction-mode leg: pooled runs must not rely on session state or
   advisory locks across transactions; migration connection stays separate/pinned.
4. Recovery legs: connection loss mid-run, branch reset/recreate, migration-lock
   contention, transaction retry — each with expected-recovery assertions.
5. TLS/endpoint negative legs: wrong endpoint, downgraded mode, unknown CA — all
   fail closed with typed errors.

## Evidence + cleanup

Proof manifests name the exact branch/endpoint (IDs, never DSNs); every leg records
pass/fail/skip with the Docker-parity comparison. Teardown drops ONLY run-scoped
databases created by the procedure (reaper-style ownership labels); shared or
production-adjacent state is never touched.
