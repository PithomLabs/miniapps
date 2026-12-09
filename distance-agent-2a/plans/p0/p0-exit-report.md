# P0 Exit Report — consolidated decision packet (agent-owned work complete)

**Date:** 2026-12-08. All agent-owned P0 work is complete: stale
references reconciled, five records verified, dependencies and evidence
inspected, golden build proven. This report contains ONLY genuine owner
decisions. Nothing below is treated as settled until you rule.

## Verified state (agent-proven, no ruling needed)

- **Studio `main` @ `601ea2ac`** (PR #12 G7 merge; parents verified;
  tree == G7 tree). PRs #10, #11, #12 merged; PR #9 open, no reviews.
  `v0.1.3` intact; `kernel/t1/runtime/v0.1.4` live, all peel `2b1b3c79`.
- **Resolution proven:** `go list -m` all three @ v0.1.4 via proxy;
  scratch consumer builds `t1/durable` + `t1/river` + `kernel` with no
  replaces and runs; `sdk/v0.1.3` re-proven. A-30 OWNBLOCK-G7 closed.
- **Miniapps `main` @ `69ea316`** (PR #1 merged): skeleton, CI, tracker,
  cards, golden-summarizer all present. Golden builds green, pins live
  `sdk/v0.1.3`; its vendored fork is a byte-identical subset (dedup is a
  safe one-line P1-later item).
- **P1-now complete on main.** P1-later dependency-satisfied (G7 closed,
  merges done); execution awaits phased GO only.
- **P0-4 audit source intact** (`install.sh` + README present, license
  finding stands). **Sibling dir** holds one committed placeholder README
  (reserved, no split — OQ3 substance unchanged).
- Local checkouts behind: miniapps `41329db` vs main `69ea316` (pull
  before P1-later/P2 execution). Studio owner checkout untouched by P0.

## Agent-owned reconciliation performed (uncommitted, for review)

P0-0 (revalidated), P0-2 (identities + finding superseded), P0-3 (row 3
executed, rows 1–2 pending, baseline-drift note), P0-8 (sibling note),
G5 record (v0.1.4 section), A-30 (OWNBLOCK-G7 checked), A-02/A-04/A-07/
A-21/A-27/A-28 (dated notes, pin corrections, execution statuses),
todo-owner-actions + plan4-progress (register hygiene), P0-7 stub (new:
budget decision record awaiting ruling). Untouched by design: frozen
`p0-owner-gates.md`, P0-1 draft body (== PR #9 content), P0-4/P0-5/P0-6
bodies. No code, commits, pushes, or merges performed.

## Decision packet

**D1 — G1 amendment (PR #9): rule content + merge.** Prior claim:
"approved as drafted" transcribed in the PR branch text (agent-written,
no in-repo signature); PR open, unreviewed. Recommended: confirm the
draft as-is and authorize merging PR #9. Consequence of yes: Role 2a
bounded pilot proceeds under the stated exclusions + sunset clause.
Consequence of no/amend: state changes; agent revises draft + PR.

**D2 — G2 matrix:** reconfirm as reconciled (row 3 executed under P1-now
approval; rows 1–2 + D2/§3.1 exception for P1-later). Recommended:
approve. Consequence of yes: lane/host migration executes per A-21/A-27
on phased GO. Consequence of no: matrix must be reworked before P1-later.

**D3 — G3/G3b connectors:** inspection complete and recorded; dashboard
paste (Slack Bot ID/scopes/allowlist, model-connector availability +
model IDs, org + region, WireGuard-lookahead acceptability) still
needed. No recommendation possible — only you hold these facts.
Consequence of deferral: P5/P6/P10 live legs stay blocked; all design
continues on parameterized contracts (no rework).

**D4 — G4 budget authority:** confirm Role 2b owns cap + spend evidence
with human Gate 1/Gate 2 (prior transcribed approval, no signature),
or state the alternative. Recommended: confirm as recommended (P12
design A-23 already written against it; delta is doc-only if changed).
Consequence: fixes the single authority P12 builds against.

**D5 — G5 export path:** v0.1.3 operations executed, superseded by live
v0.1.4 (+ sdk v0.1.3); pin set kernel/t1/runtime @ v0.1.4. Recommended:
ratify the outcome (no further tag operations). Consequence of yes:
P1-later/P3 import on these pins. Consequence of no: state what must
change (re-tagging needs a new exact authorization).

**D6 — G6 scope/platforms:** (a) 2b/UI planning stays in-plan (sibling
stays reserved) as defaulted, (b) GitHub Actions for miniapps, (c)
Core-operated ephemeral CA. Prior transcribed approval, no signature.
Recommended: confirm all three (CI already running Actions on main;
CA is P10 design input). Consequence: P1 CI + P10 mTLS proceed.

**D7 — Record acceptances:** accept reconciled P0-0, P0-2, P0-4, P0-6,
P0-8 (+ new P0-7 stub shape). Recommended: accept (all verified above;
P0-4/P0-6 bodies untouched since your plan-level APPROVED marks).

**D8 — Formal P0-EXIT ruling:** declare exited once D1–D7 rule.
Recommended: exit on D1–D7 yes (G3b may ride as a P0-aftercare item
since nothing structural waits on it — or hold exit until pasted).

## Explicitly NOT requested here

P1-later phased GO, P2 phased GO (A-30 needs formal P0-EXIT + explicit
P2 GO), any deployment, credential operation, or merge beyond PR #9.
Local-checkout pulls are noted, not performed.

## Owner ruling (2026-12-08) — P0 FORMALLY EXITED

- **D1:** amendment approved as drafted; PR #9 merged `08ccb9c`
  (verified: one file, approved text, checks green).
- **D2:** migration matrix approved as reconciled; rows 1–2 deferred
  to P1-later (still needs its phased GO).
- **D3:** parameterized connector contracts accepted for P0; G3b
  dashboard facts deferred — MANDATORY before any P5/P6/P10 live
  integration, credential grant, or provider operation.
- **D4:** Role 2b owns cap + spend evidence; Gate 1/2 human (recorded
  in `p0-7-budget-authority.md`).
- **D5:** v0.1.4 (kernel/t1/runtime) + v0.1.3 (sdk) ratified; no
  further tag operations.
- **D6:** 2b/UI stays in-plan, GitHub Actions, Core-operated ephemeral
  CA — all confirmed.
- **D7:** P0-0, P0-2, P0-4, P0-6, P0-8 accepted as reconciled; P0-7
  decision-record structure accepted.
- **D8:** P0 exit declared; G3b recorded as explicit P0 aftercare
  with the D3 live-integration restrictions.

P1-now-complete does NOT authorize P1-later or P2 — both remain
separate phase decisions. Next authorization request: P1-later
phased GO (lane/host migration per A-21/A-27, golden fork-dedup;
no credentials, no deploys) and, independently, the P2 phased GO
per A-30 (local-only foundation). Neither started.
