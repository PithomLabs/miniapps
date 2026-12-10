# D-FLY-01 — Secure hosted transport (WP1)

ID: D-FLY-01
Phase: FLY
Title: Hosted transport (proxy, remote client, waker)
Owner: agent
State: done
Depends-On: D-FLY-00
Evidence:
  - plans/evidence/d-fly-01/transport-proof.json
Labels: PROVEN

## Approach

Bounded UI `/_agent` reverse proxy; configurable UI bind
(loopback default preserved); remote-HTTPS Agent client mode;
`RemoteSprite` Waker behind `worker.Waker`; full negative-case
battery. Local Sidecar + loopback behavior unchanged.

## Acceptance

1. [x] Proxy allowlists P5 paths only; no credential injection.
2. [x] Remote HTTPS validated; HTTP/redirects/wrong-host refused.
3. [x] Browser cannot obtain the bootstrap token.
4. [x] Local demo unaffected (22/22).
