# A-11 — `distance-agent-runtime/v1` contract draft (P3/P5 input)

**Date:** 2026-12-08. **DRAFT — G1-fenced:** design only; Role 2a implementation stays
gated on amendment approval. Grounding: plan3 §6.2; `envelope` canonical-freeze style;
`studio-receipt/v1` kinds/modes; K6 key shape.

## Envelope (every tool call and run message)

`{contract:"distance-agent-runtime/v1", tenant, project, conversation_id, run_id,
generation, tool_call_id, idempotency_key, expires_at, budget_remaining, digests:{knowledge, policy}}`.
Validation: required IDs non-empty; `expires_at` future-dated and ≤ run deadline;
unknown fields rejected (strict decode, like `ValidateReceipt`).

## Tools (six; authority classes fixed)

| Tool | Class | Input (strict schema) | Output | Core-side handling |
|---|---|---|---|---|
| `kb_lookup` | read | `{query, top_k≤5}` | passages + provenance (pack digest, chunk IDs) | served from digest-pinned pack only; stale digest ⇒ refusal |
| `extract_fields` | pure compute | `{transcript_ref, schema_v}` | typed fields (name/phone/address/job/urgency/constraints) | schema-validated; no side effects; logged |
| `check_availability` | bounded read | `{resource, window}` | slots (no customer PII beyond scope) | tenant/resource-scoped; fixture-backed locally |
| `book` | **effect proposal** | `{slot, contact_ref, idempotency_key}` | proposal receipt (`pending`) | A-09 `effect.execute`: K6-claim → policy/availability/idempotency/generation/budget → receipt |
| `escalate` | **effect proposal** | `{reason, destination_hint}` | proposal receipt | validated urgency/destination/notify-policy → `needs_owner` |
| `respond` | **effect proposal** | `{channel, thread_ref?, body, idempotency_key}` | proposal receipt | validated channel/recipient/consent/generation/text-policy → dispatch or Slack send |

Reads return data; proposals return `pending` + `effect_id` and NEVER execute inline.
No shell/FS/arbitrary-HTTP/SQL/MCP/unbounded registry exists in this contract.

## Outcomes, receipts, errors

- Tool outcomes: `ok` / `refused:{code}` / `unknown:{reconcile_ref}` / `expired` /
  `budget_exhausted` / `stale_generation`. `unknown` always carries a reconcile
  reference (A-09 `reconcile.unknown`); blind retry is a contract violation.
- Effect receipts mirror `studio-receipt/v1` vocabulary: kinds
  `decision/refusal/effect/error`, modes `live/mock` (+ `scripted-double` in evals),
  digests binding run + policy + knowledge versions. Never include credentials.
- Run report (turn end): `{run_id, usage{tokens_in/out, model_calls, tool_calls},
  outcome, proposal_refs[], stop_reason}` — Core persists; figures feed budgets (A-13)
  and metrics (A-23), never model-generated.

## Budgets in-contract (enforced Core-side, A-13)

Run request carries remaining: turns, model calls, tool calls (+repeat-signature cap),
wall deadline, token/cost envelope, retry count, response bytes. Agent must stop
gracefully near limits; Core hard-stops authorization past them (race-safe checks).

## Open design points for P3 (flagged, not decided)

Wire encoding (JSON over HTTPS vs MCP tools) follows the §10 provider + G3 connector
evidence; schema-version negotiation on `StartAgentTurn`; eval corpus format (A-24).
