# Mom n Pop — v3 Class A slice

Reference Miniapp for the Miniapp Studio v2.2 framework
([roadmap amendment](../../plans/vision/roadmap-amendment-01.md),
step 3, tracker V2P3-01A): the estimator's synchronous
surface as conformant API v3 Class A operations.

Operations:

- `estimate.create` (Command): validate + draft an
  estimate. LogicalKey `estimate:<id>`.
- `estimate.get` (Query, keyed): fetch one draft.
- `lead.search` (Query, Unkeyed): filter leads.

Class A is database-only: no `Uses`, no versions, no
provider access. The query paths read seeded demo
data; production wires the Miniapp-owned Neon
database at the marked seam. Class B (follow-up
jobs), C (batch imports), and D (approval flows)
arrive as their framework gates (V2P3-01, SG-1,
OD-1/OD-2) clear — not before.

Provenance: the pre-v3 estimator reference remains
at `miniapps/mom_n_pop/` (old-arch, untouched). This
tree is the v3 demonstration; the SDK copy under
`third_party/` must stay byte-identical to `sdk/`
(drift-tested).

Validate: `go build ./... && go test ./...` here;
full Studio loop in `server/momnpop_test.go`.
