# D-REF-01 — UI shell + conversation path + SSE projection (WP1)

ID: D-REF-01
Phase: REF
Title: UI shell + conversation path + SSE projection
Owner: agent
State: todo
Depends-On: D-REF-00
Evidence:
  - plans/evidence/d-ref-01/ui-proof.json
Labels: UNPROVEN

## Approach

One page under `distance/ui/` (Go templates + vanilla JS):
conversation section + API v3 examples section. Narrow Role 2b
API (`distance/core/uiapi/`) for reads, message submit, demo
commands. SSE derives from durable Core-owned state with event
IDs + `Last-Event-ID` (projection, never a new journal). Server
session/tenant resolution, CSRF on mutations, output escaping.

## Acceptance

1. [ ] Message round-trip through Core to scripted agent.
2. [ ] Agent question + user reply + resume.
3. [ ] SSE reconnect resumes from durable events.
4. [ ] Restart loses no conversation state.
5. [ ] No UI direct DB; no browser→Sprite (negative tests).
6. [ ] Session isolation + CSRF + escaping battery green.
