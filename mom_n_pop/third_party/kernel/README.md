# Miniapp Kernel v0 library (K1/K2/K3/K4/K6 in WU-KLIB)

Closed, versioned Go surface per roadmap8.3 §3.7. Own Go module
(`github.com/PithomLabs/miniapp-studio/kernel`, canonical path since G7): stdlib + pgx only — requiring it adds no Studio
dependency, ever.

Layout: `identity/` K1 · `tenant/` K2 · `authz/` K3 · `audit/` K4 ·
`idempotency/` K6 · `journal/` K5 · `retry/` K7 (pure, no store) ·
`receipts/` K8 · `pgstore/` THE canonical Postgres adapter (K4/K5/
K6/K8 stores + Class C cursors, one pool, one migration path — one
adapter is the owner invariant; a second is a defect) ·
`kerneltest/` conformance suites (every primitive + runner, memory
+ Postgres) · `minirun/` Class B/C runners (tick dedup, cursor
batches, DoEffect authz+journal+receipt+audit composition) ·
`dryrun/` golden-plan harness (memory-only scenarios, fixture
conventions in its doc comment).

Conformance rule: memory implementations and the Postgres adapter
run the SAME `kerneltest` suites. Green on both = contract holds.

Operate from the repo root (`kernel:` namespace — see
`Taskfile.kernel.yml`): `task kernel:test` (T1, no DB),
`task kernel:test:db` (T2, Neon PG18),
`task kernel:check` (static gate).
