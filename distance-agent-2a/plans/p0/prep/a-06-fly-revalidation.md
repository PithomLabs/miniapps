# A-06 — Fly platform revalidation vs plan3 Appendix A

**Date:** 2026-12-08. Sources inspected (all 200 OK, non-empty):
`https://docs.fly.io/sprites/working-with-sprites`,
`https://docs.fly.io/networking/custom-private-networks`,
`https://fly.io/connectors/`.

## Sprites lifecycle — CONFIRMED (matches App. A)

- Filesystem persists (files, packages, repos); **RAM/processes do not**; network config persists.
- Warm wake ~100–500 ms; cold start 1–2 s; a request to the Sprite URL wakes it automatically.
- **Services auto-restart on wake and survive hibernation** (`sprite-env services create`);
  TTY/`exec`/console processes stop on sleep — never host the agent loop there.
- "Active Services with open connections" counts as activity (stays awake) — supports
  plan3 §10.4's ban on stay-awake-by-connection as anything but explicit demo config.
- Checkpoints capture the filesystem only (processes excluded); restore replaces the FS.

## Custom 6PN — CONFIRMED + two new cross-network primitives

- App joins a custom 6PN **only at creation** (`fly apps create --network` / Machines API
  `network` field); existing apps can never move; separate 6PNs never communicate
  unless explicitly configured; network names unique per org, IDs never reused.
- **Flycast**: a private-IPv6 cross-network exposure with `--network` = originating
  network — candidate for the plan3 §10.2 UI→Core route (Core stays off the public net).
- **`fly-replay` header**: Fly Proxy forwards to an app/Machine on a custom 6PN without
  public exposure — second candidate for UI→Core. P10 selects between them by probe.
- **No Sprite-custom-6PN statement found** in the fetched docs — Sprite peering onto a
  custom network remains evidenced ONLY by the installer's `network` GraphQL input
  (P0-4). P10 live probe is still the decider. Hypothesis, not fact.

## Connectors — CONFIRMED (grant model + new options)

- Gateway pattern `https://api.sprites.dev/v1/gateway/<name>/…`; credentials injected
  per request, never land in the Sprite; **default-deny**, grants by label or name-prefix;
  **path allow/block patterns** per connector; OAuth refresh handled; self-discovery list call.
- **OpenRouter connector exists** (OpenAI-compatible endpoint, model-by-name routing,
  usage tally). plan3 §9 names OpenAI/Anthropic — OpenRouter is now a recorded
  hypothesis for G3/model selection, NOT a decision. G3 verification decides.
- Slack connectors go through the normal OAuth authorize-and-grant flow (A-26).

## Deltas vs plan3 snapshot

1. `api.slack.com` auth docs moved to `docs.slack.dev` (redirects work; use canonical).
2. Flycast/`fly-replay` give P10 two concrete UI→Core mechanisms (plan3 said "Flycast
   route or authenticated relay" — both now named with doc grounding).
3. OpenRouter connector is a live model-path hypothesis for §9.
4. No doc found contradicting any App. A claim; Sprite↔custom-6PN stays unproven-by-docs.
