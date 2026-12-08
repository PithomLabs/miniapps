## prompt

read architecture.md very carefully, how do you envision its authorization and declarative policy models fold to Miniapp Studio design and architecture following Fly Sprites architecture

## answer


Read all 1,294 lines carefully. First, what the attachment actually is: a DeepWiki Q&A transcript on `jhermesn/doorman` — a Fly Sprites system where an LLM agent reproduces GitHub bug reports on locked-down worker Sprites — with later Q&As generalizing the pattern into a "Custodian Kernel" (policy/evidence kernel + credential broker). It's third-party reference material: useful architecture, and I treat its claims as reported evidence, not verified code (the transcript itself notes its conclusions assume platform properties it couldn't test). With that caveat, here is how its two models fold into Miniapp Studio.

## The two models, distilled

**Authorization model:** authority is *derived from identity and placement, never claimed by the agent*. Tokens are scoped by Sprite name prefix (`doorman-w-*`, refused in code at `workers.ts:73-80`); provider keys live only in the Fly gateway and workers get 403; connector policies allowlist exact endpoint paths and block sensitive ones; the gate is context-minimal (sees the command, never the report) and probabilistic-but-never-authoritative ("Jev is a classifier, not an access control"); every decision leaves a recorded step; the residual risk — the home Sprite can rewrite worker policy — is documented as the blast radius of the controller.

**Declarative policy model:** three JSON files per worker (`network.json` deny-all-with-allowlist egress, `privileges.json` minimal/noNewPrivileges, resources caps), applied via the Sprites policy API *before* any untrusted code runs, then frozen into a golden checkpoint restored before every job. Policy is infrastructure — the model cannot argue with DNS — and each layer was empirically probed on a real Sprite with results published.

The Custodian Q&As then generalize this into five invariants: propose/dispose separation, authority derived never claimed, credentials brokered not held, decisions context-minimal and fail-closed, every decision leaves tamper-evident evidence.

## Fold 1 — Authorization model → Studio T0

The striking thing is how much Studio already *is* the generalized form: Doorman's home/worker split and Custodian's kernel/guard/ledger map onto T0, the capability-grant broker, and the SOS audit log almost line for line. The fold is less "adopt new mechanisms" and more "confirm four disciplines and import two hardenings":

