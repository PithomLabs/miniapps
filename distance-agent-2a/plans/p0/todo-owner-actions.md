# TODO — OWNER ACTION register (P0 exit blockers)

**Date:** 2026-12-08. Standing rule: a TODO is not an approval. No consent is
assumed; no gate is bypassed. Each item names the exact decision/action, reason,
evidence, responsible owner, and unlock condition. Linked from `plan4-progress.md`.

## OWNBLOCK-G1 — Approve the Role 2a amendment

- **Exact action:** approve / amend / reject `p0/p0-1-amendment-draft.md`.
- **Reason:** plan3 §4 + plan4 Decision 1: no Role 2a implementation without an
  approved amendment reconciling the frozen-plan conflict.
- **Evidence:** `p0/p0-1-amendment-draft.md` (draft text + prerequisites + sunset clause).
- **Owner:** project owner (only authority that can amend frozen Studio scope).
- **Unlocks:** P0-exit (partial); Role 2a scope (P5) and Addendum-D lane A eligibility.

## OWNBLOCK-G2 — Approve the migration matrix

- **Exact action:** approve / amend / reject `p0/p0-3-migration-matrix.md` (execution spec: `prep/a-21-p1-work-package.md`).
- **Reason:** plan3 §3.2: no example move before matrix approval + Studio-compat proof.
- **Evidence:** `p0/p0-3-migration-matrix.md` (3 moves, 2 stays, 5 Studio ref updates).
- **Owner:** project owner.
- **Unlocks:** P1 migration execution.

## OWNBLOCK-G3 — Connector dashboard facts

- **Exact action:** confirm from Fly/Slack dashboards: (1) Slack Bot connector
  identity/workspace/scopes/allowed-Sprite; (2) model connector availability, model
  IDs, tool-calling support (or its absence → enable-vs-alternative decision);
  (3) org + region; (4) P10-lookahead WireGuard-path acceptability. Identities and
  scopes only — never tokens or keys.
- **Reason:** P5/P6/P10 must build against the real org, not assumptions (plan3 §8–§10).
- **Evidence:** request text in `p0/p0-owner-gates.md` (G3); answers recorded into the
  P0-5 connector record on receipt.
- **Owner:** project owner (dashboard access + credential authority).
- **Unlocks:** P0-5 record completion; P5/P6/P10 live/connector legs.

## OWNBLOCK-G4 — Budget authority decision

- **Exact action:** confirm the recommendation (Role 2b owns the cap + spend evidence;
  Gate 1/Gate 2 are human Needs-you decisions) or state the alternative.
- **Reason:** P12 builds Gate 1/armed-cap/hard-pause/Gate 2 against exactly one authority.
- **Evidence:** plan4 Decision 3; `p0/p0-owner-gates.md` (G4).
- **Owner:** project owner.
- **Unlocks:** P12 design/build.

## OWNBLOCK-G5 — Studio SDK-export decision

- **Exact action:** approve the `p0/p0-2-dependency-map.md` proposal as extended by
  `prep/a-02-example-imports.md` (tag `kernel`/`t1`/`sdk`/`runtime` `v0.1.3` from
  `e3710849` + root pseudo-pin; state who cuts the tags) or direct the
  wire-contracts-only alternative.
- **Reason:** kernel/t1/sdk/runtime are unpublished nested modules — Distance cannot
  import them until this is resolved. Tagging is a separately authorized Studio
  operation; this TODO does not authorize it.
- **Evidence:** `p0/p0-2-dependency-map.md` (module map + publish-status probes).
- **Owner:** project owner.
- **Unlocks:** P1 module wiring; P3 contract/data-model work.

## OWNBLOCK-G6 — Sibling scope + platform confirms

- **Exact action:** confirm (a) 2b/UI planning stays in this plan vs splits to
  `distance-agent-2b-ui/`; (b) GitHub Actions for the miniapps repo; (c) Core-operated
  ephemeral CA for Sprite↔Core mTLS.
