# A-04 — River semantics verification (closes plan3 §3.3 for the worker)

**Date:** 2026-12-08. Sources: `t1/river/{adapter,migrate,tenant}.go` (fully read),
upstream `river-0.51.2` source (`insert_opts.go`, `client.go`). No URL guessing —
local source is the evidence.
**Reconciliation 2026-12-08 post-G7:** findings stand; G7 was rename-only
(zero API/behavior change, full Studio suite green). Module path is now
`miniapp-studio/t1`; River v0.51.2 + pgxv5/rivertype pins verified unchanged
in current `t1/go.mod`. Consume via `t1/v0.1.4`.

## Verified properties (each traced to source)

1. **Module/version:** `github.com/riverqueue/river v0.51.2` +
   `riverdriver/riverpgxv5` + `rivertype`, required by `miniapp-t1/go.mod`. Pinned.
2. **Same-transaction enqueue (outbox pattern):** client type is
   `riverqueue.Client[pgx.Tx]`; `EnqueueTx(ctx, tx, …)` wraps upstream
   `Client.InsertTx` (client.go:1946) — job row commits atomically with business
   writes. `Enqueue` (non-tx) exists; adapter directs transactional callers to `EnqueueTx`.
3. **Uniqueness/dedup:** upstream `UniqueOpts` (`insert_opts.go:102`): hash of kind +
   unique properties backed by a DB unique constraint; `ByArgs` supports full-args or
   `river:"unique"` struct-tag subsets (sorted keys, recurses into embedded structs);
   `ByPeriod`/`ByQueue`/`ByState` further scope it. Distance dedups Slack `event_id` /
   dispatch keys via unique jobs — mechanism confirmed.
4. **Retries:** `MaxAttempts` per client (adapter default `2 × durable.DefaultMaxAttempts`,
   pinned by test; never River's bare 25); per-job `InsertOpts` can tighten/loosen.
5. **Tenant fencing:** every job embeds `*TenantArgs`; `prepareEnqueue` verifies tenant
   via `TenantAuth.VerifyTenant` (`ErrTenantUnknown` = permanent) and stamps the
   verified ID (parameter wins; pre-set values never launder). Global
   `FencingMiddleware` enforces tenant → ownership → K6 delivery claim per job row:
   exactly-once EXECUTION of the row; workers own exactly-once EFFECTS via their own
   K6 keys (`kernel/idempotency`).
6. **Migrations:** explicit `MigrateUp` via `rivermigrate` over the app pool; never
   auto-migrated at worker start; `MigrationVersions` introspects without touching the DB.
7. **Lifecycle:** `Runner{Start,Stop,Client}` seam — a separate worker process later
   without changing business contracts; `PeriodicJobs` supported (polling/sweeps).

## ByState semantics (residual CLOSED from upstream source)

Default `ByState` = {available, completed, pending, running, retryable, scheduled}:
uniqueness spans all live states, INCLUDING completed jobs. Consequence for A-09:
a redelivery reusing an identical unique key is blocked while the original sits in any
listed state — so redeliverable dispatches MUST scope keys with `ByPeriod` and/or an
attempt suffix (A-09 amended: `agent.poll` uses `{run_id, attempt}`; `agent.dispatch`
uses `{run_id}` + 24 h period). Within-window duplicates converge via K6 replay.

## Verdict

`t1/river` satisfies every plan3 §3.3/§7.2 demand (module path, version, tx
integration, retry/uniqueness, outbox fit). A-09 designs Core's worker on it. DBOS
stays excluded (evidence: `w1pilot/`-only usage per P0-2 grep).
