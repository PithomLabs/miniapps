# ADR-0002 — `distance/` confirmed as the canonical Distance implementation tree (R-0 placement ruling)

**Date:** 2026-12-09. **Status:** accepted (owner ruling R-0, option A).
**Scope:** repository layout and role-placement ownership. No code moved.

## Context

The role-ownership audit (`plans/role-ownership-audit/`, verdict PASS WITH
REMEDIATIONS) found no authority violation in merged code but surfaced
conflicting placement directives: `plan3.md` §3.1 prescribes
`distance/{contracts,agent,core,ui,…}` (Role 2b = `distance/core`), while
PR #1 scaffolding READMEs suggested Core implementation under
`distance-agent-2b-ui/` and contracts under `contracts/`. The cited
support for the latter does not establish it (handbook locks directory
*names* and defers allocation; plan4 OQ3 is open and planning-scoped).
The owner ruled explicitly; this ADR records that ruling.

## Decision

`distance/` is the canonical implementation tree for the Distance
application and its runtime roles. No relocation is authorized or required.

| Component | Canonical location | Responsibility |
|---|---|---|
| Role 2a agent runtime | `distance/agent/` | Conversational intelligence (P5; does not exist yet) |
| Role 2b Core | `distance/core/` | Business authority and execution |
| Role 2b persistence | `distance/db/` | Stores, migrations, state, projections |
| Operator UI | `distance/ui/` | Core-backed operator interface (P7; does not exist yet) |
| Shared runtime contracts | `distance/core/runtime/v1/` | Versioned, authority-free contract |
| Test fixtures | `distance/fakes/` | Deterministic test/provider doubles |
| Local dev infrastructure | `distance/local/` | Development and lifecycle tooling |

Accepted sub-allocations (recorded, not to be relitigated):

- **V-03:** the v1 contract remains at `distance/core/runtime/v1/`
  rather than the sketched `distance/contracts/`. Its stdlib-only,
  execution-free boundary is pinned by CI guard.
- **V-04:** `distance/db/` persistence (stores, machine, projector,
  seed) is accepted as placed; nothing is forced into `distance/core/`
  to match the sketch.

`distance-agent-2a/` and `distance-agent-2b-ui/` remain Role 2a / Role 2b+UI
*definition and planning* homes. They are not alternative implementation
roots. `contracts/` retains the shared-boundary doctrine; versioned
contract code lives under `distance/` as above.

## Consequences

- R-1a amends the two scaffolding READMEs to this reality (docs-only).
- R-2 CI guards enforce: implementation only at ruled locations,
  contract purity, fixture-import rules, no premature 2a implementation.
- R-3: P4 cards declare ownership; D-P4-08 enforces dependency-direction
  and authority tests; P4 review packets classify every production file.
- Plan4 OQ3 is amended to record this ruling for implementation
  placement (planning-split question stays with its consolidated default
  unless separately decided).
- Directory names, historical PR scaffolding, and deployment topology
  must never override these ownership boundaries.
