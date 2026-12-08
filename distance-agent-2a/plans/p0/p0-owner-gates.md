# P0 — Owner-gate requests (frozen human actions)

**Date:** 2026-12-08. All agent-side P0 work is complete; the six items below are
genuinely owner-only. Nothing is asked twice; no secrets in chat, files, or logs.

## G1 — Approve the Role 2a amendment (P0-1)

- **What:** approve / amend / reject `p0/p0-1-amendment-draft.md`.
- **Why:** plan3 §4 + plan4 Decision 1 — no Role 2a implementation without it.
- **How verified:** your reply; then filed in Studio under a separately authorized commit.

## G2 — Approve the migration matrix (P0-3)

- **What:** approve / amend / reject `p0/p0-3-migration-matrix.md` (3 examples move,
  templates/corpus stay, lane absolute-`replace` removed, nested modules flattened
  or exceptioned).
- **Why:** plan3 §3.2 — no move before matrix approval + Studio-compat proof.
- **How verified:** your reply; P1 executes it.

## G3 — Connector dashboard facts (P0-5)

In the Fly dashboard (Sprites → Connectors) and Slack app config, confirm:
1. **Slack Bot connector** (not User): connection name/ID, workspace, granted scopes,
   allowed-Sprite restriction (exact Distance Sprite identity; "Allow all Sprites" OFF).
   Path: dashboard → Sprites → Connectors → Add Connector → Slack (OAuth
   authorize-and-grant flow) → restrict by Sprite name/label.
2. **Model connector**: whether an OpenAI, Anthropic, or OpenRouter API connector exists
   in your org (A-06: all three are live connector options), exact model IDs available,
   and tool/function-calling support. If none exists, say so — the decision then is:
   enable a Connector, or approve a narrow alternative (never raw keys in Sprite env,
   per plan3 §9).
3. **Org + region** the demo/production-like topologies will use.
4. (P10 lookahead) Whether a WireGuard-scoped Fly API token/connector path is
   acceptable for the one-time custom-6PN proof; no action now, just the decision.
   Reference path (installer README, verified): `fly tokens create wireguard -x30m
   --org <org>` → Connectors → Add Connector → Custom API (base
   `https://api.fly.io`, name e.g. `API (WireGuard)`, paste token) → restrict to the
   Distance Sprite by name prefix (never Allow All Sprites).
- **Why:** P5/P6/P10 build against the real org, not assumptions.
- **How verified:** you paste identities/scopes (never tokens/keys); agent records them
  in the P0-5 connector record and P6/P10 verify live.

## G4 — Budget authority (P0-7)

- **What:** confirm the recommendation — **Role 2b owns the budget cap and spend
  evidence; Gate 1/Gate 2 are human decisions in Distance's Needs-you bucket**
  (`p0` record + plan4 Decision 3) — or state the alternative.
- **Why:** P12 builds Gate 1/armed-cap/hard-pause/Gate 2 against exactly one authority.
- **How verified:** your reply; recorded in the P0-7 decision entry.

## G5 — Studio SDK-export decision (P0-2 finding)

- **What:** approve the proposal in `p0/p0-2-dependency-map.md` (as extended by
  `prep/a-02-example-imports.md`): tag `kernel/v0.1.3`, `t1/v0.1.3`, `sdk/v0.1.3`,
  `runtime/v0.1.3` from `e3710849` in `PithomLabs/miniapp-studio`, plus a root
  pseudo-version pin — and say who cuts the tags — or direct the
  wire-contracts-only alternative.
- **Why:** kernel/t1/sdk/runtime are unpublished nested modules; Distance cannot
  import them until this is resolved. Nothing in P1/P3 can start without it.
- **How verified:** your reply; tags cut under a separately authorized Studio operation.

## G6 — Sibling scope + platform proposals (OQ3, P0-6)

- **What:** confirm (a) 2b/UI planning stays in this plan (sibling
  `distance-agent-2b-ui/` stays reserved/empty) or splits; (b) GitHub Actions for the
  miniapps repo; (c) Core-operated ephemeral CA for Sprite↔Core mTLS.
- **Why:** P1 (CI) and P10 (mTLS design) need named targets.
- **How verified:** your reply; recorded, then P1/P10 proceed.

---
**P0 exit = G1–G6 all resolved + P0-0/P0-2/P0-4/P0-6/P0-8 records accepted.**
P1–P13 stay locked until then. No implementation, commits, or infrastructure
operations have occurred or will occur before your phased GO.
