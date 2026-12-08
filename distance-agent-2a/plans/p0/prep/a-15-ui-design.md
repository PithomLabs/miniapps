# A-15 — UI route + Core read-API design (P7 input)

**Date:** 2026-12-08. Grounding: A-08 (six studio-ui patterns), A-10/A-12 (domain),
plan3 §11. DRAFT — P7 implements after P0-EXIT + GO.

## Routes (Go server-rendered, zero JS; all POSTs CSRF + idempotent)

| Route | Method | Purpose |
|---|---|---|
| `/` | GET | three buckets (Needs-you / Running-quietly / Done-today) from `items_projection` |
| `/c/{id}` | GET | conversation thread: messages, agent status/last action, knowledge+policy digests, escalation reason, receipts, Slack source |
| `/c/{id}/takeover` | POST | human takeover (A-10 transition; returns fresh generation) |
| `/c/{id}/handback` | POST | hand back to agent (generation++) |
| `/c/{id}/resolve` · `/c/{id}/reopen` | POST | owner close / reopen-to-needs_owner |
| `/tickets/{id}` | GET | minimal ticket + notes (operational relevance only) |
| `/healthz` | GET | liveness (no secrets, no session needed) |

Outage/UNKNOWN/retry states render inline per conversation (never a blank page, never
a masqueraded 401 — A-08 pattern 4).

## Core read API (the UI's ONLY data path; UI holds no DB creds)

`GET /v1/ui/buckets?project=` → three bucket lists (from `items_projection`).
`GET /v1/ui/conversations/{id}` → thread view (messages + run summaries + receipts).
`POST /v1/ui/conversations/{id}/{takeover,handback,resolve,reopen}` → transitions
(CSRF + `Idempotency-Key` header; UI mints per render, A-08 pattern 4).
Auth: operator session resolved server-side by Core (tenant/project membership from
DB, never browser-supplied); UI forwards its session cookie over the private channel.
All responses bounded (page sizes, body caps); errors typed (`unknown`,
`retry_later`, `forbidden`).

## Security posture (mirrors A-08, corrected per §11.2)

- UI cannot invoke agent tools, read connector grants, or see model credentials.
- Demo Machine: UI and Core are separate processes/ports/users; documented as ONE
  host trust boundary (never claimed as isolation — A-17).
- Production: UI/Edge Machine holds only browser-session + Slack-webhook-verify
  material; Core API reachable only via the A-17 private route.
