# contracts/ — shared public boundary doctrine between Role 2a and Role 2b

This directory records the contract doctrine both roles build against
(wire shapes, error vocabularies, and compatibility rules — never
implementation).

## Where the contracts actually live (placement ruling, 2026-12-09)

Per the R-0 placement ruling (ADR-0002), the Distance application —
including its shared contracts — is implemented under the canonical
`distance/` tree:

- `distance-agent-runtime/v1` — run envelopes, the six tool schemas,
  authority classes, timeouts, idempotency keys, fencing tokens,
  UNKNOWN semantics, audit fields, budget envelopes — is implemented at
  `distance/core/runtime/v1/` (see `distance-agent-2a/plans/p0/prep/a-11-runtime-contract.md`).
- The Core read API surface (UI) and run/callback API (agent) will be
  defined alongside Core under `distance/` in their authorized phases
  (see `prep/a-15-ui-design.md`, `prep/a-09-outbox-design.md`).
- Receipt vocabulary mirrors `studio-receipt/v1` kinds/modes.

An earlier scaffolding note in this file said no contract files exist
yet and planned them here; that note was superseded by the P3 merge
(PR #4) and the placement ruling. This directory keeps the doctrine;
the code lives where the ruling says.

## Versioning and compatibility

- Contract versions are immutable once referenced by a run or receipt.
- Changes ship as new versions with a migration note; additive-only within a version.
- Core validates strictly: unknown fields rejected, unknown versions refused.
- Every version names its producers, consumers, and sunset (if any).

## Hard boundary

Neither role imports the other's implementation internals — cross-role coupling goes
through versioned contracts only. CI import guards enforce it (same pattern as the
existing internal-import and allowlist guards); see `scripts/ci/role-guard.sh`.
