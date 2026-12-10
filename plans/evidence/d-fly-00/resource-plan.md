# WP0 resource plan (D-FLY-00)

Base: `9766a29f` (PR #8 merge, verified exact).
Org: `personal` for all Fly and Sprite operations (verified
working on both surfaces). The Sprites API echoes an
account-specific handle in its objects — scripts and evidence
pipelines must scrub that handle from captured output (see
WP4/WP5 evidence rules). It must never appear in repo files.

## Target resources (all new; never adopt)

| Resource | Plan | Notes |
|---|---|---|
| Fly App | 1 new, distinct name (e.g. `distance-ref-live`) | Verify name free at creation; existing `miniapp-demo`, `miniapp-prod`, `miniapps`, `studio-hosted-runner` are unrelated |
| Machine | 1 × `shared-cpu-1x`/256MB | Start here; grow only on measured RSS/OOM evidence |
| Region | `iad` (Ashburn, N. Virginia) | Owner-confirmed: Neon is N. Virginia; Machine pinned to `iad` |
| Sprite region | platform-placed (not selectable) | Neither CLI exposes region; sprite object has no region field; observed + recorded at WP5 |
| Sprite | 1 new, distinct name (e.g. `distance-ref-agent`) | Existing `hello`, `miniapps` unrelated; verify free |
| Neon branch | 1 disposable test branch, synthetic-only lineage | Owner provides DSN at `fly:owner-bind`; fail closed on production lineage |
| UI hostname | 1 public (`<app>.fly.dev`) | HTTPS only; Core never exposed |

## Cost (observed pricing page, 2026-12-10)

- `shared-cpu-1x`/256MB: **$2.19/mo Ashburn** (×1.000).
- Sprite: metered per-second while active, **$0 while idle** (exact rate observed in final report).
- No volumes, no second region, no replicas. Neon branch: existing project capacity (no new project).
- Estimated steady state: **< $5/mo** while resources run; autostop stays off during proof by design.

## Cost gate

Stop and report (no workaround) if: required size exceeds
shared-cpu-1x materially, any unexpected billing authorization
appears, or region/Neon constraints force a pricier topology.
Observed costs go in the WP8 final report.
