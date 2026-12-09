# D-REF-02 — Sprite wake path, local sidecar (WP2)

ID: D-REF-02
Phase: REF
Title: Sprite wake path, local sidecar
Owner: agent
State: todo
Depends-On: D-REF-01
Evidence:
  - plans/evidence/d-ref-02/wake-proof.json
Labels: UNPROVEN

## Approach

Core→Sprite authenticated private HTTPS wake; agent rehydrates
from Core (P5 protocol, unchanged). Local demo runs the agent
as a sidecar process with the scripted model. Hosted Fly Sprite
leg is OWNER ACTION (frozen here, never faked).

## Acceptance

1. [ ] Wake triggers sidecar agent run on seeded work.
2. [ ] Rehydrate after kill/restart converges.
3. [ ] No agent DB handle; no browser→Sprite (negative tests).
4. [ ] Hosted Fly leg labeled OWNER ACTION with exact unblock.
