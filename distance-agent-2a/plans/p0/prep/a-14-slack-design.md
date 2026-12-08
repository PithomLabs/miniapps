# A-14 — Slack ingress/egress design (P6 input; parameterized by G3)

**Date:** 2026-12-08. Grounding: A-05 (verified signature scheme), A-09 (jobs),
A-12 (`inbox_dedup`, `channel_identities`). DRAFT — P6 implements after P0-EXIT + GO.
Parameters (filled from G3, defaults marked `[G3]`): workspace ID, app ID, connector
connection ID, allowlisted channel IDs, bot user ID.

## Inbound path (Events API webhook on UI/Edge — never the Bot Connector)

1. `POST /slack/events` (public HTTPS): read raw body (cap 1 MiB, else 413) →
   verify per A-05 (timestamp window → HMAC → constant-time compare) → 401/403 on
   failure with zero Core contact.
2. Parse: `challenge` ⇒ echo `{challenge}` (URL verification, no state change).
   Else require `team_id == [G3-workspace]`, `api_app_id == [G3-app]`; drop
   `bot_id`-present/self events (loop shield); accept ONLY `message.im` (DM) and
   `app_mention` in allowlisted channels; reject oversized/unsupported with typed codes.
3. Forward to Core over the narrow service capability (UI/Edge holds NO DB/CRM/calendar
   credentials): Core tx inserts `inbox_dedup(channel='slack', event_id)` (conflict ⇒
   no-op), message row, conversation routing, run request, `EnqueueTx(agent.dispatch)`.
4. Ack Slack **after commit** (`200 OK`, fast — all work is async via River).
   Retries converge on the `event_id` PK: same row, no duplicate turn/send (A-24 proves).

Threading: `thread_ts ?? ts` binds the durable conversation; follow-ups route by
`(team, channel, thread)` → conversation lookup, created once.

## Outbound path (Core-authorized → Bot Connector send)

1. Agent proposes `respond` (A-11); Core authorizes (channel/recipient/consent/
   generation/text-policy/idempotency) and mints a send-scoped envelope:
   `{workspace, channel, thread_ts?, body_digest + exact body, generation, expiry
   (≤5 min), idempotency_key, action:"chat.postMessage"}`.
2. Role 2a executes ONLY that envelope through the `[G3-connection]` Bot Connector
   (path allowlist should permit exactly the send method — connector config note for G3).
3. Provider response (`ts`, `channel`) returns to Core; delivery row + receipt recorded.
   Timeout/ambiguity ⇒ `unknown` + `reconcile.unknown` (lookup by idempotency key /
   channel history window); never blind re-send.

## Test workspace discipline (P6 live leg)

Dedicated `[G3]` test workspace/channel; bot installed there and nowhere else;
cleanup procedure deletes test messages post-run (or uses ephemeral threads);
production channels/real customer data are never fixtures. Connector scope stays
minimal: sends + thread reads needed for reconciliation — no workspace-history scopes.
