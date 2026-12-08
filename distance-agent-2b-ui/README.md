# distance-agent-2b-ui — Role 2b Core + operator UI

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

## Status: scaffolding, not implementation

This directory currently holds this definition; Role 2b and UI implementation land
in their authorized phases. Nothing here executes today. Planning: see
`../distance-agent-2a/plans/` (P0 records, A-09…A-15 designs) and finding
F-STRUCT-01 (D-P1-05 evidence) for the build-layout constraint under review.
