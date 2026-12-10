# D-FLY-04 — Fly task surface + owner bind (WP4)

ID: D-FLY-04
Phase: FLY
Title: fly:* tasks + secure binding
Owner: agent
State: todo
Depends-On: D-FLY-03
Evidence:
  - plans/evidence/d-fly-04/tasks-proof.json
Labels: UNPROVEN

## Approach

`fly:preflight` (read-only), `fly:owner-bind` (hidden input,
`verify-full`, generated tokens, stdin secret import, 0600
Sprite config), `fly:deploy/status/proof/stop` (+`fly:destroy`
separately confirmed, never automatic). Fail-closed, retryable.

## Acceptance

1. [ ] Preflight read-only; deploy refuses without bindings.
2. [ ] Owner-bind never exposes secrets in args/logs/evidence.
3. [ ] Neon lineage verified (synthetic-only parent) or refused.
4. [ ] Every task safe to retry.
