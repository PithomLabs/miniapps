# P0-4 — Fly6PN Installer Audit

**Date:** 2026-12-08 (P0 agent-side execution, plan4 GO).
**Scope:** `/home/chaschel/Documents/go/sprites-fly6pn-main/` — `install.sh` (755 lines,
fully read) + `README.md` (127 lines, fully read). Line counts drift trivially from
plan3's "756/128" — audit is against actual bytes.

## Confirmed behaviors (behavioral reference value)

- Auth modes `auto|env|file|connector`; token passed to curl via fd (never `ps`-visible).
- Connector discovery via gateway list (Sprites 2 `sprite.internal`, Sprites 1
  `api.sprites.dev`); Fly API connector = Custom API, base exactly `https://api.fly.io`.
- GraphQL ops: org list/id, `wireGuardPeers`, `nearestRegion`, `addWireGuardPeer`
  (**accepts a `network` input — custom-6PN path is mechanically supported**),
  `removeWireGuardPeer`.
- Peer naming `sprite-<name>`, `FLY6PN_REPLACE_PEER` default 0 (safe), fork detection
  via saved `SPRITE_NAME` (refuses to reuse/delete a forked peer's name).
- Config under `chmod 700 $HOME/.fly6pn`, `umask 077`; Address `/120`, DNS `prefix::3`.
- userspace `wireguard-go` + dnsmasq split-DNS as Sprite services; Sprites 1/2 service-API
  compat via `--help` grep (brittle heuristic — needs contract tests, not copying).
- `verify`: ≤30 s handshake wait + ≤30 s org-DNS wait (wake-path latency budget input).
- Uninstall restores DNS (symlink orig saved once / bind unmount), removes peer
  (unless `KEEP_PEER`), deletes home dir last. Order is sane; crash mid-path orphans.

## Findings (each maps to plan3 §10.3.3)

1. **License: NO license file** in the supplied dir (`install.sh` + `README.md` only).
   plan3's "no license grant" concern is **confirmed**. Upstream is
   `github.com/symkat/sprites-fly6pn` (README line 127). **Do not vendor**; implement
   against Fly APIs per plan3 App. C.3 unless upstream license is verified + pinned.
2. **README has broken commands** (plan3 C.2 vindicated): line 58 `curlhttps://…`
   (missing space); line 122 "Uninstall" section shows the `status` command;
   line 50 offers "Allow All Sprites" (must stay off).
3. **Broad route confirmed:** `AllowedIPs = $prefix::/48` (line 406). Network-membership
   reachability only — never a service ACL. Custom network + mTLS + negative tests
   required (P10), else fallback.
4. **Privileges confirmed:** passwordless `sudo`, `/dev/net/tun`, `apt install`
   (wireguard-go, wireguard-tools, jq, curl, dnsutils, dnsmasq-base). Studio must use a
   pinned runtime artifact, never per-wake apt.
5. **DNS mutation confirmed:** symlink re-link (Sprites 2) or bind-mount over
   `/etc/resolv.conf` (Sprites 1). Prefer process-scoped resolution; any system
   mutation needs ownership markers + crash recovery (current single-file orig record
   is insufficient for production).
6. **Peer lifecycle gaps:** ownership exists only as local `peer.env` (filesystem loss
   ⇒ orphan peer); uninstall without credential leaves the peer with a manual hint;
   stale-peer warning is advisory. Studio must persist ownership server-side, never
   auto-`REPLACE_PEER`, and rotate make-before-break.
7. **Token scope/expiry:** README prescribes `fly tokens create wireguard -x30m`
   (30-minute token). Long-lived rotation/refresh through a Connector is **undesigned
   here** — Studio design must define it (P10), with expiry alerting + owner re-grant path.
8. **Network policy is warn-only** (UDP 51820 may be blocked). Studio must preflight-fail
   with a precise owner action instead.
9. **Private key** is same-user-readable (`$HOME/.fly6pn`, umask 077). Studio must isolate
   it in a privileged networking service unreadable by the agent process, and prove it.
10. **Interactive prompts** (`/dev/tty` chooser/confirm) are incompatible with zero-CLI;
    Studio drives everything non-interactively (env-pinned + `YES`-equivalent internally).

## Selection-gate recommendation (§10.2)

Custom-6PN peering is **mechanically available** (network input exists) but **least
privilege, issuer/rotation, DNS safety, and contract-tested service compat are all
unproven**. Recommendation stands: keep the **private-HTTPS wake/callback provider as
the default**; promote Fly6PN only after P10 positive + negative proofs pass. No
Miniapp code may depend on which provider wins.
