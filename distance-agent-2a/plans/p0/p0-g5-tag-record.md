# G5 — Module-tag outcome record (complete: sdk/v0.1.3 + kernel/t1/runtime/v0.1.4 live)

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

## v0.1.4 publication (G7) — 2026-12-08

Authorization: owner G7 publication approval (push branch, PR,
merge, push existing tags, remote verification). No tags moved,
recreated, or force-pushed; no history rewritten.

Studio PR #12 (`g7-module-rename` → `main`) merged as
`601ea2ac68064223dbc09c6a73a0beb33d68daf4` (parents
`9cb87065cdcc6eb2e8111a53c754af3f7e9bf7cc` +
`2b1b3c79ad4628c3babcce2d14cc200654f04b58`; merged tree ==
G7 tree). PR checks green (CodeRabbit, GitGuardian).

## Tags pushed (all annotated, all peel to `2b1b3c79`)

| Tag | Object | Peel | Remote |
|---|---|---|---|
| `kernel/v0.1.4` | `92dd1f2a5` | `2b1b3c79` | pushed ✓ |
| `t1/v0.1.4` | `5dd80f23c` | `2b1b3c79` | pushed ✓ |
| `runtime/v0.1.4` | `7ecdc69c9` | `2b1b3c79` | pushed ✓ |

Full identities (observed via `git ls-remote`, `^{}` peels):
- `kernel/v0.1.4`: obj
  `92dd1f2a5272f550cb3e2bcfccc093557d237b22` →
  `2b1b3c79ad4628c3babcce2d14cc200654f04b58`
- `t1/v0.1.4`: obj
  `5dd80f23c8e43ee14f204479e2449fbcde4c6f5d` →
  `2b1b3c79ad4628c3babcce2d14cc200654f04b58`
- `runtime/v0.1.4`: obj
  `7ecdc69c9a5a2a676128a1bf69ca99027e505328` →
  `2b1b3c79ad4628c3babcce2d14cc200654f04b58`

Remote tag objects are byte-identical to the locally created
ones (pushed as new tags, never recreated). Pre-existing
v0.1.3 tags untouched.

## Resolution proof (default proxy, no `replace` directives)

- `go list -m …/kernel@v0.1.4 …/t1@v0.1.4
  …/runtime@v0.1.4`: exit 0 — all three resolve.
- Scratch consumer (`/tmp/g7pub`, since reclaimed):
  requires kernel + t1 @ v0.1.4, imports `kernel`,
  `kernel/audit`, `t1/durable`, `t1/river`; `go mod tidy`
  + `go build` exit 0; binary prints `g7pub-ok`.
  Record:
  `miniapp-studio:plans/prompt_g7/evidence/tag-resolution-published-v1.log`.
- `sdk/v0.1.3` re-proven post-merge (`go list -m` exit 0).

## Disposition

- `kernel/t1/runtime/v0.1.4`: LIVE — P2/P3/P4 build Core
  on `t1/durable`, `t1/river`, kernel at these pins.
- `sdk/v0.1.3`: still LIVE (path unchanged by G7).
- `kernel/t1/runtime/v0.1.3`: remain INERT pointers;
  superseded, never deleted, never referenced.
- OWNBLOCK-G7 is closed (see A-30). P1 lane/host
  migration rows are dependency-satisfied on the
  Studio side; P1 itself still needs its phased GO.
