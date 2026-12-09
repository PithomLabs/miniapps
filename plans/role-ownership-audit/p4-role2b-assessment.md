# Role Ownership Audit — P4/Role 2b Assessment

**Question:** is P4 (Core durability and effects) correctly located and architecturally owned, and can it proceed without absorbing Role 2a?

## Status at baseline: P4 is authorized but unimplemented

At `7f9e8a1` there is no P4 implementation to misplace: no workers, no outbox scheduling, no callbacks, no fencing execution, no budget enforcement beyond P3's ledger primitive, no adapters. (P4-branch work-in-progress — D-P4-01..08 cards, ADR-0001, one additive `TransitionWithStore` refactor — is uncommitted, Role 2b-placed, and outside baseline scope; noted here, not judged.)

## Ownership assessment: P4 belongs to Role 2b and can stay there

- Every P4 work package (transactional inbox/outbox, River lifecycle, callbacks, fencing, budgets, booking/webhook adapters, failure matrix) maps to Role 2b responsibilities in plan3 §7, plan4 §P4, and the rule.md invariant. No package requires agent-loop, model, prompt, or Sprite-service code.
- The P5 boundary is crisp: fake wake targets, scripted providers, and the v1 proposal schemas are P4's only 2a-shaped seams, all fixtures/interfaces. The existing `distance/fakes/model` scripted double is the proven pattern (canned turns, usage journaling, secret-hygienic).
- Operability without the agent holds structurally: P4 will depend on zero Role 2a implementation because none exists; the D-P4-08 matrix (duplicated/delayed/restarted/invalid agent behaviors against fakes) will prove it behaviorally.

## Placement assessment: P4 must land at the ruled location from day one

- P3's `distance/` layout (stores/machine/projector/seed/v1) is the foundation P4 extends; all P4 persistence and worker code naturally extends `distance/db/**` + `distance/core/**` with Core-owned tests.
- If the owner rules (a) confirm `distance/`: P4 proceeds with zero layout friction; D-P4 cards gain one ownership line each (all Role 2b / Shared / Fixture).
- If the owner rules (b) relocate: P4 MUST wait for R-4 (or land post-move) — starting P4 implementation pre-move would strand new code at the old paths and double the relocation cost. This is the one sequencing constraint the audit imposes on P4.

## Required P4 boundary instrumentation (from rule.md, adopted)

- D-P4-08 runs dependency-direction tests (2a-import ban, contract-purity, fakes-import rule) plus authority tests (unauthorized/stale/invalid-tenant/exhausted-budget effects all fail closed; duplicate callbacks converge).
- The P4 review packet classifies every changed production file as Role 2b / Shared contract / Test fixture; any Role 2a implementation file is a P4 blocker, not cleanup.

## Verdict for P4

**CLEAR TO PROCEED on Role 2b placement, conditional on the R-0 ruling landing before P4 implementation commits begin.** No P4 work needs relocation today because no P4 work is merged; the only P4-branch delta so far (additive machine method) is correctly placed under either ruling's Core Tree except in the (b) variant it would move with the rest of `distance/`.
