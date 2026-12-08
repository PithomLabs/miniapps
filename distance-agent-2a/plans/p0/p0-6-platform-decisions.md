# P0-6 — Platform Decisions (PROPOSED)

**Date:** 2026-12-08 (P0 agent-side execution, plan4 GO). Both items are review
residuals; full design/implementation lands in P1 (CI) and P10 (mTLS).

## 1. Monorepo CI provider: GitHub Actions (proposed)

- Studio already runs GitHub Actions (`.github/workflows/ci.yml`, `policy.yml`).
- Proposal: `PithomLabs/miniapps` uses GitHub Actions with its own workflow:
  build + `go vet` + hermetic unit tests + the P0-2 import guard (no `internal`
  imports) + migration-compat checks. No new CI vendor, no shared secrets with
  the Studio repo.
- Owner confirms at P0 exit (or substitutes a provider with equivalent gates).

## 2. Sprite↔Core mTLS issuer: Core-operated ephemeral CA (proposed)

No CA/issuer code exists in Studio today (only Neon client-side TLS verify in
`dbenv/neon.go`), so the issuer is new-but-minimal design, owned by P10:

- **Issuer:** Role 2b Core operates a dedicated, tenant-scoped ephemeral CA
  ("distance-core CA"). Root key lives in Core secret custody (Studio `secrets/`
  pattern), never leaves Core, never enters the Sprite, logs, or evidence.
- **Sprite identity:** at dispatch/bootstrap, the Sprite receives a short-lived
  client certificate (TTL ~24 h, pinned to Sprite identity + run scope) through
  the Studio deployment channel — never long-lived, never reusable across scopes.
- **Server identity:** Core presents a server certificate from the same CA; the
  Sprite verifies against a pinned CA bundle shipped in its immutable artifact.
- **Rotation:** overlapping re-issuance (new cert valid before old expires);
  **revocation:** serial denylist in Core DB checked at the effect boundary;
  all issuance/rotation/revocation events audited (`attest/`-style receipts,
  no key material).
- **Rejected:** public PKI (no private names to certify); SPIRE/new trust
  framework (heavy dependency for one pilot); 6PN-membership-as-identity
  (proves network reachability, not service identity — explicitly insufficient
  per plan3 §10.2).

P10 proves: mutual auth on every call, rotation without loss, revocation enforced,
unknown/expired certs fail closed, and negative tests (wrong identity, replayed
cert, non-member caller). Until then, local Docker uses the same handshake shape
over the Docker network (P2), so provider selection never changes Miniapp code.
