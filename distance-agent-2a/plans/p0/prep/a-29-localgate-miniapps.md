# A-29 — Local-gate miniapps provisioning proposal + coverage-gap record

**Date:** 2026-12-08. Status: PROPOSAL (design only). Implementation is Studio-lane
work needing its own authorization; recorded here so the merge decision is informed.

## The gap (stated plainly)

After Studio PR #10 merges, `task dev:test -- --pkgs ./server/` runs the golden
tests as honest SKIPs unless the developer exports `MINIAPPS_DIR` — coverage the
local gate has TODAY (in-repo tree) becomes opt-in. This is a real (if narrow)
regression-in-practice, not a test failure. Owner merges with eyes open.

## Proposed mechanism (design; not implemented)

- Pin file: Studio-repo `.miniapps-pin` (single SHA + date + PR ref; updated by
  deliberate commits, never floated). Same file later serves CI checkouts.
- Setup task: `task dev:miniapps:sync` — clones/updates `PithomLabs/miniapps` at the
  pinned SHA into a conventional cache path (`~/.cache/miniapp-studio/miniapps@<sha>`
  or `../miniapps-pinned`), verifying the SHA; idempotent; read-only use.
- `dev:test` integration: when the cache path exists at the pinned SHA, export
  `MINIAPPS_DIR` for the run; when absent/unpinned, today's honest-skip behavior
  (no silent fetch inside the test run — explicit sync step only).
- CI (T2 era): `actions/checkout` with `repository: PithomLabs/miniapps, ref: <pin>`
  read from `.miniapps-pin`; `MINIAPPS_DIR` wired to the DB-capable golden legs.

## Why not alternatives

Auto-clone inside tests (unhermetic, network-in-test — refused); git submodule
(pointer-churn + checkout friction the team already rejected by structure); keep a
Studio mirror (reintroduces the dual-home the migration removes).

## TODO (owner-tracked, in addition to G3b/G7)

Authorize + schedule the Studio-lane implementation above (or accept documented
manual `MINIAPPS_DIR` until T2). Until then: golden legs run wherever the env is set
(proven), skip honestly elsewhere (proven) — never silently green.
