# P0-8 — Inventory Record

**Date:** 2026-12-08 (P0 agent-side execution, plan4 GO)

## Prior Distance implementation (owner decision 2 / plan3 §3.1)

**NOT FOUND.** `find -iname '*distance*'` (maxdepth 3) over `miniapps/` and
`miniapp-studio/` returns only this planning tree (`distance-agent-2a/`,
`distance-agent-2b-ui/`, one review doc). No `distance/` code, tests, or history
exists locally.

**Disposition:** Distance starts greenfield. Reuse targets instead of a prior
implementation: `mom_n_pop` estimator/persist patterns (P0-3), `miniapp-studio-ui`
server-rendering patterns (below), and Studio `t1/` + `kernel/` primitives (P0-2).
Owner decision 2's "inspect and preserve" is satisfied vacuously — recorded here
so P1 does not search again.

## miniapp-studio-ui (plan3 §11, Appendix B.5)

- Local checkout: `/home/chaschel/Documents/go/miniapp-studio-ui/`
- Module `github.com/PithomLabs/miniapp-studio-ui`, go 1.27, pgx v5.13.0.
- Layout `cmd/ internal/ plans/ scripts/ Taskfile.yml README.md LICENSE` —
  consistent with plan3's description (standalone Go server-rendered app).
- `internal/` packages are **not** importable (same rule as Studio). P7 reuses
  visual/template/session patterns only; detailed file inventory deferred to P7.

## Appendix B input status

| Input | Status |
|---|---|
| `role2a.md`, `plan_deepseek`, `plan_z`, `plan_review(8)` | present in this `plans/` folder (predecessor planning) |
| `miniapp-studio-ui` (App. B.5) | present locally (above) |
| `next-sprint-implementation-plan.md` (App. B.6) | present at `miniapp-studio/plans/vision/`; baseline revalidated in P0-0, not assumed |
| Fly/Slack/Neon docs (App. A) | planning-time snapshot; revalidation owned by P0-4/P0-5/P11 |
| `sprites-fly6pn-main` (App. C) | present locally; audited in P0-4 |

## Related local checkouts (reference only, not dependencies)

`sprites-go/`, `sprites-connectors-main/`, `Doppel-main/`, `spriteguard-main/`,
`Mom-n-Pop-Skills-main/`, `mom_pop_miniapp/`, `tracker/`, `river-0.51.2/`,
`dbos-transact-golang-1.9.0/`. None are imported by Distance unless a later phase
justifies it through the P0-2 boundary rules.

## Sibling scope boundary (plan4 OQ3, pending owner)

`distance-agent-2b-ui/` exists and is **empty**. Default: this plan (P0–P13) keeps
both roles + UI + Studio workstreams with gates intact. If the owner splits 2b/UI
planning into the sibling folder, P3/P4/P6/P7 units move with their gates; this
record is then updated. No code or planning content is duplicated in the meantime.
**Reconciliation 2026-12-08:** sibling now holds one committed `README.md`
(role definition placeholder, `f78f050`; "scaffolding, not implementation",
planning stays in `distance-agent-2a`). Substance unchanged — still reserved,
no split. No action.