- **Reason:** P1 (CI) and P10 (mTLS design) need named targets (review residuals).
- **Evidence:** `p0/p0-6-platform-decisions.md`; `p0/p0-8-inventory.md` (OQ3).
- **Owner:** project owner.
- **Unlocks:** P1 CI setup; P10 mTLS design.

## OWNBLOCK-G3b — Dashboard connector inventory (follow-up; G3 inspection complete)

- **Exact action:** read in the Fly dashboard (Sprites → Connectors) and paste
  identities/scopes only (never tokens): Slack Bot connector ID/scopes/allowlist;
  model-connector availability + model IDs; WireGuard connector state. A-26 click-paths
  in `p0-owner-gates.md` G3.
- **Reason:** connector inventory is not listable via read-only CLI (404s probed and
  recorded in `p0-5-connector-record.md`).
- **Owner:** project owner. **Unlocks:** P5/P6/P10 live legs. Design/implementation
  proceeds on parameterized contracts meanwhile.

## OWNBLOCK-G7 — Studio module-path rename (follow-up; G5 tags pushed + verified)

- **Exact action:** authorize a Studio change renaming `miniapp-kernel` →
  `miniapp-studio/kernel` and `miniapp-t1` → `miniapp-studio/t1` (2 go.mod module
  lines + mechanical import rewrites + requires updates + full Studio test proof),
  then cut fresh `kernel`/`t1`/`runtime` tags from the rename commit.
- **Reason:** G5 verification proved kernel/t1 unresolvable under divergent paths
  (`p0-g5-tag-record.md`); `sdk/v0.1.3` is live; `kernel|t1|runtime/v0.1.3` are inert
  (left in place — tag moves/deletes never authorized).
- **Owner:** project owner. **Unlocks:** lane/host migration (kernel/t1/runtime
  importers) + runtime consumption generally.

## P0-EXIT — DECLARED 2026-12-08

- **Basis:** G1 approved+filed (PR #9, unmerged); G2 approved; G3 inspection complete
  (residual → G3b); G4 approved (Role 2b owns cap); G5 exact operations complete
  (4 tags pushed+verified; premise gap → G7); G6 approved (scope/CI/CA).
  P0-0/P0-2/P0-4/P0-6/P0-8 records accepted by owner approval.
- **Unlocks:** P1 execution per the phased GO (P1-now scope: skeleton + CI + tracker +
  golden migration + golden-compat; lane/host rows wait on G7). P2+ stay gated.

## P1–P13 — BLOCKED (unlock: P0-EXIT + phased GO)

| Phase | State | Precise unlock condition |
|---|---|---|
| P1 monorepo + migration | BLOCKED | P0-EXIT (needs G2 matrix, G5 SDK wiring, G6 CI) + phased GO |
| P2 local foundation | BLOCKED | P1 green |
| P3 contracts + data model | BLOCKED | P1 green (needs G5 for imports; G6-CI for gates) |
| P4 Core durability | BLOCKED | P3 green |
| P5 Role 2a runtime | BLOCKED | P0-EXIT (needs G1 amendment, G3 model connector) + P4 green |
| P6 Slack | BLOCKED | P0-EXIT (needs G3 Slack facts) + P4 green |
| P7 UI | BLOCKED | P4 green |
| P8 Studio lifecycle proof | BLOCKED | P3–P7 green (both roles exist to run through Studio) |
| P9 demo deployment | BLOCKED | P8 green + deployment authorization (owner, per-phase) |
| P10 production-like topology | BLOCKED | P9 green + G3 WireGuard decision + deployment authorization |
| P11 Neon readiness | BLOCKED | P4 green + Neon branch authorization (owner) |
| P12 business loop | BLOCKED | P0-EXIT (needs G4 authority) + P4 green |
| P13 acceptance | BLOCKED | all prior gates green |

No phase has started; no phase files, code, or infrastructure exist. This register is
the single source of blocked-state truth until P0-EXIT.
