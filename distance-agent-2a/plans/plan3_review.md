## Deepseek

**Approval.** The plan resolves all six structural blockers from the prior review and all five contradictions, and the residual items are correctly structured as P0 discovery gates rather than hidden assumptions.

**Resolved:**

1. Sprite statefulness — §6.3: stateless per turn; Role 2b owns all durable state; filesystem holds only binary + non-secret config.
2. Cross-repo dependency — §3.3: never import Studio `internal`; verify public surfaces at P0; propose smallest SDK export if a gap exists.
3. Fly6PN fallback — §10.2: selection gate among (a) custom-6PN peer, (b) private Sprite HTTPS wake/callback, (c) existing Studio primitive; automatic fallback preserves the same application contract.
4. Demo vs production proof — §5.1, §5.3 #6, §18.2, §22: demo proves functional integration only; production topology proves host isolation.
5. P0 relocation impact — §3.2: file-by-file migration matrix; no deletion before Studio tests/CI updated; sequenced with W0.
6. `items`/projection ownership — §3.4: Role 2b owns its own DB and `items` table; import a public implementation if it exists, else thin adapter against a documented contract; never duplicate Studio authority.

**Contradictions corrected:** A (topology table now consistent — Sprite for demo and production), B (Sprite is the production host), C (combined demo acknowledged as one host boundary), D ("no nested modules" clarified as a Miniapps-only rule), E (Slack is first-class, not "comes after").

**Two clarifications worth confirming before the coding agent proceeds (not blockers):**

- **§14 owner business loop** says *"Role 2b **or** the Studio budget authority checks spend"* and *"Studio produces a concise one-page plan."* Ambiguous whether Gate 1/Gate 2 and budget authority live in Studio's existing approval ceremony (which would require a Studio extension not named in Addendum D) or in the Distance operator UI + Role 2b (Distance-scope). The coding agent can resolve it in P0/P12, but pinning it now avoids a spec mismatch later. My read: keep it in Distance (Role 2b owns the budget cap; Gate 1/Gate 2 are `pending` items in the Needs-you bucket) — that's consistent with the three-bucket model and requires no new Studio authority.
- **Addendum D pins v0.1.3** and runs three concurrent Studio workstreams (Role 2a lane, Role 2b lane, shared platform/networking). The sprint plan named `origin/vision-v2.2 @ 1239434`. The coding agent must verify v0.1.3 resolves to that SHA — or record the divergence and revalidate W0 status against the tag, per §16's sequencing rule. The plan already requires this; calling it out so it isn't skipped.

**No foundational blocker.** The plan is honest about what is deferred to P0 discovery (Role 2a roadmap amendment, dependency map, Fly6PN audit, migration matrix, Studio-managed networking threat model, model Connector availability) and correctly requires those to be resolved before their *dependent phases*, not before the plan itself. The role-2a amendment is a process prerequisite, not an approval blocker.

Ship the prompt.


## Z

plan3.md is 887 lines — reading the remainder (§17 adversarial program through the end) before issuing a verdict:
Read plan3.md in full (all 887 lines, both the architecture body and appendices). **Approval.**

All six structural blockers from my adversarial review are resolved with named mechanisms, not hand-waves:

| Blocker | Where resolved | Verdict |
|---|---|---|
| B1 — Role 2a frozen-conflict | §4: formal `roadmap-amendment-02-distance-role2a.md`, owner approval gate before any implementation, explicitly preserves the §14.4 distinction (miniapp product agent ≠ Studio dispatch) and all existing exclusions (K1–K8, D-fence, no new MCP tools, no second authority). Exit criterion #1 | ✅ |
| B2 — Repo identity / dangling inputs | §3.1 canonical monorepo; §3.2 migration matrix with "no blanket mv before approval"; NSP sequencing rule in §16 (W0 convergence precedes vertical work); `role2a.md` and the UI repo are now named inputs (Appendix B); Addendum D pins Studio baseline to `v0.1.3` with SHA recording | ✅ |
| B3 — Stress test mechanism | §16 P8 "Real Studio lifecycle" phase (intent→plan→approval→register→validate→PR→deploy, "no manual bypass") + §18.2 framework acceptance requiring artifact→operation→behavior→evidence naming | ✅ |
| B4 — Transport vs Sprite hibernation | §10.1 kills the permanent stream ("not the production default"), prescribes durable outbox + authenticated wake via the Sprite HTTPS URL + fresh-process reconnect/drain; §6.3 stateless-per-turn; §10.4 "no long-lived connection solely to prevent sleep"; sleep/cold-start race tests in §17 and §18.1 | ✅ |
| B5 — Two gateways / two approval systems | §10.3.2: networking folds into the existing `fly/`/`SpriteManager`/`ConnectorManager` layer, "no second credential store, no second approval authority"; Slack Bot Connector vs WireGuard Connector explicitly separated (§10.3.4); Studio keeps deploy/credential authority, UI owns only business takeover | ✅ |
| B6 — Missing business-value loop | §14 complete: Gate 1 arms budget cap, hard pause with "no continue-and-notify-later", Gate 2 ship/no-ship, three metrics from ledger evidence (never model-generated), weekly digest, kill/sunset as owner-approved proposals — P12 phase with tests in §17 | ✅ |

