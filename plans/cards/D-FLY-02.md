# D-FLY-02 — Sprite wake listener + lifecycle (WP2)

ID: D-FLY-02
Phase: FLY
Title: Sprite listener, Service, Tasks hold
Owner: agent
State: todo
Depends-On: D-FLY-01
Evidence:
  - plans/evidence/d-fly-02/listener-proof.json
Labels: UNPROVEN

## Approach

Narrow listener (`GET /healthz`, bearer-gated `POST /wake`);
launches only the existing DB-free Agent binary; Service
definition; Tasks-API hold/heartbeat/release; concurrency +
crash-expiry tests; P5 fencing preserved.

## Acceptance

1. [ ] Two routes only; bearer enforced; no shell/fs/admin.
2. [ ] Fixed tenant/binary/script; digest-verified model file.
3. [ ] Hold active during runs, released after; crash expires.
4. [ ] Agent reaches Core only via authenticated HTTPS proxy.
