# Finding F-STRUCT-01 — sandbox self-containment vs single-root-module rule

**Date:** 2026-12-08 (prompt structural reconciliation). **Status:** RECORDED,
unresolved by design — resolving it needs an architecture decision + owner
authorization, neither of which this task carries.

## The incompatibility

- Studio sandbox validation builds each Miniapp tree standalone with `GOPROXY=off`
  and `GOFLAGS=-mod=mod` (proven: TestGoldenFullLoop failure on the flattened tree;
  D-P1-02 `supersession-d2.json`). A tree without its own `go.mod` cannot build there.
- plan3 §3.1 + the prompt lock a single root module and forbid nested Go modules
  for either Distance role without a documented justification + explicit exception.

## Consequence

A future `distance-agent-2a/` or `distance-agent-2b-ui/` implementation tree that
enters Studio validation in its current (module-less) shape will fail sandbox
builds exactly as golden did. The golden precedent (D2: self-contained nested
module + drift-gated mirror + §3.1 exception) is the known-working resolution, but
applying it to the roles is a NEW exception decision, not an automatic carry-over.

## What this task does and does not do

- DOES: record the incompatibility here, link it from both role READMEs and D-P1-05,
  and enforce via `structure-check.sh` that the role dirs contain NO `go.mod` today.
- DOES NOT: create role modules, pre-approve an exception, or change the locked rule.

## Resolution paths (for a future authorized decision)

1. Extend the D2 pattern to the role trees (nested modules + mirrors + drift gates)
   under a second §3.1 exception. 2. Sandbox module-cache seeding (follow-up E):
   validation pre-seeds pinned deps so member trees build without mirrors — removes
   the need but requires Studio validation-track design + review. 3. Validate roles
   as whole-repo submissions (product-level admission change — largest blast radius).
