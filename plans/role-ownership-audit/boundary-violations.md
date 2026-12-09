# Role Ownership Audit — Boundary Violations

**Baseline:** `7f9e8a1`. Severity scale: Critical (authority broken) / High (structural, must rule) / Medium / Low / Info.

## Confirmed findings

### V-01 — `contracts/README.md` is stale and asserts an unexecuted placement (High)

The README (PR #1 scaffolding) states the v1 contract "will" live under `contracts/` and that "no contract files exist yet." Both are false since PR #4 merged `distance-agent-runtime/v1` at `distance/core/runtime/v1/` (6 files, strict-validated, golden-tested). The contract itself is responsibility-clean (stdlib-only imports, proven). This is a documentation/truth defect that will mislead every future placement decision, not a code violation. Remediation R-1.

### V-02 — `distance-agent-2b-ui/README.md` claims implementation ownership the tree contradicts (High)

The README claims Role 2b implementation belongs in that directory, which holds only the README, while 62 files of accepted Role 2b implementation live under `distance/` per `plan3.md` §3.1 (the architecture authority: `distance/{contracts,agent,core,…}`, Role 2b = `distance/core`). The cited support for the README's claim does not establish it: the handbook locks directory *names* and defers allocation; plan4 OQ3 (still open) scopes the sibling question to *planning*, defaulting to consolidated. Owner ruling required (R-0); either amend the README or order relocation (R-1/R-4).

### V-03 — v1 location vs plan3 §3.1 sketch: `distance/core/runtime/v1/` instead of `distance/contracts/` (Low)

Even under the governing plan3 layout, the contract sits one level deeper than sketched. Responsibility is unaffected (pure contract, no authority). Fold into the R-0 ruling; if `distance/` is confirmed, either accept the sub-path with a one-line ADR note or move it within `distance/` (cheap, history-preserving).

### V-04 — `distance/db/` persistence vs plan3 `distance/core/` sketch (Info, accepted deviation)

P3 deliberately placed stores/machine/projector/seed under `distance/db/` per an explicit owner boundary decision ("stores at `db/store`, Core imports in P4"), documented in the accepted P3 report. Not a violation; recorded so the placement ruling covers it explicitly.

### V-05 — `fakes/model` imported by dev `serve` binary, not only tests (Info)

`distance/local/cmd/serve/main.go` wires the scripted model fake for a startup selfcheck (canned "ready" turn). Deterministic, authority-free, dev-only — consistent with the fixtures' purpose, but rule.md's "test fixtures only" wording is narrower than this use. Recommend the P4 CI guard pin the precise rule: fakes importable only by `*_test.go` + `distance/local/**` dev tooling (R-2).

## Explicitly checked and clean (negative results with evidence)

- N-01: No Role 2a implementation exists anywhere (zero agent-loop/model/prompt/Sprite symbols outside one prose planning doc); misplaced-2a and 2a→2b leakage are impossible, not merely absent.
- N-02: No UI code exists; nothing bypasses a Core read API (none needed yet).
- N-03: No cross-role imports: `distance/` imports only itself (+ pinned Studio/test deps); role/contract dirs contain zero `.go` files; examples are isolated modules with no `distance/` coupling in either direction.
- N-04: No credential exposure: zero provider-credential symbols in `distance/`; all 5 `pgxpool.New` sites are dsn-guard-audited; secret scan green in CI.
- N-05: No second authority: v1 carries no execution surface (6-tool closed set asserted); projector is read-only both directions (import-graph + lie-overwrite tests); machine transitions are Core-serialized.
- N-06: River usage in `distance/` is P2's migrate + smoke surface only; mom-tree River usage is each example's own.
- N-07: `slack`/`calendar` fakes have zero importers outside their own tests — dormant fixtures awaiting P4 wiring, not hidden authority.
