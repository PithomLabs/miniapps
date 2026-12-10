# D-FLY-00 — Preflight + base verify + resource plan (WP0)

ID: D-FLY-00
Phase: FLY
Title: Preflight, base verify, resource plan
Owner: agent
State: done
Depends-On: (none)
Evidence:
  - plans/evidence/d-fly-00/preflight-proof.json
  - plans/evidence/d-fly-00/resource-plan.md
  - plans/evidence/d-fly-00/ownership.md
Labels: PROVEN

## Approach

Read `AGENTS.md` + `AGENTS_ROLE_BOUNDARIES.md` in full; verify
the five PR #8 merge conditions against GitHub; flyctl/org/
region/resource preflight (read-only); Sprite docs conformance
(Tasks API, Services, URL auth, egress); file D-FLY-00..08;
record base SHA, org correction, and resource/cost plan.

## Acceptance

1. [x] PR #8 merged at `9766a29f`; exact merge verified.
2. [x] Fresh worktree + `distance/fly-live-poc` at the merge commit; canonical checkout untouched.
3. [x] Fly login + org + empty-target inventory recorded; no unrelated resource adopted.
4. [x] Resource plan: personal org, sin pending Neon region, shared-cpu-1x/256MB, costs reported.
5. [x] Cards filed; tracker updated; `evidence:collect` green.
