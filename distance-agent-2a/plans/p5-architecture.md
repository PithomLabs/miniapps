# P5 architecture record — Role 2a bounded agent runtime

**Date:** 2026-12-09. **Base:** `main` @ `980a959` (PR #6 merge).
**Branch:** `distance/p5-agent-runtime`. Authority: plan3 §6, plan4
P5, Studio PR #9 amendment, prompt5 + prompt6 (HOLD corrections
incorporated), AGENTS.md/R-0. v1 contract frozen; AP1-B1 booking
limitation carried (no v3 booking persistence/readback).

## Process boundary

Two OS processes, one narrow contract. The agent process
(`distance/agent/cmd/agent/`) holds NO database handles: loopback
HTTP client only, no DSN flag, no pool. All durability lives in
Core (Postgres + River). Local supervisor launches core slice
(workers + API) and agent slice (loop) as siblings; P9/Fly owns
real deployment later.

## Core agent-service API (Role 2b, `distance/core/agentapi/`)

Versioned loopback endpoints, run-scoped bearer auth + per-boot
supervisor bootstrap credential (0600 file, never logged):

- `drain` — atomically claim one eligible run (see claims), return
  context + claim token. Eligible: status `running` (dispatched +
  gated by P4 — never `pending`, which would bypass dispatch
  gating), no live claim, pre-deadline, generation current,
  conversation `active_agent`.
- `context` — conversation slice, knowledge content + digests,
  budgets, generation. Verified reads.
- `availability` — Core-owned tenant/resource-scoped read seam
  over a deterministic fixture. Never a mutating hold.
- `callback` / `result` / `event` / `progress` — idempotent
  callback record (P4 receiver underneath), usage updates.
- `heartbeat` — atomic claim renewal (extends expiry in-tx).
- `propose` — effect proposals: `book` = ONE tx creating booking
  + effect + subject + `effect.execute` River job (transactional
  enqueue), idempotency from stable run + tool-call identity;
  `escalate` = authorized machine transition + receipt;
  `respond` = pending-undelivered message row + stable ref +
  receipt, NEVER enqueued for delivery (P6 owns the channel).

## Agent claims (migration 000016, new `agent_claims` table)

P4's `lease_until` is NOT process ownership (poll refreshes it
unconditionally; `TouchRun` checks no owner). P5 mints its own:
epoch + opaque token (SHA-256 stored, constant-time compare) +
expiry. Every endpoint verifies token + epoch + expiry AND
`generation_at_start == conversations.generation` AND
`active_agent`; writes do check + mutation atomically with the
conversation row locked. Audit-only callbacks verify identically
but record (never authorize business actions post-takeover).
Failed renewal ⇒ agent cancels in-flight model/tool work and
stops proposing. Restart reclaims post-expiry (epoch++ kills the
old token); duplicates converge via Core identities.

## Turn checkpoint (migration 000018)

Model-generated tool-call IDs are unstable across replay, so Core
assigns stable turn/tool-call identities from its own sequences,
persists the normalized model response/intent BEFORE consequential
proposals, and records inputs/outcomes/proposal refs. Reclaim
recovers checkpoint + completed results; conflicting content for a
recorded logical identity is refused (never a fresh effect).
Critical invariant: commit proposal → lost response → SIGKILL →
replacement replays ⇒ original effect + receipt, exactly one
booking + one provider execution.

## Run completion (finish endpoint, D-P5-06)

Nothing else marks runs terminal, so finished runs would re-drain
forever: the agent closes each run via `POST .../finish`
(done|stopped+reason → `succeeded` + `stop_reason`, reusing the P4
status vocabulary — no migration, no new values). Fully fenced
(locked verify); idempotent first-wins (lost responses replay
safely). The loop finishes on done, non-cancel stops, and
persistent errors (poison runs recorded, never redrain-looped);
fencing, cancellation, and transient failures leave the run
running so reclaim resumes/retries. Done ⟺ durably finished.

## Digest snapshot (migration 000017) + resolver

Run creation snapshots policy + knowledge digests in-tx (minimal
creator change, classified per §7). Core resolver maps digest →
versioned seed-corpus bytes, verifies sha256 before serving,
refuses missing/mismatched/unapproved; `blob_ref` constrained to
corpus addressing (no arbitrary refs/URLs). Corpus single-sourced
(`distance/db/seed/knowledge/v1/` + manifest), shared with evals.

## Turn loop (Role 2a, `distance/agent/`)

`turn/` runs model→validate→tools→results→propose→report with
turn/tool/token/time limits, timeouts, cancellation, graceful
stop; policies immutable to the model. `model/` = provider-neutral
interface + scripted fake (shapes journaled, never prompts) +
Connector stub (OWNER ACTION until G3b). `knowledge/` validates
digests + provenance. `tools/` implements the six v1 tools:
reads sync, proposals as receipts. `client/` = HTTP client.
`eval/` + `testdata/corpus/v1/` = reproducible harness.
`cmd/agent/` = DB-free entrypoint. Statelessness: nothing
authoritative on disk (audit test); cold start reclaims + drains.

## Budget/usage split

Core enforces (ledgers, hard pause, effect authorization). Agent
intakes remaining limits, stops gracefully, reports actual vs
estimated usage. No second ledger anywhere in Role 2a.

## Package responsibility map

| Package | Owner | Responsibility |
|---|---|---|
| `distance/agent/turn/` | 2a | bounded loop, limits, stop rules |
| `distance/agent/model/` | 2a | provider interface + fake + stub |
| `distance/agent/knowledge/` | 2a | digest validation + provenance |
| `distance/agent/tools/` | 2a | six v1 tools, strict validation |
| `distance/agent/client/` | 2a | Core HTTP client |
| `distance/agent/cmd/agent/` | 2a | DB-free entrypoint |
| `distance/agent/eval/` | 2a | harness + corpus runner |
| `distance/core/agentapi/` | 2b | service API + runner wiring |
| `distance/db/store/` + `000016–18` | 2b | claims/digests/checkpoint/proposals |
| `distance/db/seed/knowledge/` | 2b data | versioned corpus |
| `distance/core/runtime/v1/` | Shared | frozen contract (untouched) |
| `distance/fakes/*` | Fixture | deterministic doubles (tests only) |

## Explicit non-goals (carried)

AP1-B1 v3 booking persistence (Gate 1 STOP stands); P6–P13;
Studio changes; Fly/Neon/live ops; production credentials/merge.
