# A-05 — Slack Events API contract verification

**Date:** 2026-12-08. Source inspected (non-empty, 200 OK):
`https://docs.slack.dev/authentication/verifying-requests-from-slack`
(note: `api.slack.com/…` now redirects here — use the `docs.slack.dev` canonical URL).

## Verified request-authentication scheme (A-14 implements exactly this)

1. Headers: `X-Slack-Signature` (header names case-insensitive — do not assume case)
   and `X-Slack-Request-Timestamp`.
2. Freshness: reject when `|now - timestamp| > 60 × 5` (five-minute window; replay shield).
3. Base string: `v0:{timestamp}:{raw_body}` (colon-delimited; raw bytes, exact).
4. Signature: hex(HMAC-SHA256(signing_secret_as_UTF8, base_string)), prefixed `v0=`.
5. Compare against the header in constant time (`crypto/subtle`).
6. Signing secret lives in the Slack app's Basic Info panel; server-side custody only
   (Core secret store; never in the Miniapp repo, Sprite env, logs, or evidence).

## Design consequences (consumed by A-14)

- Verification precedes ALL parsing/dedup/ack logic; failures return 401/403 without
  touching Core state (except a metric).
- Timestamp check uses the edge server's clock; document clock-skew tolerance (0 — the
  5-minute window already covers skew; failures are `UNPROVEN`-safe rejections).
- URL-verification challenge (`challenge` echo) and `event_id` dedup are separate
  concerns layered above this scheme — specified in A-14, not here.

## Residual (documented, not blocking)

Retry/backoff schedule for unacked events was outside the fetched page's truncation
remainder; A-14 treats retries as adversarial replays (converge by `event_id`) which
holds under ANY retry schedule. No further fetch required for design.
