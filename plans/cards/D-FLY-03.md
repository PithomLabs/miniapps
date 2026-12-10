# D-FLY-03 — Fly Machine packaging (WP3)

ID: D-FLY-03
Phase: FLY
Title: Dockerfile, entrypoint, fly.toml
Owner: agent
State: done
Depends-On: D-FLY-02
Evidence:
  - plans/evidence/d-fly-03/packaging-proof.json
Labels: PROVEN

## Approach

Reproducible multi-binary build; entrypoint supervises Core +
UI + stub with per-process env allowlists; UI `0.0.0.0:8080`,
Core/stub loopback-only; readiness + graceful shutdown;
Neon-branch-only migrate/seed; local RSS fit check for 256MB.

## Acceptance

1. [x] Image builds reproducibly from pinned Go toolchain.
2. [x] UI never sees DSN/bootstrap; Core gets only its groups.
3. [x] Readiness gates UI+Core; logs secret-free.
4. [x] Local demo tasks unaffected.
