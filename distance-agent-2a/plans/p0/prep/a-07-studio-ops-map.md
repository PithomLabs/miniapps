# A-07 — Studio lifecycle operation map (P8 de-risking)

**Date:** 2026-12-08. Sources: `cmd/studio/app.go` + `appcontract.go` (read),
`envelope/{intent,plan_contract,receipt}.go` (read), `pr/` listing, `provision.go` (read).
**Reconciliation 2026-12-08 post-G7:** map valid as a v0.1.3 snapshot; G7
made zero API/behavior changes (full Studio suite green on the rename),
so mapped operations stand. P8 re-verifies each op live against Studio
`main` at execution regardless — no pre-refresh needed.

## plan3-P8 steps → REAL Studio operations (all exist at v0.1.3)

| P8 step | Studio operation | Contract / notes |
|---|---|---|
| intent | `studio app new` (declare from intent) | `envelope.IntentContract` freeze/hash; bounds 200 B title / 32 KiB narrative |
| plan | `studio app generate` (headless) | `envelope.PlanContract` freeze/hash; 64 KiB markdown; sorted classes/capabilities; `budgetAsk` |
| approval | `studio app review` (card) → `studio app approve` | human gate exits 0 with `requires_human` data; agents key off `state`/`next_action` (frozen strings, additive-only) |
| register | MCP tool `codeRegister` → `Server.RegisterCode` (`server/register.go:37`, returns `mcp.CodeReceipt` + audit event) | verified by name/signature read; P8 passes a `CodeSubmission` and files the receipt |
| validate | `studio app validate` (deterministic admission) + `preflight` | admit/ v3 rules; `test` verb produces dry-run/test evidence |
| PR | `pr/` package (`gh.go`, `git.go`, `pr.go`, `store.go`, `verify.go`) | real PR machinery exists; P8 binds the exact verb sequence |
| deploy | `studio app deploy-request` (trusted broker, post-authorization) | NOT a direct deploy — owner authorization enforced (D4) |
| observe | `status` / `runs` / `logs` / `stop` / `rollback` | evidence summary, history, kill switch, release re-point |

Machine envelope (`appcontract.go`): `{state, miniapp, spec_version, spec_digest,
validation, test, deployment, requires_human, next_action, error?}` — every P8
requirement-G claim (artifact→operation→behavior→evidence) keys off these fields.

## Gaps found (proposals, not implementations)

1. **Plan classes A/B only** (`plan_contract.go:55-59` MVP bound). Distance needs A–D
   through Studio. P8-driving proposal for the Studio lanes: extend the class bound
   (with per-class admission rules) as additive lane work; until then P8 runs A/B
   fully and C/D through the same verbs with the bound documented as the explicit
   residual. No bypass, no fork.
2. ~~Registration store unverified~~ CLOSED: `codeRegister` / `RegisterCode` + receipt
   (see table). Remaining: P8 files one live receipt as the leg's evidence.

## Tenant/operator provisioning (adjacent, exists)

`studio provision --tenant --binding --framework-credential --login-token-file
--operators-file …` — idempotent operator + app-role + operators-file provisioning
with rotation. P2/P11 reuse it; no new provisioning path.
