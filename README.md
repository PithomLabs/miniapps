# Miniapps — canonical Miniapp Studio example monorepo

Deployable, reviewable example Miniapps built through the real Miniapp Studio
lifecycle (intent → plan → approval → register → validate → PR → deploy).
Framework code lives in `PithomLabs/miniapp-studio`; this repo holds runnable products.

## Layout

- `golden-summarizer/` — Class A/B golden reference (document summarizer).
- `mom_n_pop/`, `mom-n-pop/` — arrive via the approved migration (G7-gated rows pending).
- `distance-agent-2a/` — Role 2a definition + planning (scaffolding: README + `plans/`; implementation in its authorized phase).
- `distance-agent-2b-ui/` — Role 2b + UI definition (scaffolding: README only; implementation in its authorized phase).
- `contracts/` — shared cross-role contract boundary (scaffolding: README only; contract files in their authorized phases).
- `plans/` — file-first tracker (`tracker.md`), stable-ID cards (`cards/`), evidence (`evidence/`).
- `Taskfile.yml` + `Taskfile.*.yml` — the complete operator surface (Taskfile-first, zero-CLI).

Structural scaffolding (READMEs, planning) is tracked explicitly so its presence is
verifiable; it must never be mistaken for implemented functionality. Each role README
states what exists today (documentation) versus what its authorized phases will add.

Root module `github.com/PithomLabs/miniapps`; each deployable example is a
self-contained nested module (offline sandbox validation requirement — see the
nested-modules allowlist and the §3.1 exception request on the P1 PR). No imports
from Studio `internal/` packages, ever.

## Quickstart

Prereqs: Go toolchain (see `go.mod`), `task`, Docker (for DB-backed lanes).

```sh
task test:unit     # hermetic suite: gofmt + vet + go test -race
task tracker:check # tracker integrity (no done-without-proof, no dangling IDs)
```

CI (`.github/workflows/ci.yml`) runs build, import-guard, hermetic tests, policy
checks, and evidence upload on every PR. Higher tiers (Docker PG18 legs, Neon,
Fly) are separately gated per the phase plans.

## Conventions

- Dependencies on Studio modules are pinned versions only (`sdk v0.1.3` today;
  `kernel`/`t1`/`runtime` after the G7 rename + re-tag). No `replace`, no float.
- Every `done` tracker card links on-disk proof manifests (exact SHA, command,
  exit status, pass/fail/skip counts). Labels: PASS / FAIL / UNPROVEN / NOT-RUN /
  OWNER-ACTION — never bare "done".
- Secrets never enter the repo, Taskfile args, logs, or evidence.
