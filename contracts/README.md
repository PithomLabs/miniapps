# contracts/ — shared public boundary between Role 2a and Role 2b

This directory will hold the versioned, schema-validated contracts both roles build
against ( wire shapes, error vocabularies, and compatibility rules — never
implementation ). Planned contents (authored in their authorized phases):

- `distance-agent-runtime/v1` — run envelopes, the six tool schemas, authority
  classes, timeouts, idempotency keys, fencing tokens, UNKNOWN semantics, audit
  fields, budget envelopes (see `prep/a-11-runtime-contract.md`).
- Core read API surface consumed by the UI + run/callback API consumed by the agent
  (see `prep/a-15-ui-design.md`, `prep/a-09-outbox-design.md`).
- Receipt vocabulary mirrored on `studio-receipt/v1` kinds/modes.

## Versioning and compatibility

- Contract versions are immutable once referenced by a run or receipt.
- Changes ship as new versions with a migration note; additive-only within a version.
- Core validates strictly: unknown fields rejected, unknown versions refused.
- Every version names its producers, consumers, and sunset (if any).

## Hard boundary

Neither role imports the other's implementation internals — cross-role coupling goes
through these contracts only. When role code exists, an import guard enforces it in CI
(same pattern as the existing internal-import and allowlist guards).

## Status

Scaffolding: this README only. No contract files exist yet.
