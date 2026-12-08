# A-17 — P9/P10 deployment topology + manifest designs (parameterized by G3)

**Date:** 2026-12-08. Grounding: A-06 (custom-6PN, Flycast, fly-replay), A-16, plan3
§5/§10. DRAFT — P9/P10 implement after P0-EXIT + GO + per-phase deploy authorization.
Parameters: `[G3-org]`, `[G3-region]`, app names, connector IDs.

## P9 demo (functional proof; explicitly NOT isolation proof)

- One Machine app `distance-demo` (`[G3-org]` default 6PN): process `ui` (public
  listener: UI + Slack webhook) + process `core` (localhost/private-port Core API,
  never in the public service section); separate Unix users, process-scoped secrets.
- One persistent Sprite `distance-agent` (labels for connector grants): agent service
  via `sprite-env services` (A-06: survives hibernation); wake via private-by-default
  Sprite URL; callbacks to Core over the A-16-selected provider.
- Manifests: `distance/deploy/demo/fly.toml` (app, region, processes, public service =
  UI only) + `sprite.yaml` (agent service def, connector allowlist refs — IDs not secrets).
- Acceptance: end-to-end golden flows + Slack round trip; evidence states the
  single-host-boundary concession verbatim.

## P10 production-like (three-unit security proof)

- `distance-ui` (public, default 6PN or edge net) · `distance-core` (private, created
  on custom 6PN `distance-core-net` AT CREATION — immovable later, A-06) ·
  `distance-agent` Sprite peered to `distance-core-net` (iff P10 probes pass, else
  HTTPS fallback per A-16 — same app contract).
- UI→Core route: Flycast private IPv6 with `--network distance-core-net` (primary) or
  `fly-replay` (fallback) — P10 probes both, selects by evidence; either way Core has
  NO public service section.
- mTLS (A-06/P0-6 proposal): Core CA issues short-lived Sprite client certs at
  bootstrap; every Sprite↔Core call mutually authenticated + request-authorized
  regardless of network path.
- Rotation/revocation: A-16 operations; negative tests (unrelated app, other 6PN,
  metadata/admin endpoints, unauthorized ports) all fail closed and stay in CI.

## Common rules

Immutable/pinned artifacts + config digests everywhere; `main`-only deploys from
pinned SHAs; rollback = re-point (never Core-state rewind); every deploy emits a
receipt (digests, versions, grant IDs, approvals). Local Docker (P2) mirrors the
topology on one private Docker network with the same intent declarations.
