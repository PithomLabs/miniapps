# Prompt9 F2 — Neon branch lineage verifier (D-FLY-09)

Base: `bc28f20` (reviewed head). Fix: uncommitted at drafting;
see commit record in `gates-prompt9-v1.log` header.
Date: 2026-12-10.

## Finding

Prompt8 claimed Neon branch lineage ("synthetic-only") on the
basis of a content probe (PG18 + empty-or-recorded-ours). A
content check cannot prove ancestry: it says what the branch
holds today, not where it came from.

## Fix

New `scripts/fly/neon-lineage.sh` (owner-side, read-only, host
only — never receives credentials), wired as a gating step in
`scripts/fly/owner-bind.sh` BEFORE any secret is generated or
imported. It proves, from live Neon API metadata:

1. The DSN host maps to exactly one endpoint (exact hostname
   match across all project endpoints — not a suffix check).
2. That endpoint belongs to exactly one branch in one project.
3. The branch's `parent_id` chain walks gap-free to a root
   (cycle detection, max-depth bound, every hop fetched live).
4. The root is an explicitly designated empty/synthetic-only
   source: first bind prints the authoritative chain and the
   owner attests the EXACT root branch ID (typed, on a TTY);
   the attestation is recorded against immutable project + root
   IDs in gitignored `.fly/lineage.json`; later binds enforce
   an exact live-chain match (ancestry drift refuses).

Attestation semantics (binding): the owner confirms the exact
root branch ID is an approved empty/synthetic-only source and
has NEVER contained production-derived data — not merely that
it appears empty today. Parent metadata proves the branch
relationship; only the owner can attest what the root contained.

Fail-closed throughout: no TTY, no Neon auth, no endpoint
match, ambiguous match, ancestry gap, cycle, unattested root,
or chain drift all refuse with exit 2 before secrets move.

## Regression tests

`TestFlyLineageMatrix` (`scripts/fly_test.go`, stub-`neon`
harness, 12 scenarios): approved-source pass, unattested-root
refuse, drift refuse, cycle refuse, gap refuse, foreign-host
refuse, ambiguous-endpoint refuse, auth-absent refuse, API-dead
refuse, direct/read_write type enforcement, pooler refuse,
empty-project-list refuse. All pass; `go test ./scripts/`
fully green (see gates log).

Red basis: the old flow provably accepted every one of the
refuse scenarios (foreign host passed the old suffix check;
ancestry was never walked — the d-fly-08 rows show accepted
lineage claims with unwalked ancestry).

## Live verification (read-only, 2026-12-10)

Ran `neon-lineage.sh <bound-host>` against the live bound
branch (IDs redacted in committed evidence; full IDs print at
the owner terminal during attestation):

- Host → exactly one endpoint: MATCH (`read_write`, direct).
- Endpoint → branch → project: EXACT, single.
- Chain: depth 1 — the bound branch IS the root (no parent).
- Root: name `production` (Neon default initial-branch name),
  created 2026-12-10T03:26:08Z.
- Project: single branch total; project created
  2026-12-10T03:26:08Z (same second — fresh project today),
  region `aws-us-east-1` (co-located with Machine `iad`).
- Bind record: branch empty + PG18 at bind 03:43Z (~17 min
  after creation).
- Script exit 2 at the attestation gate (no TTY in agent
  session — correct fail-closed); no state written
  (no `.fly/lineage.json` created).

Transcript (redacted): `lineage-live-v1.log`.

## Status

Mechanism PROVEN live; owner attestation PENDING. The owner
must type the exact root ID at their terminal (next
`fly:owner-bind`, or a direct attestation run) to complete
the lineage record. Until then the gate correctly refuses.

## Non-claims

- No new Neon branch, project, or credential was created by
  this work (all live calls were read-only GETs).
- The d-fly-08 "no new project" line is superseded — see
  `supersede-lineage-claim.md`.
