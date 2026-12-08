# A-10 — Conversation state-machine design (P3 input)

**Date:** 2026-12-08. Grounding: plan3 §6.5; fencing/budget mechanics in A-09/A-13.
DRAFT design — P3 implements after P0-EXIT + GO.

## States (closed set; stored on `conversations.state`)

`new` · `active_agent` · `active_human` · `needs_owner` · `resolved` · `closed` ·
`failed` (alias `needs_attention` in UI copy — one stored value, `failed`).

## Transitions (each row = one serialized Core transaction on the conversation)

| From | To | Trigger | Side effects (same tx) |
|---|---|---|---|
| `new` | `active_agent` | durable inbound acceptance | create run request + `EnqueueTx(agent.dispatch)` |
| `active_agent` | `active_human` | takeover (UI POST) | `generation++`; fence old runs (their envelopes go stale) |
| `active_human` | `active_agent` | explicit hand-back (UI POST) | `generation++`; dispatch fresh run |
| `active_agent` | `needs_owner` | escalation / policy exception / budget pause | notify owner (Needs-you item) |
| `active_agent` | `resolved` | authorized completion path only | completion receipt; no further agent dispatch |
| `active_human` | `resolved` | human closes | completion receipt |
| `needs_owner` | `active_agent`/`active_human` | owner decision | `generation++` when returning to agent |
| `resolved` | `closed` | retention/closure policy (sweep) | archive markers; read-only thereafter |
| any active | `failed` | unrecoverable error / attempts exhausted | dead-letter row + replay op; conversation never lost |

## Edge semantics (plan3 §6.5 "must specify")

- **Reopen:** `resolved/closed → needs_owner` (owner action only), then normal routing.
- **Reassign:** contact/channel re-link is a domain update, not a state transition;
  in-flight runs keep their `(conversation, generation)` scope and are fenced, not migrated.
- **Duplicate inbound:** dedup by channel event ID before any transition (no-op on hit).
- **Cancellation:** owner cancel ⇒ `failed` with `cancelled` reason + revocation of pending
  envelopes (their K6 claims fail generation/budget checks if attempted).
- **Retry:** re-enqueue by stable key; K6 replay returns original outcome (no duplicate effect).
- **Stale work:** any worker observing a superseded `generation` stands down without
  recording (A-13); the sweep ages orphans to `failed` with evidence.

## Serialization

One conversation = one lock scope: `SELECT … FOR UPDATE` on the conversation row at
every transition (plus the K6 effect keys at effect time). Cross-conversation work
never shares a lock. Lock ordering (global, deadlock-free): conversation row →
generation check → K6 effect claim → budget row.
