# Role Ownership Audit — Executive Summary

**Baseline:** `PithomLabs/miniapps` main @ `7f9e8a1` (627 tracked files).
**Date:** 2026-12-09. **Scope:** all 5 PRs ever opened (#1, #2, #4, #5 merged; #3 open; no closed-unmerged or drafts) plus independent classification of the current tree.
**Method:** git-object evidence (`7f9e8a1:path`), GitHub API, `go list` import graphs, symbol sweeps. Canonical checkout was stale + dirty and left untouched.

## Verdict: PASS WITH REMEDIATIONS

**No authority violation exists in merged code.** Every implementation file is Role 2b, Shared Contract, Test Fixture, Example, or Infrastructure, correctly owned:

- All Distance persistence, state machine, runtime contract, projection, seed, fakes, and local-dev code under `distance/` is Role 2b / fixture / contract work. No Role 2a implementation exists anywhere in the repository (no agent loop, model adapter, prompts, or Sprite service), so no 2a code can be misplaced and no 2a→2b leakage is possible yet.
- No UI code exists; no Core-DB access outside audited sites; no provider credentials in `distance/`; the v1 contract imports stdlib only; `distance/` imports nothing outside itself (plus pinned Studio/test deps).
- Example apps (`golden-summarizer`, `mom_n_pop`, `mom-n-pop`, specbuild) are pre-Distance example code with zero agent-runtime symbols; their `third_party/` mirrors are byte-pinned upstream, drift-gated, and contain no role implementation.

**What requires remediation is a placement-directive conflict, not misplaced authority:**

1. `plan3.md` §3.1 — the architecture authority — prescribes `distance/{contracts,agent,core,ui,…}` with Role 2b = `distance/core`. The merged P2/P3 tree follows this layout (modulo two minor sub-allocations noted below). Owner phase GOs and the PR #4 merge accepted it with the paths documented in evidence.
2. The PR #1 scaffolding READMEs (`contracts/README.md`, `distance-agent-2b-ui/README.md`) assert instead that the v1 contract belongs under `contracts/` and Core implementation under `distance-agent-2b-ui/` — directories that still contain only those READMEs.
3. The cited sources do not support elevating (2) over (1): the handbook locks role directory *names* and explicitly defers subdirectory allocation and the planning split; plan4 OQ3 (still open) scopes the sibling-dir question to *planning*, defaulting to consolidated; no recorded owner decision orders implementation relocation.

**Remediation path (no code moves authorized by this audit):** the owner issues one explicit placement ruling; then either (a) amend the two scaffolding READMEs + record an ADR confirming the `distance/` layout (recommended: matches plan3 §3.1, zero code churn, preserves accepted history), or (b) order a history-preserving relocation with the cost and CI consequences spelled out in `remediation-plan.md`. In parallel, add the recommended CI import-guard tests so the boundary is enforced mechanically going forward.

Supporting reports: `pull-request-inventory.md`, `file-ownership-matrix.md`, `boundary-violations.md`, `remediation-plan.md`, `p4-role2b-assessment.md`.
