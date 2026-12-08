# A-23 — Business-loop design (P12 input; G4-assumption marked)

**Date:** 2026-12-08. Grounding: plan3 §14; A-11 usage reports; A-13 ledgers.
**DECIDED (OWNBLOCK-G4, owner-approved 2026-12-08):** Role 2b owns the budget cap +
spend evidence; Gate 1/Gate 2 are human Needs-you decisions. (Former fallback —
Studio-side authority — is rejected; sections 2–3 are final as written.)

## 1. Gate 1 — authorize the build

Owner one-sentence intake → Studio one-page plan (scope, metric, risks, deploy plan,
cost envelope) → approval arms `{cap_minor, resource envelope}` on the tenant ledger
(A-13). Zero spend-bearing work before the arming receipt exists.

## 2. Autonomous execution within budget (assumes G4 = Role 2b)

Cost accounting: model tokens (usage reports, A-11) + Fly compute + Neon + provider
calls, debited to `budget_ledgers` (A-13). Approaching cap (80% — configurable, P12
fixes the constant with rationale) emits a warning Needs-you item; AT cap: hard pause —
in-flight run drains, no new dispatch, no "continue and notify later". Resume requires
a fresh owner decision (raise cap or narrow scope), receipted.

## 3. Gate 2 — ship / no-ship

Owner sees: acceptance evidence pack, deploy readiness, security findings, spend
remaining, rollback path. Ship ⇒ deploy authorization (A-17); no-ship ⇒ evidence
retained, production release stopped, resources stay until a sunset proposal (below).

## 4. Three metrics (ledger-backed, never model-estimated)

- **Cash-in:** verified provider webhooks/synthetic local events → revenue ledger;
  attribution window fixed and recorded. No source ⇒ metric reads `unproven`, never 0.
- **All-in cost:** sum of ledger debits per Miniapp/run (model, Fly, Neon, Slack, provider).
- **Owner-minutes:** measured intake/approval/grant/intervention time per shipped Miniapp
  (tracked alongside cards, A-18).

## 5. Weekly digest + kill/sunset proposals

Digest: cash-in, all-in cost, owner-minutes, budget remaining, incidents, one
recommended action (figures from Core/ledger; Slack delivery via the authorized
connector is presentation only). Pause/kill/sunset surface as PROPOSALS requiring
explicit owner authorization for any destructive step (paid-resource termination,
data removal, live-process disable). A-24 tests the no-unapproved-destruction invariant.
