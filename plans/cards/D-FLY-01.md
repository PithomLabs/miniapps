# D-FLY-01 — Secure hosted transport (WP1)

ID: D-FLY-01
Phase: FLY
Title: Hosted transport (proxy, remote client, waker)
Owner: agent
State: todo
Depends-On: D-FLY-00
Evidence:
  - plans/evidence/d-fly-01/transport-proof.json
Labels: UNPROVEN

## Approach

Bounded UI `/_agent` reverse proxy; configurable UI bind
(loopback default preserved); remote-HTTPS Agent client mode;
`RemoteSprite` Waker behind `worker.Waker`; full negative-case
battery. Local Sidecar + loopback behavior unchanged.

## Acceptance

1. [ ] Proxy allowlists P5 paths only; no credential injection.
2. [ ] Remote HTTPS validated; HTTP/redirects/wrong-host refused.
3. [ ] Browser cannot obtain the bootstrap token.
4. [ ] Local demo unaffected.
