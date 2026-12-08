# G5 — Module-tag outcome record (partial: sdk live; kernel/t1/runtime need rename)

**Date:** 2026-12-08. Authorization: owner G5 (exact tag operations). No existing
tags moved; no Studio code modified.

## Tags pushed (all annotated, all peel to `e3710849`)

| Tag | Object | Peel | Remote |
|---|---|---|---|
| `kernel/v0.1.3` | `4f23304` | `e3710849` | pushed ✓ |
| `t1/v0.1.3` | `6f688c4` | `e3710849` | pushed ✓ |
| `sdk/v0.1.3` | `141fee1` | `e3710849` | pushed ✓ |
| `runtime/v0.1.3` | `0098cd4` | `e3710849` | pushed ✓ |

Pre-check: no prior `kernel/*`, `t1/*`, `sdk/*`, `runtime/*` tags existed (empty
`ls-remote`). Boundary audit: no `internal/` imports in kernel/t1/sdk/runtime; no
import cycles (root prod imports none of the nested modules); kernel pgx-only;
sdk stdlib-only; t1 prod imports no root packages (test-only); runtime prod imports
root `admit/flowtranslate/secretspan/wireschema` (covered by root pseudo-pin).

## Resolution proof (scratch modules, `/tmp/g5proof`, real `go mod tidy`)

- **sdk: LIVE.** `found …/miniapp-studio/sdk in …/sdk v0.1.3`, tidy exit clean.
  Only sdk is consumable today (zero requires).
- **kernel/t1: UNRESOLVABLE.** `…/miniapp-kernel@v0.0.0-…: invalid version …
  remote: Repository not found` (same for any version: Go derives repo
  `PithomLabs/miniapp-kernel` from the module path; no such repo exists, so the
  `kernel/v0.1.3` tag in `miniapp-studio` is never consulted). Root cause: nested
  tags only resolve for repo-path-prefixed modules; `miniapp-kernel`/`miniapp-t1`
  diverge. The G5 premise (tagging suffices) was wrong for these two — caught by
  the mandated compatibility verification before any consumer depended on them.
- **runtime: BLOCKED transitively.** `runtime/v0.1.3` fetches, but its requires
  (`miniapp-kernel`, `miniapp-t1` @ pseudo-zero placeholders) cannot resolve.

## Disposition (no silent assumptions)

- `sdk/v0.1.3`: LIVE and permanent — P1 pins it for golden-summarizer now.
- `kernel/v0.1.3`, `t1/v0.1.3`, `runtime/v0.1.3`: pushed but INERT (unresolvable
  content pointers). Left in place (tag deletion/move was never authorized);
  documented here as superseded. Post-rename, fresh versions will supersede them.
- **New owner TODO (OWNBLOCK-G7):** authorize a Studio module-path rename —
  `miniapp-kernel` → `miniapp-studio/kernel`, `miniapp-t1` → `miniapp-studio/t1`
  (2 go.mod lines + mechanical import rewrites + requires updates + full test
  proof), then cut new `kernel`/`t1`/`runtime` tags from the rename commit.
  Rejected alternatives: vanity-import server (new infra), consumer-side replaces
  (unportable), vendoring (violates §3.3 no-fork rule).
- P1 impact: skeleton + CI + tracker + golden-summarizer (sdk-only ✓) proceed now;
  lane/host migration (kernel/t1/runtime importers) waits on G7. No gate bypassed:
  P1 executes only the rows whose every dependency is satisfied.
