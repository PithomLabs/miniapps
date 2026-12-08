# distance-agent-2a — Role 2a: bounded business conversational agent

Role 2a is the Distance product's **bounded conversational-agent runtime**: it holds
customer conversations, consults approved knowledge, extracts qualifying information,
checks availability, and proposes actions. It is a Miniapp business runtime — **not**
Studio's authoring/coding agent, not a general-purpose harness, and not an arbitrary
autonomous loop (see Roadmap Amendment 02, Studio PR #9).

## Deployment target

A dedicated persistent Fly Sprite. The agent is stateless per turn: conversation
history, run state, tool results, and business records live in Role 2b Core, never
as authoritative state on the Sprite. Sleep/wake restarts re-register and drain work
from Core's durable queue.

## Six-tool authority boundary (`distance-agent-runtime/v1`)

Reads: `kb_lookup` (digest-pinned knowledge), `extract_fields` (pure computation),
`check_availability` (Core-mediated, scoped). Effect proposals only: `book`,
`escalate`, `respond` — every proposal carries tenant/project/conversation/run/
generation/expiry/idempotency scoping, and Core authorizes and executes it. No shell,
filesystem, arbitrary HTTP/SQL/MCP, or unbounded tool registry is ever available.

## Status: scaffolding, not implementation

This directory currently holds planning and (in its authorized phase) will hold the
Role 2a implementation. Nothing here executes today.

## Planning and evidence (preserved, not summarized)

- Architecture: `plans/plan3.md` (approved) · implementation plan: `plans/plan4.md`
- P0 records + design prep: `plans/p0/` (baseline, dependency map, Fly6PN audit,
  connector record, `prep/a-02…a-30`)
- Owner gates + P0-EXIT: `plans/p0/todo-owner-actions.md`
- Build-layout constraint under review: finding F-STRUCT-01 (D-P1-05 evidence) —
  no nested modules are created by the scaffolding task.
