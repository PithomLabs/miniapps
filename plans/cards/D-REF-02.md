# D-REF-02 — Sprite wake path, local sidecar (WP2)

ID: D-REF-02
Phase: REF
Title: Sprite wake path, local sidecar
Owner: agent
State: done
Depends-On: D-REF-01
Evidence:
  - plans/evidence/d-ref-02/wake-proof.json
  - plans/evidence/d-ref-02/wake-v1.log
Labels: PASS

## Approach

Core→Sprite authenticated private HTTPS wake; agent rehydrates
from Core (P5 protocol, unchanged). Local demo runs the agent
as a sidecar process with the scripted model. Hosted Fly Sprite
leg is OWNER ACTION (frozen here, never faked).

## Acceptance

1. [x] Wake triggers sidecar agent run on seeded work.
2. [x] Rehydrate after kill/restart converges.
3. [x] No agent DB handle; no browser→Sprite (negative tests).
4. [x] Hosted Fly leg labeled OWNER ACTION with exact unblock.

## Decision log

- Dispatch-only runner (DispatchWorker on the agent queue + real
  D-P4-06 budgets gate + durable kernel claim store); effect/
  poll/sweep/notify/reconcile workers intentionally unwired.
- Waker selection: sidecar when an agent binary resolves, else
  Manual (runs wait for explicit invocation — loud, P5 model).
  Exit map: 0/2 nil, 1 error, ctx-cancel kills.
- Core URL for sidecar agents is serve's own loopback port;
  bootstrap travels by inherited env (serve never reads it).
- WP1 e2e gap-step removed: the drill now proves UI→intake→
  dispatch→wake→agent→page+SSE with zero shortcuts.
- Rehydrate-after-kill is compositional (stated, not implied):
  sidecars are stateless per wake (drain from Core); a killed
  sidecar's wake errors → dispatch retries → re-wake reclaims
  via Core checkpoint (P5 kill drills + turn suite re-verified
  green in wake-v1.log). No dedicated kill-mid-wake drill.
