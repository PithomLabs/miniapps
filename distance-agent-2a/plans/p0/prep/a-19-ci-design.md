# A-19 — CI workflow design (P1 input; provider-switch note for G6)

**Date:** 2026-12-08. Grounding: Studio `.github/workflows/{ci,policy}.yml` (existence
verified); plan3 §13/§21. DRAFT — P1 implements after P0-EXIT + GO. Proposed provider:
GitHub Actions (G6 confirms; if substituted, jobs map 1:1 — only the runner syntax changes).

## Workflow `.github/workflows/ci.yml` (PRs + `main`; pinned action SHAs at P1)

1. `classify`: changed-path routing (docs-only fast path; Go + Taskfile full path).
2. `build`: `go build ./...` (Go version pinned to Studio's toolchain floor; exact
   version recorded at P1 from the live Studio `go.mod`).
3. `vet-guard`: `go vet ./...` + **import guard** (fail on `miniapp-studio/internal`,
   `miniapp-studio-ui/internal`, `third_party/<studio-module>` shadow forks, unpinned
   `replace` directives).
4. `unit`: `go test` hermetic suites (no Docker/Neon/Fly) with race detector.
5. `integration`: Docker PG18 service container; migration + River + fencing + golden
   flows (P2–P4 suites); reaper-verified teardown (no container sprawl).
6. `policy`: tracker check (A-18 — no done-without-proof, no dangling IDs) +
   secret-scan (fail on secret-shaped additions; synthetic fixtures require
   `allowlist` + `synthetic` markers reviewed by a human).
7. `evidence`: upload proof manifests as workflow artifacts (SHA-bound, per A-18).

## Non-goals (explicit)

No Neon (branch DBs are owner-terminal P11 legs), no Fly (P9/P10 are authorized
deployments, not CI), no Slack live calls, no model spend. CI proves the local-first
tier; every higher tier is a separately authorized, separately evidenced gate.
Secrets: GitHub OIDC/env-scoped only where unavoidable; example secrets are synthetic.
