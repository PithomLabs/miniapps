# D-REF-07 — Demo tasks: up/test/down/fly (WP7)

ID: D-REF-07
Phase: REF
Title: Demo tasks up/test/down/fly
Owner: agent
State: todo
Depends-On: D-REF-06
Evidence:
  - plans/evidence/d-ref-07/demo-proof.json
Labels: UNPROVEN

## Approach

`Taskfile.demo.yml` + `scripts/demo/`: `demo:up` (Docker PG18,
migrates, seed, serve), `demo:test` (full local proof),
`demo:down` (reap). `demo:fly` exists but refuses without
owner-authorized bindings (OWNER ACTION).

## Acceptance

1. [ ] `demo:up` → working UI with zero cloud credentials.
2. [ ] `demo:test` green end to end.
3. [ ] `demo:down` reaps everything (container inventory).
4. [ ] `demo:fly` refuses cleanly without bindings.
