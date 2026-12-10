# D-REF-07 — Demo tasks: up/test/down/fly (WP7)

ID: D-REF-07
Phase: REF
Title: Demo tasks up/test/down/fly
Owner: agent
State: done
Depends-On: D-REF-06
Evidence:
  - plans/evidence/d-ref-07/demo-proof.json
  - plans/evidence/d-ref-07/demo-up-v1.log
  - plans/evidence/d-ref-07/demo-test-v1.log
  - plans/evidence/d-ref-07/demo-down-v1.log
  - plans/evidence/d-ref-07/demo-fly-v1.log
  - plans/evidence/d-ref-07/lifetime-v1.log
Labels: PROVEN

## Approach

`Taskfile.demo.yml` + `scripts/demo/`: `demo:up` (Docker PG18,
migrates, seed, serve), `demo:test` (full local proof),
`demo:down` (reap). `demo:fly` exists but refuses without
owner-authorized bindings (OWNER ACTION).

## Acceptance

1. [x] `demo:up` → working UI with zero cloud credentials.
2. [x] `demo:test` green end to end (22/22).
3. [x] `demo:down` reaps everything (container inventory).
4. [x] `demo:fly` refuses cleanly without bindings.

## Findings (see demo-proof.json)

- Boot-ctx worker freeze found red by `d-reject` 502 at 21/22;
  fixed (process-lifetime workers) + red-proven regression test.
- Dead-notify test assumption disproven: refused provider →
  OutcomeUnknown → 30s Held snooze, attempt never burns.
- F-UPSTREAM-2 reported (Studio-owned): refused-provider Held
  snooze is silent; demo gates the stub healthy at boot.
