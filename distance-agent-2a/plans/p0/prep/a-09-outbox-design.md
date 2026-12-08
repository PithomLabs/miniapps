# A-09 — Core outbox/worker design on `t1/river` (P4 input)

**Date:** 2026-12-08. Grounding: A-04 (adapter verified), `TenantAuth`/`TenantArgs`,
K6 `idempotency.Store`, plan3 §7.2. DRAFT design — P4 implements after P0-EXIT + GO.

## Job taxonomy (each embeds `*river.TenantArgs`, tenant-stamped via `EnqueueTx`)

| Kind | Trigger | Unique key (`river:"unique"` subset) | Worker does |
|---|---|---|---|
| `slack.inbound` | Events API webhook row commit | `{slack_event_id}` + ByPeriod 24 h | route → conversation → dispatch `agent.dispatch` |
| `agent.dispatch` | run request row commit | `{run_id}` + ByPeriod 24 h (ByState spans completed — period scoping keeps redelivery legal; A-04) | wake Sprite (HTTPS URL) / hand run lease; schedule `agent.poll` |
| `agent.poll` | dispatch (delayed) | `{run_id, attempt}` | check run state; re-dispatch or dead-letter on deadline |
| `effect.execute` | approved effect envelope | `{effect_id}` (effect = idempotency key) | K6-claim effect key → authorize → execute → receipt |
| `notify.send` | notification row | `{notification_id}` | deliver via allowlisted webhook/connector; reconcile UNKNOWN |
| `sweep.stuck` | periodic (River `PeriodicJobs`) | n/a (singleton by kind+queue) | requeue expired leases; age stuck work to needs-owner |
| `reconcile.unknown` | periodic + on-demand | `{subject_type, subject_id}` | query provider / stable key; resolve UNKNOWN → done/failed |

## Transactional shape (the §7.2 pattern, concrete)

Inbound commit (single `pgx.Tx`): insert message + dedup row (`slack_event_id` unique)
+ conversation update + run-request row + `EnqueueTx(agent.dispatch)`. Commit ⇒
durable acceptance; ack Slack only after commit (A-14 ordering).
Effect commit (single `pgx.Tx`): K6 `Claim` on `distance/effect/{effect_id}` →
generation check → budget check → provider call → outcome record + receipt row.
Provider ambiguity ⇒ record UNKNOWN + enqueue `reconcile.unknown`; never blind retry.

## Fencing composition (no new primitive)

- Delivery fencing: River `FencingMiddleware` (tenant → ownership → K6 delivery claim).
- Effect fencing: worker's own K6 keys (`distance/effect/*`, `distance/notify/*`) with
  `Adopt`-on-expiry single-winner; generation bump observed via fence handle.
- `TenantAuth.VerifyTenant`: Core-local (tenants table); `ErrTenantUnknown` permanent.

## Queues, budgets, dead-letter

Queues: `inbound` (fast), `agent` (bounded concurrency = Sprite capacity + 1),
`effect` (default), `sweep` (singleton periodic). `MaxAttempts` = adapter default
(`2 × durable.DefaultMaxAttempts`) unless P4 load tests justify tightening.
Exhausted ⇒ `failed/needs_attention` conversation state + dead-letter row with
documented replay op (re-enqueue by stable key; K6 makes replay safe).

## Migrations

`river.MigrateUp` runs from Core's explicit migrate path (never worker start);
`MigrationVersions` pinned in P4 evidence. River tables live in Core's DB, Core-owned.
