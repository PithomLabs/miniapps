# D-FLY-02 — Sprite wake listener + lifecycle (WP2)

ID: D-FLY-02
Phase: FLY
Title: Sprite listener, Service, Tasks hold
Owner: agent
State: done
Depends-On: D-FLY-01
Evidence:
  - plans/evidence/d-fly-02/listener-proof.json
  - plans/evidence/d-fly-02/service-spec.md
Labels: PROVEN

## Approach

Narrow listener (`GET /healthz`, bearer-gated `POST /wake`);
launches only the existing DB-free Agent binary; Service
definition; Tasks-API hold/heartbeat/release; concurrency +
crash-expiry tests; P5 fencing preserved.

## Acceptance

1. [x] Two routes only; bearer enforced; no shell/fs/admin.
2. [x] Fixed tenant/binary/script; digest-verified model file.
3. [x] Hold active during runs, released after; crash expires.
4. [x] Agent reaches Core only via authenticated HTTPS proxy (client path in WP1; live proof in WP6).
