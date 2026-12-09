# distance-agent-2b-ui — Role 2b definition and planning home

## Role 2b: deterministic business authority

Role 2b owns every durable business record and is the sole authority for
consequential effects: tenants/projects/users, contacts and channel identities,
conversations (explicit state machine + monotonic generation fencing), messages and
interaction events, tickets, bookings (hold/confirm/expiry), digest-pinned
knowledge and policy versions, agent runs and attempts, tool calls, proposed /
authorized / executed effects, transactional inbox/dedup, notification delivery
and reconciliation, budget ledgers (optimistic, race-safe), UI read-model
projections, and audit receipts. Outbox dispatch runs on the verified River
adapter; ambiguous provider outcomes reconcile as UNKNOWN, never blind-retry.

## Operator UI: presentation only

A server-rendered Go UI (three buckets: Needs-you / Running-quietly / Done-today;
thread view; takeover/hand-back; receipts) that reads **only** Core's authorized
read API, holds no database credentials, and cannot acquire independent business
authority: every mutation is a narrow, CSRF-protected, idempotent POST that Core
authorizes and executes.

## Where the implementation lives (placement ruling, 2026-12-09)

Per the R-0 placement ruling (ADR-0002), the Distance application is
implemented under the canonical `distance/` tree, not in this directory:

- Role 2b Core: `distance/core/` (migrations, runtime contracts) and
  `distance/db/` (stores, state machine, projector, seed) — accepted P3
  allocation, extended by P4.
- Role 2a agent runtime (P5): `distance/agent/`.
- Operator UI (P7): `distance/ui/`.
- Test fixtures: `distance/fakes/`; local tooling: `distance/local/`.

This directory holds the Role 2b/UI definition and may hold UI-side
planning if a future decision splits it here. It is not an alternative
implementation root: nothing here executes, and no implementation PR
should place role code here. An earlier scaffolding note suggested
otherwise; it was superseded by the P2/P3 merges and the ruling.
Planning: see `../distance-agent-2a/plans/` (P0 records, A-09…A-15
designs) and finding F-STRUCT-01 (D-P1-05 evidence) for the
build-layout constraint record.
