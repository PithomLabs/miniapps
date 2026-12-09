# Role Ownership Audit — Remediation Plan

Dependency-ordered. Nothing here is authorized to execute; the owner rules on R-0 first, then authorizes a narrow remediation phase.

## R-0 — Owner placement ruling (gates everything below)

Rule explicitly one of:

- **(a) Confirm `distance/`** (recommended): matches `plan3.md` §3.1, preserves three accepted merges, zero code churn. Then R-1a + R-2 + R-3.
- **(b) Order relocation** to `distance-agent-2b-ui/` (+ `contracts/` for v1): then R-1b + R-4 + R-2 + R-3, accepting the cost below.

Either way, record the ruling in a dated ADR and close or amend plan4 OQ3 accordingly (it is currently open and planning-scoped).

## R-1a — Amend scaffolding docs to reality (if (a); docs-only, 1 PR)

- Rewrite `contracts/README.md`: v1 lives at `distance/core/runtime/v1/`; drop "no contract files exist"; restate the hard boundary (unchanged).
- Rewrite `distance-agent-2b-ui/README.md`: Role 2b implementation lives under `distance/` per plan3 §3.1; this dir holds the role definition (+ future UI-side planning if OQ3 splits that way).
- Resolve V-03/V-04 explicitly in the same ADR (accept sub-paths or schedule micro-moves).
- Validation: docs-only CI + reviewer read; no behavior change possible.

## R-1b — Prepare relocation spec (if (b); no code moves yet)

- File-by-file destination map for all 62 `distance/` files + import rewrites (`distance/…` → new roots), `go.mod` module path unchanged (single root module preserved), `structure-check.sh` + `required-structure.txt` updates, Taskfile path updates, evidence path updates in cards/proofs (historical proofs stay byte-identical; add a relocation manifest instead of rewriting them).
- Pre-approval gate: full battery must pass identically pre/post move in CI.

## R-2 — CI boundary guards (either ruling; small, mechanical)

Add to the `guard` job (same pattern as existing guards):

1. Role-dir implementation guard: fail on `*.go` outside the ruled locations (whitelisting the ruled tree + examples + scripts).
2. Contract-purity guard: `distance/.../v1` (or `contracts/…` if (b)) imports stdlib only — fail otherwise.
3. Fakes-import guard: `distance/fakes/*` importable only from `*_test.go` and `distance/local/**` dev tooling.
4. No-2a-prematurity guard (until P5): fail on agent-loop/model-adapter/prompt symbols outside fixtures (fixed symbol list, reviewed on trip).
5. P4 review-packet rule becomes permanent: every backend PR classifies changed production files as Role 2b / Shared contract / Test fixture.

## R-3 — P4 execution conformance (process, no extra code)

- D-P4 cards carry an ownership line each; D-P4-08's boundary audit runs guards R-2.1–2.4 plus authority tests (proposal-without-authorization, stale-generation, invalid-tenant, exhausted-budget effect attempts — all must fail closed).
- P4 lands new Core code at the ruled location from the first commit (no mid-phase moves).

## R-4 — History-preserving relocation (only if (b))

- `git mv` per directory (preserves history; no squash, no rebase of `main`), one commit per moved subtree + one wiring commit (Taskfiles, guards, evidence paths), each CI-green before the next.
- Cost note: ~62 files + ~40 import edges + guard/Taskfile/proof-path updates; meaningful review load for zero behavior change; every future `git log --follow`/bisect across the move pays the rename tax. This cost is why (a) is recommended.

## Explicit non-goals

- No duplication of implementations to "complete" both directories.
- No wholesale rewrites; no authority redesign (authority placement is already correct — only directory labels are contested).
- No P4 implementation inside remediation; P4 resumes after R-0 (+ R-1a) on the ruled layout.
