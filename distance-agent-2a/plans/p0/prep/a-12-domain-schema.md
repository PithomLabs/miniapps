# A-12 — Domain schema draft (P3 input)

**Date:** 2026-12-08. Grounding: plan3 §7.1 (separate entities — never one `items`
table); A-10 transitions; A-09 jobs. DRAFT — P3 implements after P0-EXIT + GO.
Conventions: `id` = `text` PK (`<prefix>_<ulid-ish>`); all rows carry
`tenant_id`, `created_at`, `updated_at`; money in integer minor units; no nullable
FKs where a row cannot exist without its parent.

## Tables (Core-owned DB; Role 2b sole writer except where noted)

- `tenants(id, name)` · `projects(id, tenant_id→tenants, name)` · `users(id,
  tenant_id, handle, role)` — tenancy root. `VerifyTenant` reads here.
- `contacts(id, tenant_id, display_name)` + `channel_identities(id, contact_id,
  channel, external_id UNIQUE per channel)` — Slack user/channel/thread bindings live here.
- `conversations(id, project_id, contact_id, state, generation int NOT NULL DEFAULT 0,
  policy_digest, knowledge_digest)` — A-10 machine; `generation` fencing counter.
- `messages(id, conversation_id, direction, channel, thread_ref, body, sent_at)` +
  `interaction_events(id, conversation_id, kind, payload jsonb, at)` — comms + audit trail.
- `tickets(id, conversation_id, title, priority, assignee, status)` +
  `ticket_notes(id, ticket_id, author_kind, body)` — operational record.
- `bookings(id, conversation_id, resource, slot_start, slot_end, status
  [held/confirmed/expired/cancelled], hold_expires_at, provider_ref)` — hold/confirm/expiry.
- `knowledge_packs(id, project_id, version, digest UNIQUE, blob_ref)` +
  `policy_bundles(id, project_id, version, digest UNIQUE, blob_ref)` — digest-pinned,
  immutable once referenced by a run.
- `agent_runs(id, conversation_id, generation_at_start, status, budget_snapshot jsonb,
  usage jsonb, stop_reason)` + `run_attempts(id, run_id, n, outcome)` — run lifecycle.
- `tool_calls(id, run_id, tool, envelope jsonb, outcome, receipt_id)` — A-11 envelopes.
- `effects(id, conversation_id, kind, idempotency_key UNIQUE, generation,
  status [pending/authorized/executed/refused/unknown/done/failed], outcome_ref)` —
  K6-claimed at execution (A-09/A-13).
- `inbox_dedup(channel, event_id, conversation_id, at)` PK(channel, event_id) —
  Slack `event_id` + any channel dedup.
- `notifications(id, tenant_id, dest, body_digest, status, provider_ref, attempts)` —
  outbound delivery + reconciliation state.
- `budget_ledgers(id, scope_type, scope_id, window, spent_minor, cap_minor, version)` —
  optimistic-concurrency budget rows (A-13).
- `items_projection(conversation_id PK, bucket, title, subtitle, receipt_refs jsonb,
  updated_at)` — UI read-model ONLY, rebuilt from domain rows; never read back as truth.
- `audit_receipts(id, kind, mode, digests jsonb, actor, at)` — A-11 receipt vocabulary.

## Migration strategy

golang-migrate-style forward-only SQL under `distance/core/migrations/` (same tool
Studio uses: `migrate/v4`), one file per entity group, explicit down files only where
lossless. River tables via `river.MigrateUp` in the same migrate path (A-04).
PG18-compat: no advisory-lock-across-pool assumptions; `FOR UPDATE` row locks (A-10).

## Index discipline

Every FK indexed; `(tenant_id, …)` leading columns on hot paths; `effects(idempotency_key)`
unique; `inbox_dedup` PK; `items_projection` rebuilt by a tested projector (P3 proves
projection⇄domain consistency both directions — projection never authoritative).
