# G3 — Connector/org inspection evidence (read-only)

**Date:** 2026-12-08. Method: `fly` CLI (authenticated) + `fly sprites api` GETs +
one Slack `auth.test` POST via token file. No creates, grants, config changes, or
credential exposure. Token values never displayed, logged, or stored.

## Verified facts

| Item | Value | Source |
|---|---|---|
| Fly identity | verified login (address redacted) | `fly auth whoami` |
| Orgs | `personal` + one SHARED org (slug redacted) | `fly orgs list` |
| Sprites (personal org) | `hello`, `miniapps` — both `cold`, backend `sprites_1`, URL auth `sprite` | `fly sprites api -o personal /v1/sprites` |
| Sprites (shared org) | none (empty) | `fly sprites list` against shared org |
| Region catalog | available (`jnb/sin/syd/nrt/ams/…`) | `fly platform regions` |
| Slack workspace | verified via `auth.test` (workspace ID redacted) | `auth.test` via `slack-token` file |
| Slack bot | `miniapps` (`U0CP949MGC8`, `B0CMZBL3VEK`) | same; `ok:true` |
| Slack token files | `slack-token` live (60 B, 0600); `slack-bot.token` EMPTY (0 B) | `ls -la` (names/sizes only) |

## Unavailable via read-only CLI → explicit owner TODO (OWNBLOCK-G3b)

Connector inventory (Slack Bot connector ID/scopes/allowlist; model-connector
availability + model IDs; WireGuard connector state) is **not listable** from outside:
`/v1/gateway/list` → `Not Found`, `/v1/connectors` → HTML error. No further probing
(fishing refused). Owner reads these in the dashboard per the A-26 click-paths
(`p0-owner-gates.md` G3) and pastes identities/scopes (never tokens). P5/P6/P10 live
legs stay blocked on OWNBLOCK-G3b; all design/implementation proceeds on the
parameterized contracts (A-11/A-14/A-17).

## Region decision

The Distance topology region is NOT decided here — A-17 stays parameterized; P9
selects with owner confirmation (no deployment authorized in any case).
