# AGENTS.md — AI-agent operating instructions for the miniapps repo

## Module and dependency boundaries (hard rules)

- Root module `github.com/PithomLabs/miniapps` plus allowlisted nested modules
  (`scripts/ci/nested-modules-allowlist.txt` — deployable trees only, each
  self-contained for offline sandbox validation; §3.1 exception requested in the
  P1 PR, merge-gated). Any other nesting fails CI.
- Studio dependencies are PINNED versions only. The sole permitted `replace` form
  is `./third_party/` path-pins inside allowlisted modules, each proven
  byte-identical to its pinned upstream by `vendor-drift.sh` (version read from
  the module's own require — single-sourced). Never float, never hand-fork.
- Never import `miniapp-studio/internal/*` or `miniapp-studio-ui/internal/*`.
  Control-plane functions go over Studio HTTP/MCP/wire contracts, never imports.
- Kernel authority is never copied or reimplemented here. Missing capabilities get
  a minimal SDK/contract export proposal to Studio, not a local fork.

## Taskfile-first, zero-CLI

- Every repeatable operation is a `task` target; scripts hold logic under `scripts/`.
- Tasks declare their tier: `local` (default, hermetic) or `live` (owner-gated;
  refuses without its authorization handshake). Never blur the two.
- No credentials in task args, logs, or evidence. Secret-shaped additions fail CI
  unless marked `synthetic` + allowlisted with human review.

## Evidence discipline

- Tracker: `plans/tracker.md` derives from `plans/cards/*.md`. Card states and labels
  per the schema in `plans/cards/README.md`. `task tracker:check` must pass.
- Done means proven: link proof manifests (SHA, command, exit, counts, artifacts).
  Timeouts and skips are UNPROVEN/NOT-RUN, never green.

## Authorization boundaries

- No merges, tags, releases, or deployments without explicit owner approval.
- No cloud, Neon, or production operations except through their documented,
  separately authorized gates. Local Docker lanes only by default.
- Lane/host migration rows stay blocked on G7 (Studio module rename + re-tag) until
  that TODO closes. Golden rows proceed on `sdk v0.1.3`.