The six must-add specs are also in: `distance-agent-runtime/v1` contract with authority classes and fencing tokens (§6.2), the adversarial program with per-test boundary/attacker/refusal/evidence (§17), tenant-scoped authz invariants (§5.3), stateless-on-wake (§6.3), tracker/evidence discipline (§13.3, §21), CI in P1.

Two things plan3.md got *more* right than my review: (1) it correctly treats the `symkat/sprites-fly6pn` helper as a behavioral reference, not a first-party installer — Fly's own Nov 9 changelog calls it experimental — and builds the automatic private-HTTPS fallback so the app contract survives provider failure (§10.2); (2) kill/sunset is a *proposal* requiring owner authorization rather than an automatic action — safer than my original framing.

**Non-blocking residuals** (the implementation plan should carry them, none warrant withholding approval):
- mTLS issuer/rotation identity for Sprite↔Core is required (§10.2) but the issuer isn't named — resolve in P0/P10 by inspection.
- CI provider for the new monorepo is named only as "CI" in P1 — pin it there.
- Scope magnitude: P0–P13 plus a new Studio networking capability is a big lift. The plan's own defenses (amendment gate, migration matrix, fallback provider, dependency-ordered phases) are the mitigations; the coding agent's first deliverable under P0 must be the revalidation of the live Studio branch, the v0.1.3 SHA, and the amendment text — nothing proceeds past P0 without those.

**Approval to proceed** with the coding-agent implementation-planning prompt, with those three P0 obligations stated up front.


## Final review

APPROVED — READY FOR CODING-AGENT HANDOFF

Both reviews independently approve Plan v3. Their findings converge: **all six previously identified structural blockers are resolved with concrete mechanisms. No remaining structural blocker warrants withholding approval.**&#x20;

plan3_review.md



### **Consolidated findings**

The plan now adequately addresses:

1. **Role 2a governance:** formal Studio roadmap amendment and owner-approval gate.
2. **Repository boundaries:** canonical Miniapps structure, migration matrix, and no imports from Studio `internal` packages.
3. **Real Studio stress test:** lifecycle exercised through actual approval, registration, validation, PR, and deployment—not manually bypassed.
4. **Sprite lifecycle:** durable dispatch, wake, reconnect, and recovery without permanent connections.
5. **Authority and networking:** reuse existing Studio infrastructure; no second credential store or approval authority. Slack and WireGuard connectors remain distinct.
6. **Business value:** explicit budget limits, hard pause, owner ship/no-ship decision, ledger-backed metrics, and owner-approved sunset proposals.

### **Non-blocking items to carry into P0**

These are implementation-planning obligations, not reasons to delay handoff:

- Verify the `v0.1.3` tag's full commit SHA against `origin/vision-v2.2 @ 1239434`. Record any divergence and revalidate W0 against the tagged baseline.
- Finalize the Role 2a roadmap amendment and obtain the required owner approval before implementing that scope.
- Resolve budget authority ownership. Recommended interpretation: Role 2b owns the budget cap and authoritative spend evidence; Gate 1 and Gate 2 are human decisions surfaced in Distance's Needs-you workflow. Avoid introducing another Studio authority unnecessarily.
- Name the Sprite↔Core mTLS issuer/rotation mechanism and the monorepo CI provider.

The coding agent's **first deliverable must be P0 revalidation** of the live Studio branch, tagged baseline, roadmap amendment, and dependencies. Dependent implementation phases must not proceed until their gates are satisfied.

### **Final decision**

**APPROVED. Give Plan v3 to the coding agent for implementation planning.**

This approves the handoff and planning work, not unconditional implementation or deployment. Preserve the plan's existing owner-approval gates and phase sequencing.