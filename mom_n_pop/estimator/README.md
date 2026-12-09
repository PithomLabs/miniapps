# estimator-pro (v0.1.0 Golden Path reference)

Mom-n-Pop service estimator: deterministic tiered pricing plus
lead, follow-up, contact-import, and approval workflows proving
execution Classes A–D with AI disabled.

Provenance: domain ported from Mom-n-Pop `skills/estimator-engine`
v1.0.0 (Copy-B import; external path frozen as provenance).
Behavior contract: `../spec/`. Full guide:
[`docs/v0.1/golden-path.md`](../../../docs/v0.1/golden-path.md).

## Operate

From the repo root:

```sh
task mompop:build         # standalone build -> /tmp/estimator-pro
task mompop:test          # hermetic suite (-race; DB legs skip)
task mompop:test:db       # persist suite (needs ESTIMATOR_TEST_DATABASE_URL)
task mompop:indep:probe   # independence battery (needs ESTIMATOR_DATABASE_URL)
```

Serve (UI + River workers):

```sh
ESTIMATOR_DATABASE_URL=... ESTIMATOR_OPERATOR_TOKEN=... \
ESTIMATOR_WEBHOOK_TOKEN=... ./estimator-pro serve
```

CLI: `price --request FILE --key KEY`, `show --key KEY`.
All commands: `estimator-pro help`.

## Configure

| Variable | Default | Meaning |
|---|---|---|
| `ESTIMATOR_DATABASE_URL` | (required) | Miniapp-owned Postgres DSN; never logged |
| `ESTIMATOR_RATECARD` | `config/ratecard.json` | Rate card JSON (sample: `config/ratecard.sample.json`) |
| `ESTIMATOR_TENANT` | `local` | Tenant id (CLI identity; UI takes it from login) |
| `ESTIMATOR_ACTOR` | `local-operator` | Audit actor (CLI identity) |
| `ESTIMATOR_ADDR` | `127.0.0.1:8080` | Serve address |
| `ESTIMATOR_OPERATOR_TOKEN` | (serve-required) | UI login token |
| `ESTIMATOR_WEBHOOK_TOKEN` | (serve-required) | Webhook bearer token |
| `ESTIMATOR_TENANTS` | `ESTIMATOR_TENANT` | CSV tenant allowlist (River fencing) |
| `ESTIMATOR_SENDER` | `sim` | Provider name (`sim` default; unknown fails closed) |
| `ESTIMATOR_TLS_CERT/KEY` | (unset = HTTP) | TLS files for HTTPS serve |

## Layout

`lead/` (A) · `followup/` (B) · `contacts/` (C) ·
`approval/` (D) · `pricing/` (domain) · `persist/`
(Miniapp-owned Postgres) · `usecase/` (canonical ops — every
adapter calls these) · `server/` (UI + webhook) · `worker/`
(River) · `migrations` under `persist/` (000001–000004).

## Boundary

This module has zero Studio imports (enforced by
`TestNoStudioImports` + `go list -deps` closure proof). It
builds, migrates, serves, and passes its battery with a clean
environment. See the [boundary explainer](../../../docs/v0.1/boundary.md).