| Doorman mechanism | Studio home | What folds |
|---|---|---|
| Prefix-scoped tokens, code-level name guard | `grants/` + `broker/` capability grants | Adopt the *naming discipline*: every validation Sprite is `studio-v-<snapshot-digest>`, and the prefix guard is enforced in code as a security invariant, exactly as Doorman treats it |
| Keys in gateway, workers 403, placeholder SDK keys | `secrets/` custody + Studio-owned provider adapters (v2.2 §13.4) | Already canonical in Studio; what transfers is the *empirical proof pattern* — Doorman's `platform.md` is what Studio's O2 honesty matrix should produce: probe transcripts showing 403s and DNS failures, not prose claims |
| Custodian: agent proposes, kernel disposes | Studio MCP boundary | Confirms the seam choice: for a user-owned harness the seam is the MCP contract — one decision engine, many agent hosts, no proprietary adapters (v2.2 §2.1 is Custodian's "provider-neutral kernel" already) |
| Gate sees the command, never the report | plan §7 gate helper | Adopt explicitly: the gate chain (identity → scope → approval → budget → idempotency → txn+audit) decides on typed request fields and stored digests, never on agent prose or document content |
| Receipt per decision, hash-chained ledger | `audit_log` | Import: chain each audit entry to the previous entry's hash. Studio's evidence is already digest-bound to immutable snapshots (stronger than Doorman's step records), but the audit stream itself should be tamper-evident, not just appended |
| Home token can rewrite worker policy (documented gap) | T0 protected operations | Import as a hardening requirement: Sprite policy-management routes (`POST /v1/sprites/{name}/policy/*`) become T0-gated protected operations inside Studio Core; validation Sprites hold *no* token that can reach them |

One critical **inversion**, not a fold: Doorman's Jev gate is probabilistic (allow ≥ 0.6) and its degraded mode is fail-open ("Gate: off"). Studio must not adopt either. A classifier probability is never PASS (honest-evidence rule, v2.2 §10.2.15), and an unavailable validator is UNPROVEN, never skipped — Studio is fail-closed by invariant §10.2.6. Doorman's own known-gaps section is the argument for this: it shows exactly what Studio refuses to inherit.

## Fold 2 — Declarative policy → compiled, digest-bound sandbox policies

This is the most concrete transfer. Doorman hand-writes one worker policy; Studio should *compile* one per validation run:

- **Policy as a projection of the approved plan.** The capability envelope (declared dependencies, providers, data classes, budget) compiles to the three Doorman planes — network egress allowlist, privileges profile, resource caps — as JSON, applied to `studio-v-<digest>` before the snapshot is mounted. The policy JSON's own digest is recorded in the validation evidence alongside the snapshot digest and validator versions. That satisfies Custodian's "version your policy rules and pin them in the receipt": any later question "under which rules was this validated?" is replayable from SOS.
- **Go-specific egress, already answered in the attachment (Q2/Q4):** `proxy.golang.org`, `sum.golang.org`, `storage.googleapis.com` rather than `GOPROXY=direct`, keeping `go.sum` checksum verification intact; plus the ordering caveat that the toolchain install must precede policy application (or `go.dev`/`dl.google.com` must be allowlisted at bootstrap time). This lands directly in V2P2-05's placement work.
- **Ordering invariant as a placement rule.** Doorman applies policy → clones → snapshots golden. Studio's per-run sequence becomes: create Sprite → apply compiled policy → restore golden checkpoint → materialize the immutable snapshot → run validators → record verdicts. Checkpoint-restore-per-run gives Studio the same implant-non-survival property Doorman relies on, and the checkpoint comment binds the environment to the snapshot digest.
- **Two policy planes, named.** Doorman's endpoint-allowlist lesson ("paths not methods — readable implies writable, so the client layer adds the write restriction") generalizes: infrastructure policy is the coarse backstop; semantic restrictions live in the typed adapter. For Studio that means GitHub branch protection + Studio-never-merges carry the merge authority (a policy file that merely scopes endpoints never could), while the Fly connector policy scopes the endpoints beneath it.

## Fold 3 — The Fly Sprites placement translation

Mapping Doorman's roles onto Studio's planes:

- **Doorman home → Studio Core, but never co-located with the agent.** In the MVP the coding agent runs on the user's laptop and has *no Sprite presence at all* — the agent plane is local; Sprites enter only for untrusted validation (Phase 2 per the O2 matrix) and the Studio process holds the only Sprite-management token, prefix-scoped to `studio-v-*`, stored 0600, never in agent context (v2.2 §10.2.2 already mandates this; Doorman proves the shape).
- **Doorman workers → `studio-v-*` validation Sprites:** credential-free, egress-allowlisted by compiled policy, minimal privileges, checkpointed. Doorman's "jobs share one worker, serialized by flock + checkpoint restore" pattern is usable at Studio's volumes, with the restore giving per-run cleanliness.
- **Doorman home's blast radius → hosted Studio (Phase 7).** When Studio ever runs as a hosted binary, it becomes a genuine "home Sprite" — and Doorman's documented gap becomes Studio's design constraint: policy-modification power, leases/fencing, and Sprite lifecycle routes must all be T0-protected operations, because whatever holds them can weaken the sandbox. v2.2 already gates hosted mode behind lease/fencing proofs; Doorman supplies the concrete threat model for why.
- **No Doorman analog for production:** Doorman's product is a bug report; Studio's is a running Miniapp on a Fly Machine with K1–K8 effect safety and least-privilege Neon. That plane stays governed by v2.2 entirely.

## What must NOT fold

Doorman is an **orchestrator** — it owns the agent loop, dispatches work, and screens inputs. Studio v2.2 explicitly does not (no dispatch, no harness, V2P0-12 proves no agent invocation from Studio code). So: no Studio-owned "home agent," no Jev-style screening of agent output as authority, no probabilistic gates, no fail-open degradation. The Custodian Q&A's sharpest strategic line actually validates Studio's existing stance: for a type-2 host (someone else's harness), "the guard must sit at the OS/network boundary, not just the API boundary, or the harness routes around it." That is precisely v2.2's "MCP is not a sandbox" (§17.14) plus the O2 honesty matrix — Doorman is the working existence proof of what the OS/network half looks like when done on Fly.

## Where this lands in the approved plan

Nothing here changes contracts, phases, or gates. It sharpens four approved items: **V2P0-10 (O2 spike)** gains a concrete output shape — policy JSONs plus probe transcripts in Doorman's `platform.md` style; **V2P2-05** gains the placement rule (compile policy from envelope → apply → checkpoint → mount snapshot → validate) and the Go egress list; the **§7 gate helper** gains the explicit context-minimization rule; and the **audit log** should be upgraded to hash-chained entries — the one genuinely additive item, worth a line in the V2P0-02 ADRs rather than a plan revision.

**One-sentence synthesis:** Doorman demonstrates on real Fly infrastructure the bottom half of Studio's promise — authority derived from identity, credentials brokered, policy enforced as declarative infrastructure, every decision evidenced — and Studio's fold is to keep its own top half (fail-closed T0, honest evidence, human-gated authority, no orchestration) while importing the worker-Sprite discipline as the compiled, digest-bound form of the O2 isolation story.


## prompt

revise your plan above, credentials stay in Fly Sprites connector model but for miniapps deployed to Fly Machines, we have no such model, how do you revise your plan above.

also how does the design of Miniapp Studio enable us to interface with harness like Claude Code, Codex, Hermes etc just like Custodian Kernel? how do you unify the general principle behind Doorman which owns the agent loop and Custodian Kernel which outsource the agent loop to the harness


## answer

Good grounding so far. Sprites Connectors, Machines secrets, and Custodian Kernel are confirmed. Now I need the specifics on Doorman and Custodian Kernel's harness interface before I revise the plan.
Two more verification fetches — the Custodian Kernel README (harness integration mechanics) and the Doorman README (to pin down its loop relationship) — then I'll write the revised plan.
Grounding done — all three systems verified against primary sources. Here is the revised plan.

---

# 1. What the sources actually say (the facts we fold in)

**Fly Connectors** ([fly.io/connectors](https://fly.io/connectors)): credentials live encrypted in Fly's control plane and **never enter the Sprite**. A Connector is an org-level named resource; authorized Sprites call a gateway URL (`.../gateway/github/...`) and the real token is **injected per request** on the way out. Authorization is **default-deny**, granted per Sprite via label match / name-prefix / explicit grant, with **path allow/block patterns** for endpoint scoping. OAuth refresh is automatic; a discovery endpoint exposes scopes and a "request more" URL.

**Fly Machines** ([docs.fly.io/apps/secrets](https://docs.fly.io/apps/secrets)): no connector equivalent. `fly secrets` writes to an encrypted vault (write-only — even Fly's API can't decrypt) and the values appear as **env vars on every Machine of the app at runtime**. So the value *does* land inside the compute — readable by the very miniapp process the agent generated. That is the gap you're pointing at, and it's real.

**Custodian Kernel** ([KeyArgo/custodian-kernel](https://github.com/KeyArgo/custodian-kernel)): a provider-neutral policy/evidence kernel that **outsources the loop to the harness**. Decision path: *agent proposes → mandatory guards inspect tool/args/scope/policy → autonomous | ask | block → append a value-free, hash-chained receipt*. Approvals are single-use and bound to tool, action class, arguments, workspace, requester, and policy version. Harness integration is per-harness guard packages (`custodian-claude-guard`, `custodian-codex-guard`, `custodian-hermes-guard`/talaria) with a strict rule: **integration packages depend only on the kernel; the kernel never imports a harness adapter in either direction**. It also ships **Paladin**, a credential broker where agents use references (`paladin://github_token`) and never receive values. Its own caveat: it's "defense in depth, not an OS sandbox" — guarantees hold only while the harness routes actions through the boundary.

**Doorman** ([PinataCloud/doorman](https://github.com/PinataCloud/doorman)): local-first supervisor. Passive mode reads transcripts from disk; active mode installs **PreToolUse hooks** and holds tool calls — **watch / ask / block** — with per-agent adapters (`main/guard/hosts/`), a heartbeat system that decides which instance owns the policy store, its own MCP server, and secret-exposure detection across transcripts, tool calls, and outputs.

---

# 2. The unifying principle (this is the one-liner)

> **Values never enter the loop; references cross the boundary; a broker outside the loop resolves them; every crossing leaves a receipt.**

- Sprites: the broker is **Fly's connector gateway** (ref = connector URL + scope).
- Custodian: the broker is **Paladin** (ref = `paladin://github_token`).
- Doorman: the same idea as *detection* — flags any place a value leaked into the loop.
- Studio on Machines: the broker must now be **ours**. That's the revision.

And the second unification, for the loop question:

> **The loop is the harness's. The door is ours.** Loop ownership is a topology choice; the gate and the ledger are invariants.

---

# 3. Revised plan — credential plane per deployment target

The general rule: **for Sprites we delegate custody to Fly's connector model; for Machines we replicate the connector's *pattern* with a Studio-owned broker.** The agent stays credential-blind in both cases.

| Property | Sprites (keep as-is) | Machines (new) |
|---|---|---|
| Credential custody | Fly control plane | Studio Credential Broker (OS keychain + Fly vault) |
| Injection point | Per-request, at connector gateway | Per-request via **Studio Credential Gateway**, or deploy-time env as fallback |
| Agent visibility | Never sees tokens | Never sees tokens (Tier 1) / sees injected env (Tier 2, gated) |
| Scoping model | Default-deny; label/prefix/explicit grants; path allow/block | Default-deny **bindings**; per-miniapp gateway tokens; path policy per binding |
| Rotation | Automatic OAuth refresh | Gateway: central; injected: redeploy (new approval row) |
| Enforcement | Platform-side | Broker-side (convention + token scoping, see limitation below) |

### The three tiers for miniapp runtime credentials on Machines

1. **Tier 1 — Studio Credential Gateway (preferred, Phase 2 deliverable).** A small Fly App in the same org: the Machines-side analog of a connector. It holds secrets in the vault, exposes `gateway.<domain>/<service>/...` routes, injects credentials **per request**, and enforces per-miniapp bindings (a miniapp's gateway token → allowed routes + path allow/block patterns). The miniapp's env contains only a scoped, revocable gateway token. This restores all four connector properties: agent-blind, per-request injection, default-deny scoping, central rotation. This is exactly the "secret-injecting proxy" pattern Fly's own community validated for untrusted sandboxed code.
2. **Tier 2 — injected secrets (fallback, Phase 1 smoke test).** Manifest declares secret **refs**, never values; after the approval row is written, the `machine_deploy` skill — running outside the agent's context, reading from the OS keychain — resolves refs and calls the Machines secrets API. Honest caveat, recorded in the manifest: the value is readable by the miniapp process at runtime (`credentials.exposure: process`), so the approval gate must show the exposure tier. Acceptable only for credentials the miniapp needs locally (e.g., its own DB URL), not for third-party API calls.
3. **Tier 3 — none.** Pure-compute miniapps declare `credentials: none` and the policy engine rejects any undeclared access attempt.

### Concrete deltas to the frozen design

**Skill manifest gains a credentials clause** (declarative policy, evaluated at the gate, resolved by the broker outside agent context):

```yaml
name: machine_deploy
kind: deploy
credentials:
  mode: broker            # connector | broker | injected | none
  refs: [binding:stripe_api, binding:smtp]   # refs only, never values
```

**Neon schema additions** (values never stored — refs, scopes, hashes only, matching both Fly's "API can't decrypt" and Custodian's "value-free receipts"):

```sql
credential_bindings (id, name, kind,             -- connector | gateway | injected
                     target, scopes JSONB, path_policy JSONB,
                     bound_miniapp, exposure_tier, last_rotated_at, approval_id)
-- amended:
deployments   + credential_profile JSONB   -- ordered binding refs
approvals     + policy_version, single_use_hash, binding_refs   -- Custodian-style binding
```

**Policy check:** a miniapp manifest declaring `requires.connectors` is matched pre-deploy against `credential_bindings` under **default-deny** — a miniapp may use only bindings explicitly granted to it. This is precisely the Sprites authorization model (default-deny + explicit grant) lifted into Studio's declarative policy, which also closes out the earlier Sprites-fold question: *connector grants ↔ approval gates/binding grants; declarative path/scope policy ↔ manifest policy, persisted in Neon, evaluated before action.*

**Known limitation, stated honestly:** on Sprites, connector scoping is *enforced platform-side* and Sprites additionally carry declarative **network policy** (egress allowlists per domain, settable via API/MCP). Machines have no equivalent per-workload egress policy — so on Machines our gateway constrains *credential-bearing* calls (a call without a gateway token carries no credential worth stealing), not raw egress. Mitigation: keep execution and verification in Sprites (where network policy is enforced) until graduation; treat Machines as the approval-gated production target; gateway tokens bound per miniapp bound the blast radius. If kernel-enforced egress on Machines ever becomes a hard requirement, that is an argument for running production miniapps in Sprites-with-network-policy instead — the same substrate, as Fly itself frames it.

---

# 4. Doorman vs Custodian Kernel — one principle, two topologies

The two systems look opposed (one "owns the loop," one "outsources it") but they agree on every invariant that matters. They differ only in **how much of the loop they take when the harness's extension points are weak**:

| Invariant (both systems) | Doorman | Custodian Kernel |
|---|---|---|
| Interpose at the **capability boundary**, not around the loop | PreToolUse hooks | Mandatory guards on proposed actions |
| Three-way verdict | watch / ask / block | autonomous / ask / block |
| Evidence over values | flags leaked secrets in transcripts | value-free, hash-chained receipts |
| One engine, many harnesses | per-agent adapters (`main/guard/hosts/`) | per-harness guard packages, kernel never imports adapters |
| Adjudicator is agent-external | policy store + heartbeat | kernel + operator console |
| Honest fallback when hooks are absent | transcript observation (detect, not prevent) | states it: "defense in depth, not an OS sandbox" |

So the general principle is: **loop ownership is negotiable; the gate and the ledger are not.** Doorman takes more loop responsibility (supervision, transcript fallback, heartbeat-owned policy store) because it's a supervisor *around* the harness; Custodian takes none because it's a decision *service* the harness calls, and it compensates by making the contract explicit and provider-neutral.

**Miniapp Studio adopts Custodian's contract shape as the Harness Adapter Contract, and keeps Doorman's posture as the local runtime.** Our frozen topology already chose the Custodian side (the coding agent is the prime actor; Studio is framework + guardrails). The revision makes the interface concrete:

```
contract harness_adapter_v1
  attach(harness)        -> enforcement boundary installed via harness-native points
                            (Claude Code: hooks + MCP; Codex: its config/exec surface;
                             Hermes: bridge + introspection adapter, talaria-style)
  on_proposal(tool, args, scope)
                         -> verdict {autonomous | ask | block} + reason + receipt
  emit_event(...)        -> appended to agent_events (Neon, append-only)
  state_query(...)       -> MCP read plane (intents, runs, skills, artifacts, approvals)
  resolve(ref)           -> credential broker, refs only
```

Rules copied verbatim from Custodian's discipline: adapter packages depend only on the Studio kernel; **Studio core never imports a harness adapter in either direction**; multiple adapters installed side-by-side; each governs its harness through the same decision engine. Concretely: `studio-harness-claude`, `studio-harness-codex`, `studio-harness-hermes` as separate packages, each a thin shim translating harness-native tool-call events into `on_proposal` objects and enforcing the verdict back.

Two consequences worth naming:

1. **Evidence plane.** Doorman is local-only; Custodian's receipt chain is local. Studio keeps the two-plane ruling: receipts are appended locally first (local-first, works offline), and **Neon is the system of record** — the append-only `agent_events`/`approvals` chain is the durable, cross-machine receipt log. We adopt Custodian's receipt binding fields (tool, action class, args hash, workspace, requester, policy version, single-use) directly into our `approvals` table — that's guardrails #4 and #6 made precise.
2. **Where the Doorman pattern still shows up.** When a harness's extension points are weak and routing through the boundary can't be guaranteed, we do what both systems do as fallback: **narrow what the harness can see** — expose only MCP-mediated skills (capability exposure as enforcement), plus transcript-based detection. And Doorman's heartbeat-owned local policy store is exactly the shape of our Phase 3 offline requirement (local adjudication + reconnect sync to Neon).

---

# 5. What changed vs. the previously frozen plan (diff)

1. **Credentials became a first-class plane**: new `credential_bindings` table, credentials clause in every skill/miniapp manifest, default-deny binding grants, exposure tiers at the approval gate. Values never enter agent context, manifests, or Neon — refs only.
2. **`machine_deploy` is now a distinct, broker-mediated skill** (resolve refs → vault write/inject, post-approval, outside agent context); `sprite_deploy` unchanged (connector discovery only, metadata).
3. **New Phase 2 deliverable**: the Studio Credential Gateway (connector-equivalent for Machines). Phase 1 smoke test uses injected secrets with the exposure caveat recorded.
4. **The "guardrails" are now an explicit contract**: `harness_adapter_v1` with verdicts `autonomous | ask | block`, receipts bound per Custodian's fields, per-harness adapter packages with the kernel/adapter dependency rule.
5. **Schema amendments**: `deployments.credential_profile`, `approvals.policy_version/single_use_hash/binding_refs`.

No structural blockers. Next step on approval: Phase 0 skeleton with the amended schema and the broker/ref interface stubbed (so skills only ever see references from day one), then the crash-resume proof.


## prompt

let us make this very clear. We need to differentiate between 1) Studio Custodian-style as MCP server whose role is to generate miniapps per the Studio framework (kernel/runtime etc) and 2) Studio as framework embedded as a) AI agent within Fly Sprite or b) as robust CLI/Web app within Fly Machines or any production environment


## answer

Clear correction — and it dissolves a conflation my previous answer was implicitly carrying. There are **two incarnations of Studio**, and they have different process boundaries, different loop relationships, and different authority. Let me restate the architecture with that line drawn hard.

---

# 1. The two incarnations

```
BUILD TIME (workstation, local-first)                      RUNTIME (Fly / any prod)
┌──────────────────────────────────────────────────┐
│  Coding harness (Claude Code / Codex / Hermes)   │  ← owns the loop
│         │  hooks + MCP                           │
│         ▼                                        │
│  STUDIO CUSTODIAN — the Factory (MCP server)     │
│   · framework specs + generators (scaffolds)     │
│   · skills registry (perception/transform/       │
│     action/verify/deploy)                        │
│   · gate: autonomous | ask | block + receipts    │
│   · ledger → NEON (SDLC control plane)           │
└────────────────────┬─────────────────────────────┘
                     │  approval-gated deploy
                     ▼
      miniapp = code + PINNED KERNEL + manifest
         ┌───────────┴───────────────┐
         ▼                           ▼
 [a] kernel-agent @ Sprite     [b] kernel-core @ Machines / any prod
     agentic miniapp               deterministic CLI / web app;
     loop = its own embedded       NO loop; contract validation,
     harness; connectors (refs),   state client, hash-chained log,
     network policy, checkpoints;  broker refs only; fail-closed
     runtime "ask" → operator      runtime policy; evidence →
     console; log → miniapp-       miniapp-scoped Neon
     scoped Neon
```

**Incarnation 1 — Studio Custodian (the Factory).** An MCP server, Custodian-style: it never owns the loop. The coding harness drives; Studio exposes exactly five things over MCP: (1) the framework specs and **generators** that emit miniapp skeletons conforming to the Studio framework — manifest, pinned kernel dependency, contract-test stubs, concept-of-done; (2) the skills registry (five classes, declared side effects); (3) the gate (`autonomous | ask | block`, receipts appended); (4) the state read plane over Neon; (5) the credential ref broker. The harness writes the code; the Factory validates shape, gates escalation, and remembers everything. This is the only place approvals and the SDLC schema live.

**Incarnation 2 — Studio Kernel (the Payload).** The framework ships *inside* every generated miniapp, in one of two profiles:

- **[a] `kernel-agent` — agentic miniapp, embedded in a Fly Sprite.** The miniapp has its own loop, owned by the harness it embeds (Claude Code / Codex / Hermes — the same adapter contract as the Factory, just bound to the miniapp's own intent). The kernel enforces the miniapp's declared contract at runtime, uses **connectors for credentials (refs only — tokens never enter the Sprite)**, declares network policy, checkpoints before risky operations, and routes consequential runtime actions (`ask`) to the same operator console. Evidence syncs to a **miniapp-scoped** Neon state — never the Factory's control plane.
- **[b] `kernel-core` — deterministic miniapp, CLI or web app, on Fly Machines or any production environment.** No LLM loop at all. The embedded framework is a runtime library: contract validation, state client, append-only hash-chained local log, broker/gateway client (gateway tokens, refs only), health/metrics, fail-closed policy enforcement. "Any production environment" forces a hard rule: **kernel-core is portable Go with zero Fly-specific dependencies in the core** — connectors, gateway, Machines API are adapters behind interfaces, so a miniapp can run outside Fly without forking.

---

# 2. What's shared and what differs

| | Factory (Custodian MCP) | kernel-agent (Sprite) | kernel-core (Machines/any) |
|---|---|---|---|
| Loop owner | coding harness | miniapp's embedded harness | none — deterministic |
| Enforcement point | hooks on harness tool calls | embedded kernel + platform (connectors, network policy) | compile-time contract + fail-closed runtime policy |
| Credentials | broker refs; operator token in keychain | connector refs, never in Sprite | gateway tokens, refs only |
| Approvals | human, per escalation (guardrail #6) | runtime `ask` → operator console | none at runtime; fail-closed + log |
| Ledger | Neon control plane (SDLC) | miniapp-scoped Neon | miniapp-scoped Neon |
| Fly coupling | deploy skills only | high (by design — platform enforcement) | **zero in core** (adapters only) |

**Shared DNA that travels from Factory into both profiles:** the manifest schema, the concept-of-done contract, the ledger format (append-only, hash-chained, value-free), ref-based credentials, default-deny binding grants, and the kernel version pin.

The principle from last turn, now stated to cover both incarnations:

> **At the Factory, the harness owns the loop and Studio is the door. In the payload, the loop is the miniapp's (agent profile) or absent (core profile) — but the door and the ledger are shipped inside the artifact.**

That last clause is the point of Incarnation 2: guardrails that exist only at build time evaporate at deploy time. Embedding the kernel is what keeps a miniapp from going off the rails *in production*, not just on the workstation.

---

# 3. Concrete deltas

**Schema (Neon control plane):**

```sql
kernel_releases (id, version, contract_hash, artifact_ref, published_at)  -- versioned kernel
deployments      + profile (agent | core), kernel_version,
                   runtime_state_ref        -- miniapp's own Neon DB/branch, never the SDLC schema
```

**Miniapp manifest gains a runtime clause:**

```yaml
runtime:
  profile: core            # agent | core
  kernel: "~1.2"           # pinned against kernel_releases
  state: neon_branch       # or external DSN — kernel-core portability
credentials:
  mode: gateway            # connector (agent) | gateway | injected | none
```

**Dependency rule (Custodian's discipline, applied to both incarnations):** kernel-core, kernel-agent, and the Factory share the contract types and the ledger format — and nothing else. The Factory never links the kernel runtime; the kernel never imports Factory code. Each profile embeds its own thin adapters.

---

# 4. Phase re-sequencing (minor)

- **Phase 0–1 (unchanged in substance):** Factory skeleton + MCP + Neon SDLC schema + crash-resume proof. The first end-to-end demo targets the **simplest payload**: a deterministic CLI miniapp with pinned kernel-core on Machines (injected secrets, exposure tier recorded).
- **Phase 2:** Credential Gateway (Machines' connector-equivalent), then **kernel-agent** profile in a Sprite with connectors + network policy + runtime console.
- **Phase 3:** portability proof (kernel-core miniapp deployed outside Fly), Doorman-style local supervision and offline policy-store sync.

No structural blockers — this clarification simplifies ownership: the Factory never runs in production, the kernel never appears in the Factory process, and Neon cleanly splits into the SDLC control plane (Factory's) versus per-miniapp runtime states (payloads'). If this matches your intent, I'll fold it into the frozen design and start Phase 0.


## prompt

now my goal is: can we eliminate the tedious process of Role 1 during development stage where the coding agent just follow agent skills to comply with the framework rules to build durable robust miniapps instead of back and forth convo via MCP between coding agent and Studio, why or why not


## answer

It leaves MCP smaller, sharper, and — counterintuitively — more load-bearing. The honest framing: the chatty design had MCP doing two jobs, and it was good at neither. It was a *conversational counterpart* (which skills do better) and a *state plane* (which it does best). The revision fires it from the first job. What's left is the framework's **control-plane API** — the doorway, not the dialogue.

---

# 1. What left MCP, and where it went

| Job | Formerly | Now lives in | Why it moved |
|---|---|---|---|
| Framework specs & interpretation | MCP query-response | **Inside skills** (`framework: "~1.2"` pinned) | Compliance by construction; no round-trips, no hallucinated specs |
| Telemetry & ledger appends | MCP `studio_append_*` calls | **Skill runtime** — local append-first, async Neon sync | Telemetry must never occupy the agent's context; appends aren't conversations |
| Deep per-tool enforcement | implied MCP dialogue | **Per-harness hook adapters** (`studio-harness-claude/codex/hermes`) | Hooks deny *before* execution; stronger than any conversation |

Notice what happened: two of the three things that left went to places where **no interface is needed at all** — compiled artifacts and async side effects. That's the measure of the cleanup.

---

# 2. The four jobs MCP is now unambiguously good for

**1. The universal harness adapter.** Hooks are per-harness code — Claude Code hooks, Codex config, Hermes bridges, three adapters to write and maintain. **MCP is the one integration surface every harness already speaks natively** — Claude Code, Codex, Hermes, Cursor, Gemini CLI, anything. So the MCP surface is our *provider-neutral baseline*: any harness gets the guardrailed paved road with zero adapter code. Hooks add kernel-grade enforcement *on top* for harnesses that support deep interception. This is exactly the Custodian property you asked for — one decision engine, many harnesses — and MCP is the cheap way to get it everywhere.

**2. The capability boundary.** After Tier-A elimination, *what the agent can do at all* is literally the MCP tool list. The paved road isn't just the easiest road — **it's the only visible road.** No spec endpoints, no validation dialogue: their absence from the surface *is* the enforcement of the three-tier design. This is the Doorman fallback principle made structural: when you can't guarantee the harness routes through your hooks, you narrow what the harness can see. A conformance gap isn't a warning anymore; it's a missing tool.

**3. The state read plane — because the agent is stateless and the project is not.** This survives untouched from your original vision ("MCP to query the state of the project and all metadata where needed"), and it's the part that *cannot* be compiled into skills: approval status, binding grants, available kernel releases, and above all **crash-resume**. After `kill -9`, a fresh harness session has zero memory; `studio_get_run_state` is how it re-enters a stateful project — what was intended, what ran, what's approved, what artifacts hash to what. The Neon ledger is the durable loop state; MCP is the only door into it.

**4. The gate channel and the ref handout.** The `ask` interrupt (human-attributable, receipted, batched) and credential-bindings discovery (refs and scopes only, never values) are genuine state-plane crossings. Rare by design — and that rarity is the point.

---

# 3. The final surface — small and typed

```go
// discovery — the paved road, made visible
studio_list_skills()                    // sanctioned skills, manifests (metadata only)
studio_list_bindings()                  // credential refs + scopes, never values

// state reads (Tier C — rare, pull-only)
studio_get_run_state(run_id)            // crash-resume bootstrap
studio_get_approvals(run_id)
studio_list_kernel_releases()

// the gate (Tier C — the interrupt)
studio_gate_request(proposal)           // blocks → operator console → verdict + single-use receipt

// execution — the hands, through the chokepoint
studio_invoke_skill(name, inputs)       // spawns skill process; telemetry appended by the runtime, not the agent
```

Eight tools, one of which does the work. Note what `studio_invoke_skill` buying us: **all sanctioned execution flows through one chokepoint** that spawns the process and lets the runtime append receipts — the agent never touches the ledger directly.

---

# 4. The payoff across the two incarnations

The same MCP dialect is the control-plane contract at **both** incarnations: the Factory's MCP server (pointed at the SDLC control plane in Neon) and the embedded **kernel-agent's** MCP server inside a deployed miniapp (pointed at its miniapp-scoped state). A third-party harness integrates once and can't even tell which incarnation it's driving. Only **kernel-core** has no MCP at all — no loop, no dialogue, a library API. That's a nice litmus test of the whole design: *MCP exists exactly where a loop exists.*

---

# 5. So what good is it, in one line

> **Hooks are the deadbolts; MCP is the door.** The door is what makes the framework drivable by any harness without adapters, resumable by any session after a crash, and nonconformance *structurally invisible* rather than merely discouraged.

The success metric inverts from the old design: not "how much does MCP help the agent build," but **"how little does the agent need it while staying on the rails"** — present at session start (discovery), at resume (state reads), at escalation (the gate), and silent everywhere in between. That's an interface worth keeping: eight tools, rare calls, invisible receipts, and the universal substrate for every harness we'll ever want to drive Studio with.


## prompt





