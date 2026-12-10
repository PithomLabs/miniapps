# D-FLY-06 — Live conversational proof (WP6)

ID: D-FLY-06
Phase: FLY
Title: Browser-to-Sprite 12-step proof
Owner: agent
State: todo
Depends-On: D-FLY-05
Evidence:
  - plans/evidence/d-fly-06/conversation-proof.json
Labels: UNPROVEN

## Approach

Run the 12-step battery over the public UI: unique synthetic
message → durable run → authenticated Sprite wake → Agent
executes on Sprite → HTTPS callbacks → persisted reply → SSE
delivery → refresh + `Last-Event-ID` resume. Host/process
evidence for Sprite execution.

## Acceptance

1. [ ] Agent binary proven executing on the Sprite.
2. [ ] Callbacks accepted under P5 claim/fencing.
3. [ ] Durable reply delivered; refresh + resume clean.
4. [ ] No local sidecar in the hosted path.
