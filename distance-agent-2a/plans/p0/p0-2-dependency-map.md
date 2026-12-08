# P0-2 — Studio Dependency Map

**Date:** 2026-12-08 (P0 agent-side execution, plan4 GO). Baseline: `v0.1.3` (`e3710849`).
**Method:** read-only inspection of `go.mod` files, package surfaces, imports.

## Module map (verified)

| Module | Path | Go | Requires (notable) | Published? |
|---|---|---|---|---|
| `github.com/PithomLabs/miniapp-studio` | repo root | 1.27.3 | miniapp pseudo, dbos-transact v1.9.0, sprites-go v0.2.2, mcp-go-sdk v1.8.0, pgx v5.13.0; `replace miniapp-kernel => ./kernel` | pseudo-versions resolvable (origin has commits); **no `vX` release tags on main module** |
| `github.com/PithomLabs/miniapp-kernel` | `kernel/` | 1.27.3 | pgx only (dependency-light) | **NO** — `PithomLabs/miniapp-kernel` repo does not exist; no `kernel/v*` tags |
| `github.com/PithomLabs/miniapp-t1` | `t1/` | 1.27.3 | miniapp-kernel (replace ⇒ `../kernel`), miniapp-studio pseudo `9278e64`, **riverqueue/river v0.51.2 + riverpgxv5 + rivertype** | **NO** — no `t1/v*` tags |
| `github.com/PithomLabs/miniapp-studio/sdk` | `sdk/` | 1.24 | (SDK surface: db/run/task/source/signals/sites/refs/policy) | **NO** — `go list -m -versions` returns zero versions |
| `…/miniapp-studio/runtime` | `runtime/` | 1.27.3 | miniapp-kernel | **NO** — same nested-module situation |

## Approved primitive answers (plan3 §3.3 / §7.2)

- **Durable workflow = River via `t1/river`** (`adapter.go`, `migrate.go`, `resume.go`,
  `tenant.go` + tests; River v0.51.2, pgxv5 driver). The `sdk`/`policy` "river" grep
  hits are `Driver…` false positives. **DBOS is NOT the approved primitive** — it is
  used only by `w1pilot/` (pilot context) and tests/fixtures.
- **`t1/durable/`** (`pgstore.go`, `runtime.go`, `migrations/`, memory impl) is the
  durable-store surface to evaluate at P3/P4 alongside `t1/river`.
- **Kernel authority surfaces:** `kernel/` (`journal`, `idempotency`, `identity`,
  `authz`, `audit`, `kerneltest` conformance) — imported by root `policy/deps.go`
  and `runtime/fx/` via the root `replace`.
- **Fly/Sprite ownership target (§10.3.2):** `fly/` (`sprites.go`, `connectors.go`,
  `interfaces.go`, `lifecycle*.go`, `machines/`), `connector/registry.go` — confirmed
  present; Studio-owned extension point, no parallel control plane.
- **API v3 / admission:** `admit/` (`v3register.go`, `v3rules.go`, `verify.go`,
  `workspace.go`, `closure.go`, `crash.go`); `approve/` = interactive ceremony —
  **wire-contract use only, never imported into a runtime Miniapp** (§3.3).
- **Projection/Item:** no standalone exported projection package found at top level;
  P3 verifies against `t1/` + wire contracts, else thin Distance-side adapter (§3.4).

## Hard boundary (certified)

- `internal/` (`schemaeval`, `testlifecycle`) + `miniapp-studio-ui/internal/`:
  **never imported** — recorded; P1 adds a CI import guard.
- No Miniapps code imports Studio `internal`; no TTY ceremony in runtime; no copied
  kernel authority (§3.3 rules stand as written).

## MAJOR FINDING → new owner decision required at P0 exit

`kernel`, `t1`, `sdk`, `runtime` are **nested modules with no published tags**, and
their intra-repo `replace` directives do not work cross-repository. Distance
**cannot import them today** — not even at a pinned pseudo-version.

**Smallest SDK-export proposal (P0-2 deliverable, §3.3; scope extended by A-02 audit):**
1. Tag `kernel/v0.1.3`, `t1/v0.1.3`, `sdk/v0.1.3`, `runtime/v0.1.3` from `e3710849`
   in `PithomLabs/miniapp-studio`, making those modules resolvable at pinned versions.
   Kernel is publishable as-is (pgx-only deps).
2. Distance requires those exact versions (no `replace`, no float); the few root-module
   imports (`genbuild`, `geninput`, `spec`) pin a root pseudo-version of `e3710849`
   (resolvable via proxy). P1 CI pins + verifies hashes.
3. Control-plane functions stay on Studio HTTP/MCP/wire contracts (no new imports).
4. Alternative (only if tagging is refused): Distance implements its `distance/`
   tree against wire contracts + its own River usage (`riverqueue/river` is public),
   without Studio Go imports — weaker reuse, no kernel conformance. Not recommended.

**Owner must approve (a) the tagging/export path and (b) who cuts the tags, before P1.**
This is additive to the six P0-exit items in plan4 (it emerged from P0-2 evidence).
