# FLY ownership table (AGENTS.md §13)

Applies to all WP1–WP4 code changes. Per-WP cards restate
their rows; this is the governing map.

| Work item / behavior | Owner | Destination path | Shared contract/API | Prohibited dependencies | Acceptance tests |
|---|---|---|---|---|---|
| UI `/_agent` reverse proxy (allowlisted P5 paths) | UI/Edge | `distance/ui/` | P5 Agent HTTP API (unchanged wire) | Core private pkgs; DB access; bootstrap token possession | D-FLY-01 proxy battery |
| UI bind configurability | UI/Edge | `distance/ui/` + `distance/local/cmd/serve` | none | none new | D-FLY-01 bind tests |
| Agent remote-HTTPS client mode | Role 2a | `distance/agent/client/` | P5 Agent HTTP API (unchanged wire) | Core private pkgs; DB; `InsecureSkipVerify` | D-FLY-01 client battery |
| `RemoteSprite` waker | Role 2b | `distance/core/wake/` | `worker.Waker` seam; Sprite wake HTTP (new edge API) | Role 2a private pkgs; agent binary execution | D-FLY-01 waker battery |
| Sprite wake listener binary | Role 2a (launcher infra) | `distance/agent/cmd/sprite-wake/` (to confirm vs role-guard) | Tasks API (platform); agent CLI (existing) | Core private pkgs; DB; business authority; shell/templating of commands | D-FLY-02 listener battery |
| Dockerfile/entrypoint/fly.toml | Infrastructure | repo root `fly/` area (to confirm) | none | secrets in image | D-FLY-03 build + boot tests |
| `fly:*` scripts + Taskfile | Infrastructure | `scripts/fly/`, `Taskfile.fly.yml` | flyctl/sprite CLIs | secret echo; ad-hoc owner shell | D-FLY-04 task tests |
| Serve supervisor env separation | Infrastructure | `distance/local/cmd/serve` | none | passing DSN/bootstrap to UI child | D-FLY-03 env tests |

Rationale notes:

- The wake listener launches/supervises the Role 2a runtime
  on its deployment host; it holds no business state,
  performs no authorization, and makes no model/tool
  decisions. It passes the agent's own bootstrap credential
  to the agent child (same trust domain as the agent
  process). Classified Role 2a launcher infrastructure,
  adjacent to `distance/agent/cmd/agent`.
- The UI proxy relays opaque bytes for allowlisted paths; it
  never interprets agent payloads, never holds the bootstrap
  token, and never touches the DB. UI/Edge per §9.
- `RemoteSprite` is Core-owned dispatch transport (like
  `Sidecar`): it wakes; it never executes agent logic.
- No v1 contract change; no new shared package; no Studio,
  P4-authority, P5-semantics, or A/B/C/D business change.
