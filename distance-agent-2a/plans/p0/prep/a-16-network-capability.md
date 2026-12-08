# A-16 — Studio-managed networking capability design (lane C / P10 input)

**Date:** 2026-12-08. Grounding: `fly.SpriteManager` + `connector.Registry` (read),
P0-4 audit, A-06 revalidation, plan3 §10.3. DRAFT — lane C implements after P0-EXIT + GO.

## Ownership (no parallel control plane)

New code lives as an adapter INSIDE Studio's existing `fly/` integration layer,
orchestrating primitives that already exist: `SpriteManager` (services, exec,
checkpoints, network policy), `connector.Registry` (identity-only connection
resolution), Studio secrets custody, audit receipts, Taskfile lifecycle.
The ONLY new surface is a small WireGuard-peer client + desired-state store:

- `fly/wgpeer`: `CreatePeer{org, network?, name, pubkey, region} → {peerip, endpoint}`,
  `RemovePeer{org, name}`, `PeerExists{org, name}` over the Fly GraphQL mutations the
  installer already proved (`addWireGuardPeer` incl. `network` input, `removeWireGuardPeer`).
- Desired-state rows (Studio DB): `{scope, sprite, peer_name, network, pubkey_fp
  (NOT the private key), status, rotation_of?}` — Studio-side ownership survives
  Sprite filesystem loss (P0-4 finding 6).

## Provider-neutral intent API (plan3 §10.3.1, bound to real seams)

`EnsureConnectivity(src, dst, policy)` → provisions Fly6PN path or records fallback;
`ConnectivityStatus` → desired/observed + handshake age + grant state/expiry +
denied-target probes (no key material); `ReconcileConnectivity` → idempotent
repair-or-report; `RotateConnectivityIdentity` → make-before-break (verify replacement
before retiring; rollback on failure); `RevokeConnectivity` → removes ONLY rows this
scope owns + restores DNS/services it changed; foreign state preserved + reported.

Automatic provider selection: Fly6PN iff (custom-network peering live-probed AND
least-privilege provable AND connector grant present); else private-HTTPS wake/callback
(A-17) with zero Miniapp code delta. Selection is recorded in evidence on every run.

## Red lines (from P0-4, enforced by construction)

Pinned runtime artifact (no per-wake apt); process-scoped DNS preferred, else
ownership-marked transactional resolver edits (never blind `/etc/resolv.conf`
overwrite); private key in a privileged networking service, unreadable by the agent
process (proven by test); no `REPLACE_PEER` auto-delete; peer create/delete only with
Studio-owned rows; 30-min WireGuard token ⇒ rotation/refresh design with expiry
alerts + owner re-grant path; UDP-51820 preflight fails closed with a precise
owner action; bootstrap identity ≠ agent identity (peer-management never on the
model's tool surface; grant removed/restricted post-bootstrap where the platform allows).
