# D-REF-00 — POC preflight + v3 consumption proof (WP0)

ID: D-REF-00
Phase: REF
Title: Preflight + pinned v3 consumption proof
Owner: agent
State: done
Depends-On: (none)
Evidence:
  - plans/evidence/d-ref-00/probe-proof.json
  - plans/evidence/d-ref-00/probe-cold-v1.log
  - plans/evidence/d-ref-00/probe-main.go.txt
  - plans/evidence/d-ref-00/preflight.md
Labels: PASS

## Approach

Verify P5 merged on main; branch `distance/ref-miniapp-poc`
from `dc88df8` in a durable worktree; read repo governance;
inventory the tagged API v3 public surface; prove clean-checkout
consumption of pinned sdk/runtime/kernel/t1 (+ root pseudo pin)
with zero replaces (cold module cache); resolve AP1 A–D status
against code/ADRs/evidence; inventory Distance seams; record the
ownership table.

## Acceptance

1. [x] P5 merged at `dc88df8`; branch cut from merged main.
2. [x] Hard dep test PASS: tidy/build/vet exit 0, 0 replaces.
3. [x] All four class bind APIs verified public in tagged source.
4. [x] AP1 status resolved; stale plan text disqualified.
5. [x] Ownership table recorded before any implementation edit.

## Decision log

- Root pseudo-version `v0.1.4-0.20261208193149-2b1b3c79ad46`
  pins exactly runtime v0.1.4's tagged commit (no bare root
  v0.1.4 tag exists). MVS overrides runtime's `v0.0.0`/zero
  requires; no replaces needed or allowed.
- POC is the first external consumer of BindBatch/BindFlow —
  API-verified, no mom precedent. Class A/B follow mom-host.
- Demo ops + host wiring live in one new Role 2b package
  (`distance/core/demo/`); UI in new `distance/ui/`; narrow
  Core API in new `distance/core/uiapi/` (WP1 confirms).

## Residuals

- Hosted Fly + live Connector legs are OWNER ACTION (frozen).
- RLS-deferral + product/live-NOT-RUN caveats carried from AP1.
