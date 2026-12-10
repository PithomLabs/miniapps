# D-FLY-05 — Provision + deploy (WP5)

ID: D-FLY-05
Phase: FLY
Title: Provision 1+1+1, deploy, verify paths
Owner: agent
State: todo
Depends-On: D-FLY-04
Evidence:
  - plans/evidence/d-fly-05/deploy-proof.json
Labels: UNPROVEN

## Approach

After WP0–WP4 gates + owner-bind: create 1 app + 1 Machine +
1 Sprite; push binaries + digest-verified model script;
public Sprite URL only after bearer live; egress narrowed;
verify wake path and callback path end to end.

## Acceptance

1. [ ] Exactly 1 app, 1 Machine, 1 Sprite in personal org.
2. [ ] Public UI HTTPS; Core not exposed.
3. [ ] Sprite reaches Agent API proxy; Core wakes Sprite.
4. [ ] No unrelated resource created, modified, or adopted.
