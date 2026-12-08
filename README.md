# Miniapps — canonical Miniapp Studio example monorepo

Deployable, reviewable example Miniapps built through the real Miniapp Studio
lifecycle (intent → plan → approval → register → validate → PR → deploy).
Framework code lives in `PithomLabs/miniapp-studio`; this repo holds runnable products.

## Layout

- `golden-summarizer/` — Class A/B golden reference (document summarizer).
- `mom_n_pop/`, `mom-n-pop/` — arrive via the approved migration (G7-gated rows pending).
- `distance/` — arrives in later phases (P2+).
- `plans/` — file-first tracker (`tracker.md`), stable-ID cards (`cards/`), evidence (`evidence/`).
- `Taskfile.yml` + `Taskfile.*.yml` — the complete operator surface (Taskfile-first, zero-CLI).

One Go module (`github.com/PithomLabs/miniapps`); no nested modules without an
owner-approved exception. No imports from Studio `internal/` packages, ever.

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
