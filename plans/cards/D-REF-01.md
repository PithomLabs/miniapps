# D-REF-01 — UI shell + conversation path + SSE projection (WP1)

ID: D-REF-01
Phase: REF
Title: UI shell + conversation path + SSE projection
Owner: agent
State: done
Depends-On: D-REF-00
Evidence:
  - plans/evidence/d-ref-01/ui-proof.json
  - plans/evidence/d-ref-01/ui-v1.log
Labels: PASS

## Approach

One page under `distance/ui/` (Go templates + vanilla JS):
conversation section + API v3 examples section. Narrow Role 2b
API (`distance/core/uiapi/`) for reads, message submit, demo
commands. SSE derives from durable Core-owned state with event
IDs + `Last-Event-ID` (projection, never a new journal). Server
session/tenant resolution, CSRF on mutations, output escaping.

## Acceptance

1. [x] Message round-trip through Core to scripted agent.
2. [x] Agent question + user reply + resume.
3. [x] SSE reconnect resumes from durable events.
4. [x] Restart loses no conversation state.
5. [x] No UI direct DB; no browser→Sprite (negative tests).
6. [x] Session isolation + CSRF + escaping battery green.

## Decision log

- uiapi wire carries no identity fields (tenant/project/contact
  server constants); strict decode refuses smuggling.
- SSE cursor is (created_at,id)+(updated_at,id); garbage cursors
  restart from beginning (same-conv, authorized, tested).
- Agent "questions" are respond proposals (frozen v1 unchanged);
  the UI renders MsgOut proposals as agent messages.
- Intake mints zero-cap ledgers (fail-closed); demo setup funds
  the synthetic demo conv ledger via existing Ensure/Raise (no
  new authority; production tenants unaffected).
- Dispatch worker unwired in serve (pre-existing P4/P5 topology
  gap): WP1 e2e flips pending→running explicitly; WP2 wires
  dispatch + real Wake and removes the step.
- UI role takes no DSN (serve rejects nothing — it never
  resolves one; local.New refuses the UI role outright).
