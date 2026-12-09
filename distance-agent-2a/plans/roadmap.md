## 2026-12-09 1200

The Studio-integration → P3 mandate is now **closed successfully**. Both repositories are integrated, P2 and P3 are published, and the publication record is merged.

P0–P3 COMPLETE

## **1. Current verified state — December 9, 2026**

| Milestone                              | Status              | Evidence                      |
| -------------------------------------- | ------------------- | ----------------------------- |
| P0 — Authority and architecture        | Complete            | Formal P0 exit                |
| P1-now — Monorepo foundation           | Merged              | Miniapps PR #1                |
| P1-later — Migration and Studio rewire | Merged              | Miniapps PR #2, Studio PR #13 |
| P2 — Local-first foundation            | Merged              | Miniapps PR #4                |
| P3 — Contracts and Core data model     | Accepted and merged | Miniapps PR #4                |
| P3 publication record                  | Merged              | Miniapps PR #5                |
| P4 — Core durability and effects       | In review           | Miniapps PR #6                |

**Latest repository state:**

- Miniapps `main`: `7f9e8a181dd8ff8e338eb70d8d76b7b25c5d8d51`

- Studio `main`: `b50ae1650fd5989e7ea39fe2fbf1263d934e8b7c`

- PR #5 post-merge CI:&#x20;

  SUCCESS

  [Workflow run](https://github.com/PithomLabs/miniapps/actions/runs/48225864218?utm_source=chatgpt.com)

- Studio pin remains intentionally at `fed0cc0`.

The publication addendum records the merge, tree fidelity, inventory, CI results, and deferred work.

## **2. The remaining roadmap: P4–P13**

The authoritative sequence is in [plan3.md](https://github.com/PithomLabs/miniapps/blob/main/distance-agent-2a/plans/plan3.md?utm_source=chatgpt.com) and its implementation breakdown in [plan4.md](https://github.com/PithomLabs/miniapps/blob/main/distance-agent-2a/plans/plan4.md?utm_source=chatgpt.com).

## **P4 — Core durability and effects**

IN PR #6 — AWAITING REVIEW AND MERGE (implementation complete; merge requires human approval)

Build the deterministic Core execution engine.

- Transactional inbox/outbox and deduplication.
- River-backed durable worker integration, after verifying transaction and retry semantics.
- Stable `run_id` dispatch and idempotent callbacks.
- Durable leases, attempts, deadlines, and dead-letter handling.
- UNKNOWN outcome reconciliation; never blindly retry ambiguous external effects.
- Booking hold/confirm/expiry and generic signed-webhook CRM adapter.
- Atomic generation fencing at the effect authorization boundary.
- Race-safe budget enforcement.

**Acceptance:** crash, replay, concurrency, idempotency, fencing, and reconciliation tests all pass.

**P5 — Role 2a agent runtime**

Implement the bounded conversational agent: digest-pinned knowledge, scoped context, budgeted tool selection, structured proposals, provider-neutral model adapter, stateless-per-turn behavior, and transcript evaluations.

**P6 — Two-way Slack**

Secure inbound Events API, signature verification, replay protection, deduplication, outbound Connector delivery, and UNKNOWN reconciliation. Prove a real round trip in an approved test workspace.

**P7 — Minimal operator UI**

Server-rendered Go interface with three buckets, conversation history, agent status, escalation, takeover/hand-back, receipts, and safe outage states. Core read API only.

**P8 — Real Studio lifecycle**

Prove both Role 2a and Role 2b are authored, approved, validated, admitted, and deployed through the actual Miniapp Studio lifecycle, without manual bypass.

**P9 — Fly demo**

UI + Core Machine and independent persistent Sprite, Studio-managed connectivity, and a real Slack round trip. This proves functionality, not production isolation.

**P10 — Production-like security topology**

Separate public UI, private Core, and independent Sprite. Prove narrow connectivity, credential isolation, rotation, revocation, and negative connectivity. Use private HTTPS fallback if custom 6PN cannot prove least privilege.

**P11 — Neon readiness**

Branch-scoped PostgreSQL 18, `verify-full` TLS, endpoint enforcement, PgBouncer compatibility, migration and recovery tests. No production-branch mutation.

**P12 — Owner business loop**

Gate 1 budget authorization, autonomous execution with all-in cost accounting, hard spending pause, Gate 2 ship/no-ship decision, ledger-backed business metrics, weekly digest, and sunset proposals.

**P13 — Final acceptance**

Product and framework scorecards, reproducible evidence manifests, cost/latency baselines, teardown proof, and all 19 plan3 exit criteria evidenced.

## **3. What should happen immediately?**

I recommend three actions, in this order.

**First: reconcile the roadmap's progress records.**

The current `plan4-progress.md` still contains pre-completion statements saying P2 is uncommitted and P3 is locked. That is now outdated. Update it to reflect PR #4 and #5, the completed P2/P3 evidence, and the remaining gates. This is documentation reconciliation, not another implementation phase.

**Second: resolve the small outstanding documentation PR.**

[Miniapps PR #3](https://github.com/PithomLabs/miniapps/pull/3?utm_source=chatgpt.com) remains open. It contains the Go-floor comment correction and is independent of P3, but its base is still `fed0cc0` and GitHub currently reports it non-mergeable. Rebase/update it against current `main`, validate, and close it through the normal review process.

**Third: authorize P4.**

This is the next meaningful engineering milestone. P4 converts the P3 contracts and storage model into a durable execution system.

One important dependency: P0-2 verified the River module path and version, but P4 must still prove the real transaction, uniqueness, and retry semantics before integrating it. Also, the outstanding Connector dashboard facts (G3b) must be resolved before the live P5/P6/P10 integration legs.

**Update 2026-12-09:** P4 has since been authorized and implemented; it is in PR #6 awaiting review and merge.

## **4. What the architecture is building toward**

## **Distance Miniapps — target system**

**Role 1 — Miniapp Studio**

Authoring, governance, approval, lifecycle, deployment, and evidence.

**Role 2a — Agent**

Bounded intelligence, conversation, knowledge retrieval, structured proposals.

**Role 2b — Core**

Durable authority, tenant scope, transactions, workflows, idempotency, effects.

**Operator experience**

Needs-you / Running-quietly / Done-today, receipts, takeover, and business oversight.

Studio creates and governs the software. Core owns business authority. The agent proposes and communicates; it never becomes the authority.

The ultimate goal is not merely to build a chatbot. It is to demonstrate that Miniapp Studio can produce, govern, and deploy an AI agent alongside a deterministic business system, with durable effects and human control.

**My recommendation:** reconcile the progress records, then move to a P4 GO decision. P4 is the right next phase, but remains unauthorized until you explicitly approve it. [SUPERSEDED 2026-12-09: P4 was authorized, implemented, and is in PR #6 awaiting review and merge.]

## P5 authorization record (2026-12-09, append-only)

- P4 merged through PR #6 (merge commit `980a959`); cards D-P4-01..08 accepted.
- P5 (Role 2a agent runtime) is the current authorized phase on branch `distance/p5-agent-runtime`; cards D-P5-01..08.
- P6–P13 remain unauthorized. API v3/AP1 is the platform direction with honest per-surface mapping; the carried AP1-B1 Gate 1 booking-state gap stands (no v3 booking persistence/readback).
- G3b live Connector facts remain an owner-controlled prerequisite (live legs OWNER ACTION).
- D-P5-02 done 2026-12-09: Core agent-service API (claims, checkpoint, proposals, digests, availability) with 21-test API battery + critical lost-response replay proof; evidence in `plans/evidence/d-p5-02/`.
- D-P5-03 done 2026-12-09: agent model boundary (provider interface, scripted fake, keyless connector stub) 10/10 hermetic; evidence in `plans/evidence/d-p5-03/`.
- D-P5-04 done 2026-12-09: pinned knowledge loads (agent verifier + single-sourced seed corpus, resolver rewired) 12/12 hermetic, integration 25 ok; evidence in `plans/evidence/d-p5-04/`.
- D-P5-05 done 2026-12-09: six v1 tools + Core boundary (v1-mirror strictness pinned behaviorally, receipts recorded, no agent-side effects) 15/15 hermetic; evidence in `plans/evidence/d-p5-05/`.
- D-P5-06 done 2026-12-09: turn loop + client + entrypoint + finish endpoint + SIGKILL drills (43 hermetic + 6 live legs, integration 29 ok); evidence in `plans/evidence/d-p5-06/`.
- D-P5-07 done 2026-12-09: budgets/usage (cooperative stop, exact reporting, pause/resume) + 26-case eval corpus (pinned SHA, `agent:eval`) + frozen G3b request; evidence in `plans/evidence/d-p5-07/`.
- D-P5-08 done 2026-12-09: acceptance (live end-to-end, per-commit fresh validation, report + §14 packet); PR opened, STOP unmerged; evidence in `plans/evidence/d-p5-08/`.
- P5 PR #7 https://github.com/PithomLabs/miniapps/pull/7 opened from `0eb9b41` (base `980a959`); review requested, merge pending explicit owner approval; P6 unauthorized.
