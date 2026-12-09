# A-02 — Example-import audit (sharpens P0-3 rows 1–3)

**Date:** 2026-12-08. Method: `grep` over `miniapps/{mom_n_pop,mom-n-pop,golden-summarizer}/**/*.go`
(excluding `third_party/`), Studio @ v0.1.3.
**Reconciliation 2026-12-08 post-G7:** audit valid as a v0.1.3 snapshot.
Identities below read `miniapp-kernel`/`miniapp-t1`; current paths are
`miniapp-studio/kernel` and `miniapp-studio/t1` (G7, Studio PR #12).
G5 scope (four tags + root pseudo-pin) executed at v0.1.3, then
superseded: pin kernel/t1/runtime @ v0.1.4, sdk @ v0.1.3 (see P0-2).
The relative-replace finding stands (targets unchanged by G7); the
absolute-replace instance is gone from current Studio `main`.

## Exact Studio import surface per example area

**Kernel** (`github.com/PithomLabs/miniapp-kernel`, unpublished — G5):
`minirun` (19 files), `authz` (13), `idempotency` (7). Used by mom_n_pop lane/estimator.

**T1** (`github.com/PithomLabs/miniapp-t1`, unpublished — G5): `evidence` (16),
`identity` (15), `durable` (14), `approvals` (13), `evalkit` (8), `providerkit` (7),
`river` (6), `webauth` (5), `httpbound` (5).

**Root module + nested runtime/sdk** (need root pseudo-pin + `runtime/` + `sdk/` tags — G5
scope extended, see delta below): `runtime/execa` (4), `runtime/execb` (2),
`runtime/fx` (2), `runtime/migrate` (2), `runtime/ingress` (1), `sdk/policy` (2),
`genbuild` (1), `geninput` (1), `spec` (1). Concentrated in lane/specbuild tooling.

**Replaces that must die on migration:**
- lane: `miniapp-studio => /home/chaschel/Documents/go/miniapp-studio` (absolute —最严重)
- estimator: `miniapp-t1 => ../../../t1`, `miniapp-kernel => ../../../kernel` (relative, breaks on move)
- host: parent `example.local/mom-n-pop => ../` + kernel/runtime/sdk/t1/studio `../../../…` (5 relative)
- mom-n-pop + golden roots: `…/sdk => ./third_party/sdk` (shadow forks — A-03)

## G5 delta (amends P0-2/G5 text)

G5 must cover **four** tags, not three: `kernel/v0.1.3`, `t1/v0.1.3`, `sdk/v0.1.3`,
**`runtime/v0.1.3`** (all from `e3710849`), **plus** a root-module pseudo-version pin
(`v0.0.0-<ts>-e3710849…`, resolvable via proxy since origin has the commit) for the
`genbuild`/`geninput`/`spec` imports. The `p0-2` and gate files are amended accordingly.
No example imports Studio `internal/` — boundary holds.
