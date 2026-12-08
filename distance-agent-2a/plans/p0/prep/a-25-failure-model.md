# A-25 — Failure model / FMEA (design input for P4–P6, P10–P12)

**Date:** 2026-12-08. Grounding: A-06 (wake latencies), A-09 (jobs), A-10 (states),
A-13 (fencing), P0-4 (peer/token risks). Each row: failure → detection → containment
→ recovery → proving test.

| # | Failure mode | Detection | Containment | Recovery | Test |
|---|---|---|---|---|---|
| F-01 | Sprite sleeps mid-turn | `agent.poll` deadline; wake re-register | run row stays `running`; no dispatch to a dead worker | wake ⇒ drain queue by stable keys; K6 replay converges | T-09 |
| F-02 | Cold wake slower than caller timeout (1–2 s+) | dispatch timeout | caller treats as poll, not failure | `agent.poll` reaps completion; dispatch never double-enqueues (unique `{run_id}`) | T-09 |
| F-03 | Lost callback after provider effect | `reconcile.unknown` sweep; effect stuck `unknown` | no retry until reconciled | provider query / idempotency-key lookup ⇒ resolve | T-10 |
| F-04 | Connector revoked mid-run | send/auth failure with revocation signal | pause affected runs; Needs-you item | owner re-grant ⇒ resume from durable state | T-11, T-17 |
| F-05 | Model provider 5xx / rate-limit / token-exhaustion | typed provider errors | bounded retries with backoff inside run budget | budget-aware retry or graceful degrade to escalation | T-11 |
| F-06 | Takeover races in-flight effect | generation check at effect tx | stale worker stands down, zero recording | human continues; agent re-dispatched only on hand-back | T-07 |
| F-07 | Budget hit mid-run | ledger conditional-update refusal | hard pause; in-flight drains; no new dispatch | owner raise-or-narrow decision ⇒ resume | T-06, T-15 |
| F-08 | Core crash mid-dispatch | River job + run row survive (same-tx commit) | crash loses nothing committed | worker restart replays job; K6 dedups | T-09 |
| F-09 | Duplicate Slack delivery / webhook retry storm | `inbox_dedup` PK conflict | no-op on conflict | single durable row; ack 200 | T-04 |
| F-10 | DNS/egress failure (Sprite cannot reach Core) | callback failures; status probes | work stays durable in Core; agent retries with backoff | reconnect on network restore; outbox drains | T-12 + status |
| F-11 | WireGuard token/peer expiry (Fly6PN path) | handshake-age + grant-expiry monitoring (A-16) | automatic fallback to HTTPS provider (same contract) | rotation (make-before-break) or owner re-grant | P10 probes |
| F-12 | Neon branch reset / connection loss | preflight + leg failures (A-22) | P11 legs abort before mutating anything shared | re-run procedure on a fresh authorized branch | A-22 legs |
| F-13 | Poisoned/oversized inbound (payload attack) | size caps, schema validation, digest checks | reject + metric; no state change | sender-visible typed error; no retry amplification | T-01, T-02, T-04 |
| F-14 | Operator error (wrong takeover/resolve click) | receipts + generation trail | transitions are explicit + receipted; reopen path exists | reopen/reassign per A-10 edge semantics | T-16 |

Cross-cutting invariants: every failure leaves evidence (receipt/row/metric); no
failure mode silently drops billable or customer-visible work; recovery never
re-executes an unreconciled effect.
