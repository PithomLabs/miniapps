# A-08 — studio-ui pattern extraction (P7 reuse list)

**Date:** 2026-12-08. Sources: `miniapp-studio-ui/internal/ui/{server,reader}.go`
(heads read). Reference only — `internal/` is never imported (P0-2 boundary).

## Reuse (patterns, not code)

1. **Three-bucket page model**: `PageData{NeedsYou, Running, Done}` + `RenderedAt` —
   Distance's Needs-you / Running-quietly / Done-today maps 1:1 (A-15).
2. **Reader abstraction**: all page data flows through one `Reader` interface; Distance's
   Reader is implemented over Core's **read API** (never direct table reads — the
   §3.4/§11.2 correction to studio-ui, which reads Studio Postgres directly).
3. **No-write-privileges UI**: server holds zero write creds; the single mutating route
   relays over HTTP to the authority (studio-ui → intake endpoint; Distance → Core API).
4. **Per-render CSRF echo + fresh idempotency key** (`ComposerView`); operator/session
   token never enters the page; strict cookies; honest 401 (bad session) vs 503
   (DB outage) mapping — outage must never masquerade as missing session.
5. **Server-side session/tenant**: `Session{TenantID}` from `session_lookup`, never from
   the browser; loopback implicit login from a 0600 token file (zero transcription).
6. **Bounded HTTP client** (10 s timeout) for the relay; injectable `now()` for tests.

## Deliberately NOT reused

- Direct Postgres reads (Distance UI reads Core's API — demo and prod alike).
- Studio-specific rows (`ApprovalRow`, `IntentRow`, …) — Distance defines
  `ConversationRow`, `AgentActivityRow`, `ReceiptRow` over its own domain (A-12/A-15).
- Any session/token minting (owner-provisioned; F1 stays out of the Miniapp).

## P7 work left (design in A-15, execution gated)

Route map, template set, Core read-API surface, takeover/hand-back POST contracts,
Slack-source display, outage/UNKNOWN/retry states — all follow the six patterns above.
