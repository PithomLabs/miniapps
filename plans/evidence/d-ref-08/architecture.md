# Reference Miniapp POC — Architecture (D-REF-08)

One Web UI, one Sprite-side agent (local sidecar in the POC),
one service-request domain, one working API v3 example per
class (A/B/C/D), one reproducible local demo.

## Runtime topology (`task demo:up`)

```
browser ──session+CSRF──▶ UI :8181 ──service bearer──▶ Core :8182 ──▶ PG18 (Docker, disposable)
 stdlib page/SSE/relay     (DB-free relay)              (demo host: sdk.App + workers)
      ▲                         │                              │  ▲
      └──── SSE projection ──────┘                              │  │ River default queue
        (durable messages,                                 notify-stub :18099 │  (Job/Batch dispatch)
         Last-Event-ID)                                  (/send + /status)  │
                                                                                │ River flows/resumes/sweeps
                                                                                │ (fenced runner, K6 claims)
Agent (P5 binary, scripted model) ◀── sidecar wake ── dispatch (Core-owned)
        │ speaks Core HTTP (agent API)
        └── scripted reply → durable message → SSE
```

Ports: UI 8181, Core 8182, notify-stub 18099 (env-overridable).
Zero cloud credentials: PG18 is a pinned-digest Docker
container, providers are fakes, the model is a script.

## Request paths

| Path | Flow |
|---|---|
| A · Query/Command | UI → `request.create` (tx persists row + `Start`s ack Job) → `request.get` readback |
| B · Job + Effect | River `default` → ack Job → notify Effect (fx, K6-fenced) → stub POST; redelivery reconciles via `/status` |
| C · Batch | `request.import-samples` → Batch imports 3 records via tracked `sdk.Tx` |
| D · Flow | `request.approval` start → Flow `Wait`s on `approval` signal → UI Approve/Reject → `BindSignal` → resume → outcome verbatim |
| Conversation | UI send → Core conversation → dispatch → sidecar wakes agent → scripted reply → durable message → SSE |
| Wake (hosted) | OWNER ACTION — Sprite listener + bindings undeployed; sidecar is the local stand-in |

## Durability and execution rules (proven, not aspirational)

- Workers run for the PROCESS lifetime (boot ctx bounds
  construction only — D-REF-07 regression test pins this).
- River insert-validation requires worker registration on
  insert clients (plain client registers flow + stub workers).
-Resume redelivery proven via public `JobRetry`; continuations
  are tx-scoped (Command → async).
- Held effects SNOOZE (30s, no attempt burn) until the
  provider answers — a refused provider is silent
  non-progress by fx design (F-UPSTREAM-2), so `demo:up`
  gates the stub healthy at boot.
- SSE is a projection over durable Core state (cursor
  `(created_at,id)+(updated_at,id)`); no second journal.
- Class D is deterministic service-request logic; the Agent
  keeps the P5 protocol (no second orchestrator).

## Responsibility map

| Area | Owner | Files |
|---|---|---|
| Demo app (Role 2b) | Core | `distance/core/demo/` (doc/ops/store/host/caps/batch/flow) |
| UI API + page/SSE/relay (UI/Edge) | UI | `distance/core/uiapi/`, `distance/ui/` |
| Wake + mount + serve roles | Core | `distance/local/` (wake, dispatch, demo_mount) |
| Schema + seed | Core | `distance/db/`, migration `000019_service_requests` |
| Demo lifecycle | Local dev infra | `Taskfile.demo.yml`, `scripts/demo/` |
| v1 contract | FROZEN (untouched) | `distance/core/runtime/v1/` — byte-identical to base |
| P5 agent protocol | Agent (P5) | consumed, never reimplemented |

## Non-claims (explicit)

- No hosted proof: Fly/Sprite/live-model legs are OWNER
  ACTION (`demo:fly` refuses; no provision, no spend).
- No live providers: notify is a stub; calendar/P5/P6/P10
  seams are fake-only.
- No production readiness: fence TTL (10s), sweep cadence
  (10s), and periodic leadership are demo-sized; crash
  recovery beyond adopt needs a dedicated production
  sweeper (residual, D-REF-06).
- Upstream findings reported, not fixed here: F-UPSTREAM-1
  (translator `PureCalls` multi-segment paths), F-UPSTREAM-2
  (Held-snooze silence on refused providers).
