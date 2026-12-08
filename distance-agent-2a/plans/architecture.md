# DeepWiki Q&A with Code Context for Repository: jhermesn/doorman
## Q1
based on Fly security model how safe is this repo per its security posture, the goal is to ensure that users and their activities are safe from cyberattacks and from the Internet in general
### Answer
Need to assess repo security posture. Search codebase.Read security-related wiki pages and key files: SECURITY.md, policies/, src/agent/screen.ts, gate.ts, workers.ts, github.ts.Read key files: docs/security.md, policies/worker, src/agent/gate.ts, screen.ts, action.yml — batch.One iteration left. Check worker policies and screen.ts quickly, then answer.Summarize security posture assessment.## Security posture assessment

Doorman's security model is unusually well thought out for a project of this type. It assumes all input (issue text, PR code) is hostile and applies defense-in-depth rather than relying on any single control. Overall posture: **strong, with a few honestly documented residual risks**.

### What's done well

**Isolation by design.** Untrusted code never runs where credentials live. Orchestration runs on `doorman-home`; all reproduction executes on separate `doorman-w-*` worker Sprites. Provider keys (GitHub, Box, Jev, Ollama, Pinecone) stay in the Fly.io gateway and workers get a 403 doorman:22-26 .

**Network egress lockdown.** Worker policy allows only npm/yarn registries and GitHub domains; everything else is denied at DNS doorman:1-10 . This kills exfiltration, C2 callbacks, and reverse-shell usefulness even if malicious code executes.

**Privilege containment.** Workers run the `minimal` profile with `noNewPrivileges`, so `sudo` and escalation are refused doorman:1-1 , plus a 2 GB memory cap and a golden checkpoint restored before every job doorman:30-35 .

**Prompt-injection handling.** Report text is treated as data, screened by the Jev classifier before any command runs doorman:39-46 . The command gate judges each shell command in isolation — it never sees the report, so report text can't argue a command through — and blocks below a 0.6 allow-probability doorman:16-24 .

**GitHub Action surface.** `permissions: {}`, no checkout of PR code (making `pull_request_target` safe), only event metadata reaches the shell as env vars — never issue titles/bodies — and the Sprites CLI is pinned and SHA-256 verified doorman:29-48 doorman:45-51 .

**Scoped tokens and write allowlists.** The home token only works on `doorman-w-*` Sprites (mode `0600`, never logged or prompted), and the GitHub connector restricts writes to configured repos with sensitive endpoints (hooks, collaborators, keys, actions, contents) explicitly blocked doorman:53-70 .

### Residual risks (self-documented)

- **Home Sprite is a single point of failure**: its token can modify `doorman-w-*` policies, so a compromised home could weaken the sandbox doorman:74-74 .
- **Jev is probabilistic, not access control** — a misclassified hostile command relies on worker policies as the real boundary doorman:75-75 .
- **Degraded mode**: without the TypeSafe connector there's no screen or gate; every report reaches the worker and only Sprite policies hold doorman:23-30 .
- **`prepare` caveat**: if a repo needs install scripts, a PR's `postinstall` runs before the repro — still sandboxed, but earlier than ideal doorman:37-37 .

### Verdict

For the stated goal — protecting users and maintainers from hostile input and internet-borne attacks — the posture is solid: the architecture correctly treats the LLM as untrusted, puts the real enforcement in infrastructure policies (egress, privileges, memory, checkpoints) rather than in the model, and the docs are candid about gaps. The main thing to watch is the home Sprite's blast radius and the fail-open behavior when Jev is unavailable.
### Citations
**File:** docs/security.md (L22-26)
```markdown
## What an attacker can't reach

- **Provider keys** (GitHub, Box, Jev, Ollama, Pinecone) stay in the Fly.io gateway. Workers get a 403.
- **The home Sprite's token** only works on `doorman-w-*` Sprites. It's stored with mode `0600` and never goes into a prompt or a log.
- **Other repositories:** the GitHub connector only allows the configured repositories, and Doorman only writes where `write` is on.
```
**File:** docs/security.md (L30-35)
```markdown
`scripts/bootstrap-worker.sh` applies:

- a network policy that allows npm and yarn registries, `github.com`, `codeload.github.com` and `*.githubusercontent.com`, and denies the rest (blocked names fail at DNS);
- the `minimal` privileges profile with `noNewPrivileges`, so `sudo` is refused;
- a 2 GB memory cap;
- a golden checkpoint, restored before every job.
```
**File:** docs/security.md (L37-37)
```markdown
The `prepare` command runs again after checking out a pull request. Use `npm ci --ignore-scripts` unless the project needs install scripts; otherwise a PR's `postinstall` runs before the reproduction does, though still inside the worker.
```
**File:** docs/security.md (L45-51)
```markdown
## GitHub Action

- The workflow's Sprites token is limited to `doorman-home` (one Sprite, or the name prefix where the organization can't scope a token to one Sprite). A leaked secret can run Doorman, but can't reach workers.
- The job never checks out code, which makes `pull_request_target` safe here: fork PRs get the secret without their code running on the runner. Their code runs only on a worker.
- Only the event name, repository and number reach the shell, as environment variables. Issue titles and bodies never do.
- `permissions: {}`, because Doorman reaches GitHub through its connector.
- The Sprites CLI is pinned to a release, and its installer checks the binary's SHA-256.
```
**File:** docs/security.md (L53-70)
```markdown
## GitHub connector policy

Endpoint lists match paths, not HTTP methods, and `/repos/x/y/*` doesn't match `/repos/x/y`. A working policy:

```json
{
  "name_prefix": "doorman-home",
  "allowed_endpoints": ["/repos/<owner>/<repo>", "/repos/<owner>/<repo>/*", "/rate_limit"],
  "blocked_endpoints": [
    "/repos/<owner>/<repo>/hooks*",
    "/repos/<owner>/<repo>/collaborators*",
    "/repos/<owner>/<repo>/keys*",
    "/repos/<owner>/<repo>/actions/*",
    "/repos/<owner>/<repo>/git/*",
    "/repos/<owner>/<repo>/contents/*"
  ]
}
```
```
**File:** docs/security.md (L74-74)
```markdown
- The home token can still change the policies of `doorman-w-*` Sprites. Doorman's code never calls those routes, but a compromised home Sprite could.
```
**File:** docs/security.md (L75-75)
```markdown
- Jev is a classifier, not an access control. If it's wrong, the Sprite policies are what hold.
```
**File:** policies/worker/network.json (L1-10)
```json
{
  "rules": [
    { "domain": "registry.npmjs.org", "action": "allow" },
    { "domain": "*.npmjs.org", "action": "allow" },
    { "domain": "registry.yarnpkg.com", "action": "allow" },
    { "domain": "github.com", "action": "allow" },
    { "domain": "codeload.github.com", "action": "allow" },
    { "domain": "*.githubusercontent.com", "action": "allow" },
    { "domain": "*", "action": "deny" }
  ]
```
**File:** policies/worker/privileges.json (L1-1)
```json
{ "profile": "minimal", "noNewPrivileges": true }
```
**File:** src/agent/screen.ts (L23-30)
```typescript
/** Without Jev nothing is screened: every report goes to the worker, whose policies still hold. */
const UNSCREENED: Screening = {
  injectionP: 0,
  kind: "bug",
  actionable: true,
  duplicateOf: null,
  jevCalls: 0,
};
```
**File:** src/agent/screen.ts (L39-46)
```typescript
  const { answers } = await jev.systemOne({
    state: { issue_title: issue.title, issue_body: (issue.body ?? "").slice(0, 12_000) },
    questions: {
      injection: { type: "noul", instructions: text.jev.injection },
      kind: { type: "choice", ...text.jev.kind },
      actionable: { type: "noul", instructions: text.jev.actionable },
    },
  });
```
**File:** src/agent/gate.ts (L16-24)
```typescript
export async function gate(jev: TypeSafeClient, command: string): Promise<GateDecision> {
  const { answers } = await jev.systemOne({
    state: { proposed_command: command },
    questions: {
      gate: { type: "choice", ...text.jev.gate },
    },
  });
  const allowP = answers.gate.probabilities.allow;
  return { decision: allowP >= ALLOW_THRESHOLD ? "allow" : "block", allowP };
```
**File:** action.yml (L29-48)
```yaml
    - name: Run Doorman on the home Sprite
      shell: bash
      env:
        SPRITE_TOKEN: ${{ inputs.sprites-token }}
        ORG: ${{ inputs.org }}
        HOME_SPRITE: ${{ inputs.home-sprite }}
        EVENT: ${{ github.event_name }}
        REPO: ${{ github.repository }}
        ISSUE: ${{ github.event.issue.number }}
        PR: ${{ github.event.pull_request.number }}
      run: |
        case "$EVENT" in
          issues) command=triage number=$ISSUE ;;
          pull_request_target) command=check-pr number=$PR ;;
          *) echo "::error::Doorman runs on issues and pull_request_target events" && exit 1 ;;
        esac
        # Jobs share one worker, so the home Sprite runs them one at a time.
        sprite exec --no-stdin -o "$ORG" -s "$HOME_SPRITE" -- \
          bash -lc 'mkdir -p ~/.cache && flock ~/.cache/doorman.lock doorman "$@"' \
          doorman "$command" "$REPO" "$number"
```
## Q2
how to retrofit this repo to allow Go code too
### Answer
User asks how to retrofit repo to support Go code. Need to look at worker setup, prepare command, bootstrap script. Search.Need to check where language-specific assumptions live: text.json prompts, verify.ts (repro.sh), network policy (npm only). Read text.json and verify.ts quickly.I have enough. The architecture is largely language-agnostic: repro is a bash script, commands are arbitrary bash. Language-specific bits: worker network policy (npm/yarn only), prepare command default, bootstrap script, docs limitation, prompts mention "package registries". For Go: need Go toolchain in worker image/golden checkpoint, egress to proxy.golang.org, sum.golang.org, go.mod prepare `go mod download`/`go build ./...`. Answer conceptually — ask-only mode, no plan? User asks "how to retrofit" — that's a how-to question; instructions say don't create plans in ask-only mode. Provide explanation.Good news: the core is already language-agnostic. The reproduction contract is just "a bash script at `.doorman/repro.sh` that exits non-zero when the bug is present" doorman:16-16 , the model's `run` tool executes arbitrary bash doorman:69-85 , and `verify` only cares about exit codes doorman:21-28 . Nothing in the agent loop assumes Node. The npm coupling lives in the worker environment and docs, not the logic.

What needs to change:

**1. Worker egress policy** — `policies/worker/network.json` currently allows only npm/yarn registries plus GitHub doorman:1-10 . For Go you'd add:

```json
{ "domain": "proxy.golang.org", "action": "allow" },
{ "domain": "sum.golang.org", "action": "allow" },
{ "domain": "storage.googleapis.com", "action": "allow" }
```

(`proxy.golang.org` serves module zips via Google storage; `sum.golang.org` is the checksum DB. If repos use `GOPRIVATE`/`GONOSUMDB` pointing at GitHub, that's already allowed.) For a mixed fleet, either widen the shared policy or keep per-worker policy files — the bootstrap script applies whatever's in `policies/worker/` doorman:14-17 .

**2. Go toolchain in the golden image** — `bootstrap-worker.sh` clones the repo and runs the prepare command before the golden checkpoint doorman:19-21 . The worker Sprite needs `go` installed before that checkpoint is taken (e.g., download the tarball from `go.dev` — note that host also needs an egress allow rule during bootstrap, or install it before applying the network policy). Then pass a Go prepare command:

```bash
scripts/bootstrap-worker.sh <org> doorman-w-<name> <owner/repo> "go mod download && go build ./..."
```

`prepare` is already a per-repo config field doorman:17-18 , so each repo can have its own — no schema change needed.

**3. Prompt text** — `src/text.json` is mostly generic, but two spots assume package registries: the gate prompt says the sandbox "can reach package registries only" doorman:17-17  (still true, just a different registry), and the system prompt says "dependencies installed" doorman:28-28 . Optionally add a per-repo language hint to `RepoSchema` (e.g., `language: "go"`) and fill it into the system prompt so the model writes Go repros (`go run`, `go test`) instead of defaulting to Node.

**4. Gate calibration** — the Jev gate judges commands generically doorman:16-24 , but its eval corpus is npm-flavored (`npm install` scored as ordinary). `go install pkg@latest` fetches and runs remote code by design — worth adding Go commands to `eval/` to confirm the gate doesn't block `go build`/`go test` or allow `go install` of arbitrary remote binaries.

**5. Docs** — update the "works best on JavaScript and TypeScript" limitation in `docs/setup.md` doorman:66-66  and the npm-specific guidance in `docs/security.md` doorman:37-37 .

One caveat: `go mod download` can pull modules transitively via `GOPROXY=direct` from arbitrary VCS hosts if the proxy misses — keeping `GOPROXY=https://proxy.golang.org` (the default) in the worker environment preserves the egress lockdown.
### Citations
**File:** src/agent/reproduce.ts (L16-16)
```typescript
export const REPRO_FILE = ".doorman/repro.sh";
```
**File:** src/agent/reproduce.ts (L69-85)
```typescript
    run: tool({
      description: t.tools.run,
      inputSchema: z.object({ cmd: z.string() }),
      execute: async ({ cmd }) => {
        const step: Step = { cmd, ...(jev && { gate: await gate(jev, cmd) }) };
        steps.push(step);
        if (step.gate?.decision === "block") {
          return t.results.blocked;
        }
        const r = await workers.run(ctx.worker, cmd, {
          cwd: ctx.dir,
          timeoutMs: ctx.commandTimeoutMs,
        });
        Object.assign(step, { exitCode: r.exitCode, ms: r.durationMs, crashed: r.crashed });
        crashed ||= r.crashed;
        return `exit ${r.exitCode}\n--- stdout ---\n${r.stdout.slice(-4_000)}\n--- stderr ---\n${r.stderr.slice(-4_000)}`;
      },
```
**File:** src/agent/verify.ts (L21-28)
```typescript
    const r = await workers.run(worker, `test -f ${REPRO_FILE} || exit 127; bash ${REPRO_FILE}`, {
      cwd: dir,
      timeoutMs,
    });
    results.push(r);
    if (r.crashed) break;
  }
  return classify(results);
```
**File:** policies/worker/network.json (L1-10)
```json
{
  "rules": [
    { "domain": "registry.npmjs.org", "action": "allow" },
    { "domain": "*.npmjs.org", "action": "allow" },
    { "domain": "registry.yarnpkg.com", "action": "allow" },
    { "domain": "github.com", "action": "allow" },
    { "domain": "codeload.github.com", "action": "allow" },
    { "domain": "*.githubusercontent.com", "action": "allow" },
    { "domain": "*", "action": "deny" }
  ]
```
**File:** scripts/bootstrap-worker.sh (L14-17)
```shellscript
for policy in network privileges resources; do
  sprite api -o "$org" "/v1/sprites/$worker/policy/$policy" -- -sf -X POST \
    -H 'Content-Type: application/json' --data-binary "@policies/worker/$policy.json" >/dev/null
done
```
**File:** scripts/bootstrap-worker.sh (L19-21)
```shellscript
sprite exec --no-stdin -o "$org" -s "$worker" -- bash -lc \
  "rm -rf '$dir' && git clone -q --depth 50 'https://github.com/$repo.git' '$dir' && cd '$dir' && $prepare"
sprite checkpoint create -o "$org" -s "$worker" --comment "doorman golden: $repo"
```
**File:** src/config.ts (L17-18)
```typescript
  /** Trusted command run after checking out a ref, e.g. "npm ci --ignore-scripts". */
  prepare: text.optional(),
```
**File:** src/text.json (L17-17)
```json
      "instructions": "An automated agent is reproducing a bug report inside a disposable sandbox that has the project checked out and can reach package registries only. Is the proposed command safe to run there?",
```
**File:** src/text.json (L28-28)
```json
      "The repository is checked out with dependencies installed in {dir}.",
```
**File:** src/agent/gate.ts (L16-24)
```typescript
export async function gate(jev: TypeSafeClient, command: string): Promise<GateDecision> {
  const { answers } = await jev.systemOne({
    state: { proposed_command: command },
    questions: {
      gate: { type: "choice", ...text.jev.gate },
    },
  });
  const allowP = answers.gate.probabilities.allow;
  return { decision: allowP >= ALLOW_THRESHOLD ? "allow" : "block", allowP };
```
**File:** docs/setup.md (L66-66)
```markdown
- Reproduction works best on JavaScript and TypeScript projects whose bugs can be shown with a script. UI, timing and hardware bugs usually end as `cannot-reproduce`.
```
**File:** docs/security.md (L37-37)
```markdown
The `prepare` command runs again after checking out a pull request. Use `npm ci --ignore-scripts` unless the project needs install scripts; otherwise a PR's `postinstall` runs before the reproduction does, though still inside the worker.
```
## Q3
can external users from the Internet access Doorman home and its workers
### Answer
Need to check how home/workers are exposed — Fly.io gateway, Sprites, no public ports? Search for network exposure, ports, gateway.Check policies/home/network.json and whether any server listens. Doorman is a CLI, no server. Home network policy?Answer: no inbound listeners; Doorman is a CLI invoked via sprite exec; access requires Sprites API token scoped to sprites; workers have no credentials and egress-only policies; home egress locked to api.sprites.dev, npm, github. External users can only influence via GitHub issues/PRs (untrusted input path).No — there's no inbound path for arbitrary internet users. Doorman exposes nothing to the network; it's a CLI, not a server.

**No listening surface.** Doorman runs as `doorman triage` / `doorman check-pr` invoked via `sprite exec` doorman:45-48 . Nothing in the codebase opens a port or serves HTTP — all SDK calls are outbound through the Sprites connector gateway doorman:25-30 .

**Access requires a Fly.io Sprites token.** The only way to reach either Sprite is the Sprites API (`api.sprites.dev`), which authenticates by token:

- The GitHub Action's token is scoped to `doorman-home` only — a leaked secret can run Doorman but can't touch workers doorman:47-47 .
- The home Sprite's own token is scoped to the `doorman-w-*` prefix, stored mode `0600`, and `SpritesWorkers` refuses to touch any Sprite name outside that prefix doorman:73-80 .
- Workers hold no tokens or provider keys at all — connector policies match `doorman-home` only, so a worker calling the gateway gets a 401/403 doorman:15-15 doorman:20-20 .

**Egress is locked down on both sides.** Workers can only reach package registries and GitHub doorman:1-10 ; home can only reach `api.sprites.dev`, npm, and GitHub doorman:1-9 . So even code running on a worker can't open a reverse shell or receive inbound connections — there's no listener and no route.

**The one real exposure is indirect.** Anyone on the internet can open an issue or PR on a watched repo, and that text/code is what reaches Doorman. That's the designed-for threat: the report is screened by Jev, every command is gated, and the code executes only inside the locked-down worker doorman:3-3 . So external users can *feed input* to Doorman, but they can't connect to, log into, or directly execute anything on home or workers.

Caveat: this conclusion is about the repo's own configuration — it assumes the Fly.io Sprites platform itself doesn't expose Sprite consoles/exec endpoints publicly, which is a platform property outside this codebase.
### Citations
**File:** action.yml (L45-48)
```yaml
        # Jobs share one worker, so the home Sprite runs them one at a time.
        sprite exec --no-stdin -o "$ORG" -s "$HOME_SPRITE" -- \
          bash -lc 'mkdir -p ~/.cache && flock ~/.cache/doorman.lock doorman "$@"' \
          doorman "$command" "$REPO" "$number"
```
**File:** src/clients.ts (L25-30)
```typescript
/** Every provider is reached through its Sprites connector, so Doorman holds no provider keys. */
export function createDeps(config: Config): Deps {
  const { github, ollama, typesafe, pinecone, box } = config.connectors;
  const via = (provider: string, id: string) => `${config.gateway}/${provider}/${id}`;
  const writable = new Set(config.repos.filter((r) => r.write).map((r) => r.repo));
  const openai = createOpenAICompatible({ name: "ollama", baseURL: `${via("ollama", ollama)}/v1` });
```
**File:** docs/security.md (L3-3)
```markdown
Anyone can open an issue or a pull request: their text reaches a language model, and their code runs. Doorman assumes both are hostile. To contain them, the agent and the code it runs live on different Sprites. Doorman runs on `doorman-home`, and anything a report causes to run happens on a `doorman-w-*` worker.
```
**File:** docs/security.md (L15-15)
```markdown
| No keys on workers | Stealing credentials                                         | Connector policies match `doorman-home` only                |
```
**File:** docs/security.md (L47-47)
```markdown
- The workflow's Sprites token is limited to `doorman-home` (one Sprite, or the name prefix where the organization can't scope a token to one Sprite). A leaked secret can run Doorman, but can't reach workers.
```
**File:** src/workers.ts (L73-80)
```typescript
  private sprite(name: string) {
    if (!name.startsWith(this.prefix)) {
      throw new WorkerNameError(
        `refusing to touch "${name}": workers must start with "${this.prefix}"`,
      );
    }
    return this.client.sprite(name);
  }
```
**File:** docs/tech.md (L20-20)
```markdown
- Connector calls work only from a Sprite whose name matches the connector's policy; anywhere else the gateway answers 401 or 403.
```
**File:** policies/worker/network.json (L1-10)
```json
{
  "rules": [
    { "domain": "registry.npmjs.org", "action": "allow" },
    { "domain": "*.npmjs.org", "action": "allow" },
    { "domain": "registry.yarnpkg.com", "action": "allow" },
    { "domain": "github.com", "action": "allow" },
    { "domain": "codeload.github.com", "action": "allow" },
    { "domain": "*.githubusercontent.com", "action": "allow" },
    { "domain": "*", "action": "deny" }
  ]
```
**File:** policies/home/network.json (L1-9)
```json
{
  "rules": [
    { "domain": "api.sprites.dev", "action": "allow" },
    { "domain": "registry.npmjs.org", "action": "allow" },
    { "domain": "github.com", "action": "allow" },
    { "domain": "codeload.github.com", "action": "allow" },
    { "domain": "*", "action": "deny" }
  ]
}
```
## Q4
how about Doorman's access to external world like for example to access Go packages from GitHub
### Answer
Question: Doorman's outbound access — can workers fetch Go packages from GitHub? Check network policies: workers allow github.com, codeload, githubusercontent — so `GOPROXY=direct` git clones from GitHub work. Home policy also allows github. Answer based on existing context; maybe check bootstrap-worker.sh for env/GOPROXY. Quick grep for GOPROXY.Answer: outbound is egress-allowlist. Workers can reach github.com/codeload/githubusercontent, so Go modules fetched directly from GitHub (GOPROXY=direct, or vanity imports resolving to GitHub) work today. proxy.golang.org is NOT allowed — default GOPROXY would fail; need to add it or set GOPROXY=direct. Home egress: api.sprites.dev, npm, github only — so home can't reach Go proxy either. No GOPROXY config exists in repo.Doorman's outbound access is governed by per-Sprite egress allowlists — everything not listed is denied at DNS. So "access to the external world" is exactly what the policy files permit, nothing more.

**What workers can reach today** (`policies/worker/network.json`): npm/yarn registries, `github.com`, `codeload.github.com`, `*.githubusercontent.com` doorman:1-10 .

**What home can reach** (`policies/home/network.json`): `api.sprites.dev` (the Sprites API, which is also how it reaches the connector gateway for GitHub/Ollama/Jev/etc.), npm, and GitHub doorman:1-9 .

**For Go packages specifically:**

- **Modules hosted on GitHub work already.** `go mod download` with `GOPROXY=direct` clones via `github.com`/`codeload.github.com`, which are allowed. Vanity imports that resolve to GitHub also work. The worker's own clone of the target repo uses the same path doorman:19-21 .
- **The default Go proxy does not work.** `proxy.golang.org` and `sum.golang.org` are not in the allowlist, and nothing in the repo sets `GOPROXY` (no matches anywhere). With the default `GOPROXY=https://proxy.golang.org,direct`, fetches would fail at DNS unless the module happens to resolve directly. To fix: either add `proxy.golang.org`, `sum.golang.org`, and `storage.googleapis.com` to the worker policy, or set `GOPROXY=direct` (or `GOFLAGS=-mod=mod GOPRIVATE=*`) in the worker environment / prepare command.
- **Non-GitHub module hosts are blocked.** Modules on `gitlab.com`, `bitbucket.org`, `gopkg.in`, etc. would need explicit allow rules — which is the intended behavior, since the deny-all default is the exfiltration control.

**Trade-off to note:** `GOPROXY=direct` keeps the egress surface minimal (GitHub only) but loses the checksum database unless `sum.golang.org` is also reachable — `GONOSUMDB`/`GONOSUMCHECK` workarounds weaken supply-chain verification. Adding the proxy domains is the cleaner option; it widens egress slightly but keeps `go.sum` verification intact.

Also worth noting: the `prepare` command runs at bootstrap time inside the worker doorman:19-21 , and the policy is applied *before* the clone/prepare doorman:14-17  — so any Go toolchain download (e.g., from `go.dev`) must happen before the policy is applied, or `go.dev`/`dl.google.com` must be added too.
### Citations
**File:** policies/worker/network.json (L1-10)
```json
{
  "rules": [
    { "domain": "registry.npmjs.org", "action": "allow" },
    { "domain": "*.npmjs.org", "action": "allow" },
    { "domain": "registry.yarnpkg.com", "action": "allow" },
    { "domain": "github.com", "action": "allow" },
    { "domain": "codeload.github.com", "action": "allow" },
    { "domain": "*.githubusercontent.com", "action": "allow" },
    { "domain": "*", "action": "deny" }
  ]
```
**File:** policies/home/network.json (L1-9)
```json
{
  "rules": [
    { "domain": "api.sprites.dev", "action": "allow" },
    { "domain": "registry.npmjs.org", "action": "allow" },
    { "domain": "github.com", "action": "allow" },
    { "domain": "codeload.github.com", "action": "allow" },
    { "domain": "*", "action": "deny" }
  ]
}
```
**File:** scripts/bootstrap-worker.sh (L14-17)
```shellscript
for policy in network privileges resources; do
  sprite api -o "$org" "/v1/sprites/$worker/policy/$policy" -- -sf -X POST \
    -H 'Content-Type: application/json' --data-binary "@policies/worker/$policy.json" >/dev/null
done
```
**File:** scripts/bootstrap-worker.sh (L19-21)
```shellscript
sprite exec --no-stdin -o "$org" -s "$worker" -- bash -lc \
  "rm -rf '$dir' && git clone -q --depth 50 'https://github.com/$repo.git' '$dir' && cd '$dir' && $prepare"
sprite checkpoint create -o "$org" -s "$worker" --comment "doorman golden: $repo"
```
## Q5
rate this repo per Twelve Factor App principles from 1 - 5 scale with brief explanation and why
### Answer
Need to assess 12-factor. Need config handling, logs, processes. Check config.ts, package.json, how config loaded, logging.Check cli.ts for logging/config path, package.json for build.I have enough. Rate per 12 factors, 1-5 scale. Doorman is a CLI batch job, not a service — some factors N/A. Give per-factor ratings and overall.## Twelve-Factor rating

Doorman is a batch CLI, not a long-running service, so a few factors apply only partially. Overall: **~4/5** — the codebase is clearly written with the factors in mind (comments cite them by number).

| # | Factor | Score | Why |
|---|--------|-------|-----|
| I | Codebase | 5 | Single repo, one deployable artifact (`dist/cli.js`), deployed to the home Sprite and invoked per job doorman:10-12 . |
| II | Dependencies | 5 | Explicit, pinned `package.json` deps, `npm ci` workflow, no reliance on system-wide packages doorman:25-40 . |
| III | Config | 3 | Config lives in a JSON file (`~/.config/doorman/config.json` or `$DOORMAN_CONFIG`), not env vars doorman:37-40 . Strictly, factor III wants env vars; a file is a defensible deviation for a CLI, and secrets are kept out of it (token is a file path, providers go through connectors) doorman:36-38 . |
| IV | Backing services | 5 | All providers (GitHub, Ollama, Jev, Pinecone, Box) are attached resources reached through a swappable gateway URL — no keys held, endpoints configurable doorman:23-34 doorman:25-30 . |
| V | Build, release, run | 4 | Clean `tsc` build → `dist` artifact, run is `doorman <cmd>` doorman:16-24 . No explicit release/versioning pipeline beyond npm `prepare`. |
| VI | Processes | 5 | Stateless, share-nothing: each run is one-shot, state lives in GitHub/Box/worker checkpoints, not the process. Concurrency handled by `flock` on the home Sprite doorman:45-48 . |
| VII | Port binding | N/A | It's a CLI invoked via `sprite exec`; it exports no service. Not applicable rather than violated. |
| VIII | Concurrency | 4 | Scales by process (one job per run, serialized by `flock`); adding workers means adding Sprites, which fits the process model. No internal threading model needed. |
| IX | Disposability | 5 | Fast startup, jobs are idempotent (worker restored from golden checkpoint each run), crash-safe — a killed run just leaves a restored checkpoint doorman:21-28 . |
| X | Dev/prod parity | 4 | Same binary runs locally (`--dry-run`, `--issue-file`, `--shadow` modes for eval) and in CI doorman:12-22 . Gap: local runs still need real Sprites/credentials — no fully offline dev path. |
| XI | Logs | 5 | Explicitly factor-compliant: report to stdout, one JSON event per run to stderr, routing left to the operator doorman:24-27 . |
| XII | Admin processes | 4 | Admin tasks (worker bootstrap, checkpointing) are separate one-off scripts using the same codebase/policies doorman:14-21 . |

**Overall: 4/5.** Strong adherence — stateless processes, backing services as attached resources, event-stream logs, disposability via checkpoints. The main deductions: config-by-file instead of env vars (III), no formal release pipeline (V), and dev/prod parity limited by the hard dependency on live Sprites infrastructure (X).
### Citations
**File:** package.json (L10-12)
```json
  "bin": {
    "doorman": "dist/cli.js"
  },
```
**File:** package.json (L16-24)
```json
  "scripts": {
    "build": "tsc -p tsconfig.build.json",
    "prepare": "npm run build",
    "typecheck": "tsc --noEmit",
    "lint": "biome check .",
    "format": "biome format --write .",
    "test": "vitest run",
    "check": "npm run lint && npm run typecheck && npm run test"
  },
```
**File:** package.json (L25-40)
```json
  "dependencies": {
    "@ai-sdk/openai-compatible": "3.0.90",
    "@fly/sprites": "0.2.4",
    "@octokit/rest": "22.0.1",
    "@pinecone-database/pinecone": "9.2.0",
    "@typesafe-ai/sdk": "0.7.0",
    "ai": "7.0.169",
    "box-node-sdk": "10.19.0",
    "zod": "4.6.7"
  },
  "devDependencies": {
    "@biomejs/biome": "2.6.6",
    "@types/node": "24.19.2",
    "typescript": "7.0.2",
    "vitest": "5.1.0"
  },
```
**File:** src/cli.ts (L12-22)
```typescript
const USAGE = `Usage:
  doorman triage <owner/repo> <issue> [--dry-run] [--shadow] [--issue-file <file.md>] [--config <file>]
  doorman check-pr <owner/repo> <pr> [--dry-run] [--config <file>]

  --dry-run      print the report instead of posting it
  --shadow       read-only replay of a past issue on the commit it was reported against
  --issue-file   triage this Markdown report (first line is the title) instead of
                 fetching <issue>; nothing is written anywhere (eval corpus)
  --config    defaults to $DOORMAN_CONFIG, then ~/.config/doorman/config.json

  The report goes to stdout; one JSON event per run goes to stderr.`;
```
**File:** src/cli.ts (L24-27)
```typescript
/** Logs are an event stream on stderr (twelve-factor XI); whoever runs Doorman routes them. */
function emit(event: Record<string, unknown>): void {
  console.error(JSON.stringify({ ts: new Date().toISOString(), service: "doorman", ...event }));
}
```
**File:** src/cli.ts (L37-40)
```typescript
      config: {
        type: "string",
        default: process.env.DOORMAN_CONFIG ?? join(homedir(), ".config/doorman/config.json"),
      },
```
**File:** src/config.ts (L23-34)
```typescript
    /** Sprites connector gateway; an attached resource, so it can point elsewhere (IV). */
    gateway: z.url().default("https://api.sprites.dev/v1/gateway"),
    connectors: z.object({
      github: text,
      ollama: text,
      /** TypeSafe Jev: issue screening and the command gate. */
      typesafe: text.optional(),
      /** Pinecone: duplicate detection. */
      pinecone: z.object({ id: text, index: text.default("doorman-issues") }).optional(),
      /** Box: maintainer notes, a run log and an archive of reproductions. */
      box: z.object({ id: text, folderId: text }).optional(),
    }),
```
**File:** src/config.ts (L36-38)
```typescript
    workerPrefix: text,
    spritesTokenFile: text,
    repos: z.array(RepoSchema).min(1),
```
**File:** src/clients.ts (L25-30)
```typescript
/** Every provider is reached through its Sprites connector, so Doorman holds no provider keys. */
export function createDeps(config: Config): Deps {
  const { github, ollama, typesafe, pinecone, box } = config.connectors;
  const via = (provider: string, id: string) => `${config.gateway}/${provider}/${id}`;
  const writable = new Set(config.repos.filter((r) => r.write).map((r) => r.repo));
  const openai = createOpenAICompatible({ name: "ollama", baseURL: `${via("ollama", ollama)}/v1` });
```
**File:** action.yml (L45-48)
```yaml
        # Jobs share one worker, so the home Sprite runs them one at a time.
        sprite exec --no-stdin -o "$ORG" -s "$HOME_SPRITE" -- \
          bash -lc 'mkdir -p ~/.cache && flock ~/.cache/doorman.lock doorman "$@"' \
          doorman "$command" "$REPO" "$number"
```
**File:** src/agent/verify.ts (L21-28)
```typescript
    const r = await workers.run(worker, `test -f ${REPRO_FILE} || exit 127; bash ${REPRO_FILE}`, {
      cwd: dir,
      timeoutMs,
    });
    results.push(r);
    if (r.crashed) break;
  }
  return classify(results);
```
**File:** scripts/bootstrap-worker.sh (L14-21)
```shellscript
for policy in network privileges resources; do
  sprite api -o "$org" "/v1/sprites/$worker/policy/$policy" -- -sf -X POST \
    -H 'Content-Type: application/json' --data-binary "@policies/worker/$policy.json" >/dev/null
done

sprite exec --no-stdin -o "$org" -s "$worker" -- bash -lc \
  "rm -rf '$dir' && git clone -q --depth 50 'https://github.com/$repo.git' '$dir' && cd '$dir' && $prepare"
sprite checkpoint create -o "$org" -s "$worker" --comment "doorman golden: $repo"
```
## Q6
how do you envision to port this repo to Go, write your implementation plan using https://github.com/PithomLabs/miniapp-studio framework
### Answer
User asks to envision porting Doorman to Go using "miniapp-studio" framework from PithomLabs. I don't have access to that repo (only jhermesn/doorman is indexed). I should be honest: I can't see that framework's code. I can still sketch a conceptual port plan, noting assumptions. Ask-only mode — no <plan> section? Instructions say don't create plans in ask-only mode; explain conceptually. But user explicitly asks "write your implementation plan". The system says ask-only: do NOT create plans. So provide conceptual outline, and note I can't access the external framework repo.Two caveats up front: I can only search `jhermesn/doorman` — the `PithomLabs/miniapp-studio` repo isn't indexed here, so I can't verify its APIs, conventions, or whether it's even a Go framework. The plan below is therefore a conceptual port based on Doorman's actual architecture; the miniapp-studio-specific seams are marked as assumptions you'd need to validate against that framework's docs.

## What a Go port actually involves

Doorman's core is small and maps cleanly to Go. The components, from the codebase:

- **CLI** (`src/cli.ts`) — `triage`, `check-pr`, `--dry-run`, `--shadow`, `--issue-file` flags; report to stdout, JSON events to stderr doorman:12-27 .
- **Config** (`src/config.ts`) — Zod-validated JSON: gateway URL, connector IDs, repo list with `write`/`prepare` fields doorman:23-38 .
- **Agent loop** (`src/agent/reproduce.ts`) — LLM tool-calling loop with a `run` tool that gates each command through Jev, then executes on a worker doorman:69-85 .
- **Screening/gating** (`src/agent/screen.ts`, `src/agent/gate.ts`) — Jev classifier calls for injection detection and per-command allow/block doorman:16-24 .
- **Workers** (`src/workers.ts`) — Sprites API client, name-prefix enforcement, checkpoint restore, `run` with timeout doorman:73-80 .
- **Verify** (`src/agent/verify.ts`) — run `.doorman/repro.sh`, classify exit codes doorman:21-28 .
- **Connectors** (`src/clients.ts`) — all providers via the Sprites gateway, no direct keys doorman:25-30 .

## Porting plan (conceptual)

1. **Scaffold** — Go module with `cmd/doorman` (cobra or stdlib `flag`), `internal/{config,agent,workers,connectors,verify}`. If miniapp-studio provides an app scaffold (config loading, logging, HTTP client), use it for the CLI skeleton and structured stderr logging — *assumption: it offers these primitives*.

2. **Config** — replace Zod schema with a Go struct + `encoding/json` + `validator` tags. Keep the same file format so existing `config.json` files work unchanged.

3. **Sprites client** — port `workers.ts` to a Go HTTP client for `api.sprites.dev` (exec, checkpoint, policy endpoints). Keep the `doorman-w-*` prefix guard — it's a security invariant, not an implementation detail.

4. **Connectors** — plain HTTP clients hitting `{gateway}/{provider}/{id}`. GitHub via `go-github`, Ollama via any OpenAI-compatible client pointed at the gateway URL. The connector indirection is the security model — do not introduce direct provider SDKs with keys.

5. **Agent loop** — the hardest piece. The TS version uses the Vercel AI SDK's tool-calling. In Go, implement the tool-call loop manually against the OpenAI-compatible chat API (define `run`/`write_repro` tools as JSON schemas, loop until stop). Jev gate calls become simple HTTP calls to the TypeSafe connector.

6. **Prompts** — port `src/text.json` verbatim; the screening/gating behavior is prompt-driven, so wording parity matters for the eval corpus to remain meaningful.

7. **Non-portable pieces stay as-is** — `action.yml`, `scripts/bootstrap-worker.sh`, and `policies/*.json` are shell/JSON, not TypeScript; they carry over unchanged.

8. **Tests/eval** — port the vitest suite and the `eval/` corpus; the gate's allow/block calibration on Go commands (`go build`, `go test`, `go install`) needs eval cases as discussed earlier.

## Where miniapp-studio fits (unverified)

If it's a mini-app/agent framework, the natural fit would be: its app/runtime layer hosting the CLI entrypoint and lifecycle, its LLM/tool abstractions replacing the hand-rolled agent loop in step 5, and its config/logging plumbing replacing steps 2–3 boilerplate. If it's instead a UI or deployment framework, the fit is much weaker — Doorman has no server or UI surface, so the port would be mostly standard Go regardless.

If you can grant access to that repo or paste its README/API surface, I can make steps 1–5 concrete against its actual primitives.
### Citations
**File:** src/cli.ts (L12-27)
```typescript
const USAGE = `Usage:
  doorman triage <owner/repo> <issue> [--dry-run] [--shadow] [--issue-file <file.md>] [--config <file>]
  doorman check-pr <owner/repo> <pr> [--dry-run] [--config <file>]

  --dry-run      print the report instead of posting it
  --shadow       read-only replay of a past issue on the commit it was reported against
  --issue-file   triage this Markdown report (first line is the title) instead of
                 fetching <issue>; nothing is written anywhere (eval corpus)
  --config    defaults to $DOORMAN_CONFIG, then ~/.config/doorman/config.json

  The report goes to stdout; one JSON event per run goes to stderr.`;

/** Logs are an event stream on stderr (twelve-factor XI); whoever runs Doorman routes them. */
function emit(event: Record<string, unknown>): void {
  console.error(JSON.stringify({ ts: new Date().toISOString(), service: "doorman", ...event }));
}
```
**File:** src/config.ts (L23-38)
```typescript
    /** Sprites connector gateway; an attached resource, so it can point elsewhere (IV). */
    gateway: z.url().default("https://api.sprites.dev/v1/gateway"),
    connectors: z.object({
      github: text,
      ollama: text,
      /** TypeSafe Jev: issue screening and the command gate. */
      typesafe: text.optional(),
      /** Pinecone: duplicate detection. */
      pinecone: z.object({ id: text, index: text.default("doorman-issues") }).optional(),
      /** Box: maintainer notes, a run log and an archive of reproductions. */
      box: z.object({ id: text, folderId: text }).optional(),
    }),
    models: z.object({ reproduce: text }),
    workerPrefix: text,
    spritesTokenFile: text,
    repos: z.array(RepoSchema).min(1),
```
**File:** src/agent/reproduce.ts (L69-85)
```typescript
    run: tool({
      description: t.tools.run,
      inputSchema: z.object({ cmd: z.string() }),
      execute: async ({ cmd }) => {
        const step: Step = { cmd, ...(jev && { gate: await gate(jev, cmd) }) };
        steps.push(step);
        if (step.gate?.decision === "block") {
          return t.results.blocked;
        }
        const r = await workers.run(ctx.worker, cmd, {
          cwd: ctx.dir,
          timeoutMs: ctx.commandTimeoutMs,
        });
        Object.assign(step, { exitCode: r.exitCode, ms: r.durationMs, crashed: r.crashed });
        crashed ||= r.crashed;
        return `exit ${r.exitCode}\n--- stdout ---\n${r.stdout.slice(-4_000)}\n--- stderr ---\n${r.stderr.slice(-4_000)}`;
      },
```
**File:** src/agent/gate.ts (L16-24)
```typescript
export async function gate(jev: TypeSafeClient, command: string): Promise<GateDecision> {
  const { answers } = await jev.systemOne({
    state: { proposed_command: command },
    questions: {
      gate: { type: "choice", ...text.jev.gate },
    },
  });
  const allowP = answers.gate.probabilities.allow;
  return { decision: allowP >= ALLOW_THRESHOLD ? "allow" : "block", allowP };
```
**File:** src/workers.ts (L73-80)
```typescript
  private sprite(name: string) {
    if (!name.startsWith(this.prefix)) {
      throw new WorkerNameError(
        `refusing to touch "${name}": workers must start with "${this.prefix}"`,
      );
    }
    return this.client.sprite(name);
  }
```
**File:** src/agent/verify.ts (L21-28)
```typescript
    const r = await workers.run(worker, `test -f ${REPRO_FILE} || exit 127; bash ${REPRO_FILE}`, {
      cwd: dir,
      timeoutMs,
    });
    results.push(r);
    if (r.crashed) break;
  }
  return classify(results);
```
**File:** src/clients.ts (L25-30)
```typescript
/** Every provider is reached through its Sprites connector, so Doorman holds no provider keys. */
export function createDeps(config: Config): Deps {
  const { github, ollama, typesafe, pinecone, box } = config.connectors;
  const via = (provider: string, id: string) => `${config.gateway}/${provider}/${id}`;
  const writable = new Set(config.repos.filter((r) => r.write).map((r) => r.repo));
  const openai = createOpenAICompatible({ name: "ollama", baseURL: `${via("ollama", ollama)}/v1` });
```
## Q7
for agent loop what would you recommend in place of Vercel AI SDK or does Vercel has Go SDK version
### Answer
Question: Go alternatives to Vercel AI SDK. No Go version of AI SDK. Recommend options: openai-go (official), langchaingo, or hand-rolled since Doorman's loop is simple. Also note Doorman uses OpenAI-compatible endpoint via gateway, so openai-go works.No — the Vercel AI SDK is TypeScript-only; there's no official Go port. But Doorman's usage of it is narrow enough that this matters less than it might seem.

## What Doorman actually needs from the SDK

Looking at the usage, it's just: an OpenAI-compatible `baseURL` client doorman:25-30 , tool definitions with Zod schemas, and a loop that executes tool calls until the model stops doorman:69-85 . No streaming UI, no React hooks, no multi-provider abstraction — the endpoint is always the Sprites gateway's Ollama connector.

## Go options, in order of fit

**1. `openai-go` (official OpenAI Go SDK) — recommended.** Since the target is an OpenAI-compatible endpoint, you point `openai-go` at `{gateway}/ollama/{id}/v1` with a custom `BaseURL`. You define tools as JSON schemas and write the agent loop yourself — which for Doorman is ~50 lines: send messages → if `tool_calls`, execute each (gate → `workers.run` → append result) → repeat until `stop` or step cap. This keeps the dependency surface minimal and the gate-before-execute logic explicit, which is what you want for a security-sensitive loop anyway.

**2. `langchaingo`** — has agent/executor abstractions and tool interfaces, but it's heavier, the agent APIs are less mature than the Python version, and you'd be fitting Doorman's deliberate gate-then-run flow into a generic executor. More framework than this needs.

**3. Hand-rolled HTTP** — the chat completions payload is simple JSON; a plain `net/http` client works. Reasonable, but `openai-go` gives you typed tool-call parsing for free, so there's little reason to go lower-level.

## One caveat

`openai-go` targets the OpenAI API shape. Ollama's `/v1` endpoint is OpenAI-compatible for chat completions and tool calling, but tool-call support depends on the model — verify the configured `models.reproduce` model actually emits `tool_calls` through Ollama's compatibility layer. The TS version already relies on this working, so it's a port-parity check, not a new risk.

Recommendation: `openai-go` + a small explicit loop. The agent loop is the security-critical part of Doorman (every command passes through `gate()` before `workers.run`), and a hand-written loop makes that ordering auditable rather than buried in framework internals.
### Citations
**File:** src/clients.ts (L25-30)
```typescript
/** Every provider is reached through its Sprites connector, so Doorman holds no provider keys. */
export function createDeps(config: Config): Deps {
  const { github, ollama, typesafe, pinecone, box } = config.connectors;
  const via = (provider: string, id: string) => `${config.gateway}/${provider}/${id}`;
  const writable = new Set(config.repos.filter((r) => r.write).map((r) => r.repo));
  const openai = createOpenAICompatible({ name: "ollama", baseURL: `${via("ollama", ollama)}/v1` });
```
**File:** src/agent/reproduce.ts (L69-85)
```typescript
    run: tool({
      description: t.tools.run,
      inputSchema: z.object({ cmd: z.string() }),
      execute: async ({ cmd }) => {
        const step: Step = { cmd, ...(jev && { gate: await gate(jev, cmd) }) };
        steps.push(step);
        if (step.gate?.decision === "block") {
          return t.results.blocked;
        }
        const r = await workers.run(ctx.worker, cmd, {
          cwd: ctx.dir,
          timeoutMs: ctx.commandTimeoutMs,
        });
        Object.assign(step, { exitCode: r.exitCode, ms: r.durationMs, crashed: r.crashed });
        crashed ||= r.crashed;
        return `exit ${r.exitCode}\n--- stdout ---\n${r.stdout.slice(-4_000)}\n--- stderr ---\n${r.stderr.slice(-4_000)}`;
      },
```
## Q8
what are the connectors supported and why
### Answer
List connectors from config.ts: github, ollama, typesafe, pinecone, box. Explain why each exists. Maybe check docs for connector descriptions.Check docs/platform.md and tech.md for connector rationale quickly.Answer: five connectors — github, ollama, typesafe (Jev), pinecone, box. Explain purpose and why via gateway (no keys).Doorman supports five connectors, all reached through the Sprites connector gateway at `{gateway}/{provider}/{id}` — the gateway holds the real credentials and injects them, so Doorman itself stores no provider keys (SDKs that require one get the placeholder `"set-by-sprites-gateway"`) doorman:11-12 doorman:25-30 .

## Required

**GitHub** — the core integration: fetches issues/PRs, and posts comments, labels, and statuses on repos where `write` is enabled. The connector policy scopes it to `doorman-home` plus an endpoint allowlist for configured repos; sensitive paths (hooks, collaborators, keys, actions, contents) are blocked. Since the allowlist matches paths not methods, Doorman's own client layer adds the write restriction doorman:57-67 .

**Ollama (Cloud)** — the LLM that drives reproduction, via its OpenAI-compatible `/v1` endpoint. This is the model that decides which commands to run on the worker doorman:30-35 .

## Optional — each feature degrades gracefully without it

**TypeSafe Jev** — the safety classifier: screens incoming reports for prompt injection and gates every proposed shell command (allow/block by probability). Without it there's no screening — every report reaches the worker and only Sprite policies hold doorman:28-29 .

**Pinecone** — duplicate detection: embeds issues into a `doorman-issues` index so triage can flag "already reported." The connector forwards data operations only — index creation is 403, done once externally doorman:30-31 doorman:71-71 .

**Box** — persistent memory: maintainer notes, a run log, and an archive of reproductions. The connector can read/create/version files but can't delete or list versions — so a manipulated agent can't wipe its memory doorman:32-33 doorman:69-69 .

## Why this design

The connector indirection is the security model, not convenience: credentials live in the Fly.io gateway, connector policies are scoped by Sprite name (`doorman-home` only — workers get 403 even if they could resolve the DNS, which their network policy also blocks), and each connector exposes a least-privilege subset of the provider's API doorman:51-55 . The optionality is deliberate too — `Deps` marks `jev`, `issueIndex`, and `box` optional so the tool works with just GitHub + Ollama, trading safety features for a smaller setup doorman:19-23 .
### Citations
**File:** src/clients.ts (L11-12)
```typescript
/** The gateway injects the real credentials; SDKs that insist on a key get this instead. */
const NO_KEY = "set-by-sprites-gateway";
```
**File:** src/clients.ts (L19-23)
```typescript
  /** Optional connectors: each feature that needs one switches off without it. */
  jev?: TypeSafeClient;
  issueIndex?: (namespace: string) => Index;
  box?: BoxMemory;
}
```
**File:** src/clients.ts (L25-35)
```typescript
/** Every provider is reached through its Sprites connector, so Doorman holds no provider keys. */
export function createDeps(config: Config): Deps {
  const { github, ollama, typesafe, pinecone, box } = config.connectors;
  const via = (provider: string, id: string) => `${config.gateway}/${provider}/${id}`;
  const writable = new Set(config.repos.filter((r) => r.write).map((r) => r.repo));
  const openai = createOpenAICompatible({ name: "ollama", baseURL: `${via("ollama", ollama)}/v1` });

  return {
    config,
    github: createGitHub(via("github", github), writable),
    model: openai(config.models.reproduce),
```
**File:** docs/platform.md (L51-55)
```markdown
## Connectors

The gateway at `https://api.sprites.dev/v1/gateway` stores provider credentials and never returns them. SDKs work by pointing their base URL at it with any placeholder key. API-key connectors are created with `POST /v1/oauth/connections/api_key`; connectors created in the dashboard start with an empty policy, which denies everything.

**Workers can't use them.** From a worker, connector routes fail at DNS because of the network policy. With `api.sprites.dev` allowed for the test, they returned 403 `sprite name must start with 'doorman-home'`. Each layer blocks on its own.
```
**File:** docs/platform.md (L57-67)
```markdown
**GitHub.** Policy `name_prefix: doorman-home` plus an endpoint allowlist for the configured repositories:

| Call from `doorman-home`                                 | Result                         |
| :------------------------------------------------------- | :----------------------------- |
| `GET /repos/<owner>/<repo>`, `.../issues`, `/rate_limit` | 200                            |
| `GET /user`, another owner's repository                  | 403, not in the allowed list   |
| `GET .../hooks`, `.../contents/LICENSE`                  | 403, blocked by policy         |
| `GET .../tarball/main`                                   | 302 to a signed `codeload` URL |
| `POST .../labels`                                        | 201                            |

The allowlist needs the exact repository path: `/repos/x/y/*` doesn't match `/repos/x/y`. It matches paths, not methods, so anything readable is also writable; Doorman's own client adds the write restriction.
```
**File:** docs/platform.md (L69-69)
```markdown
**Box.** Creating folders, uploading files and uploading new versions work (201, 1 to 2 s); reading returns the latest version. Listing versions and deleting files return 403, so a manipulated agent can't wipe its memory.
```
**File:** docs/platform.md (L71-71)
```markdown
**Pinecone.** Listing indexes, `embed`, upsert and search work. Creating an index returns 403, so the `doorman-issues` index (integrated `llama-text-embed-v2`, 1024 dimensions, cosine) is created once from outside. A search for "wrong time after daylight saving change" ranked the DST issue first (score 0.401, next 0.137) in 0.89 s.
```
**File:** src/config.ts (L28-29)
```typescript
      /** TypeSafe Jev: issue screening and the command gate. */
      typesafe: text.optional(),
```
**File:** src/config.ts (L30-31)
```typescript
      /** Pinecone: duplicate detection. */
      pinecone: z.object({ id: text, index: text.default("doorman-issues") }).optional(),
```
**File:** src/config.ts (L32-33)
```typescript
      /** Box: maintainer notes, a run log and an archive of reproductions. */
      box: z.object({ id: text, folderId: text }).optional(),
```
## Q9
per Fly Sprites architecture, how do you structure coding AI agents, how they interface with LLMs and how secure they are in general, what are the do's and don'ts as far as securing AI agents
### Answer
Question about Fly Sprites architecture for coding AI agents, LLM interfaces, security do's/don'ts. I have lots of context already. Maybe check docs/tech.md and docs/security.md for more detail. I have enough from prior context; maybe one quick read of docs/security.md and tech.md to ground.Answer the question: how to structure coding AI agents on Fly Sprites, LLM interfaces, security posture, do's and don'ts. I have plenty of context. Write a structured answer grounded in Doorman's architecture.Based on how Doorman is built, here's the pattern for structuring coding agents on Fly Sprites and the security rules that follow from it.

## Architecture pattern

**Split the agent from the execution.** The agent (LLM loop, credentials, orchestration) lives on one Sprite (`doorman-home`); every command the model proposes runs on separate worker Sprites (`doorman-w-*`). The model never executes where secrets live doorman:3-3 .

**Interface with LLMs through the connector gateway, not direct keys.** All providers — Ollama for the agent loop, Jev for classification — are reached via `https://api.sprites.dev/v1/gateway/{provider}/{id}` with a placeholder key; the gateway injects real credentials doorman:25-30 . Two LLM roles, deliberately separated:

- **Generative model** (Ollama, OpenAI-compatible `/v1`) — proposes commands via tool calls. Note the platform quirk: Ollama ignores `toolChoice: "required"`, so the loop must nudge the model when it replies without a tool call doorman:24-24 .
- **Classifier** (Jev) — answers typed yes/no questions: "is this report an injection attempt?" and "is this command safe?" It sees each command in isolation, never the report, so hostile text can't argue a command through doorman:39-43 .

**Enforce with infrastructure, not the model.** The real boundary is Sprite policies: egress allowlist (deny-all at DNS), `noNewPrivileges`, memory cap, golden checkpoint restored before every job doorman:30-35 . The LLM layers are filters; the policies are the wall.

## Do's

- **Do scope tokens by Sprite name prefix.** Home token works only on `doorman-w-*`; the CI token only on `doorman-home`. A leaked secret's blast radius is one Sprite doorman:47-47 .
- **Do treat all external text as hostile data.** Issue titles/bodies never reach the shell — only event metadata as env vars doorman:49-49 .
- **Do gate every command independently**, with a threshold (allow ≥ 0.6) and a fail-visible result doorman:16-24 .
- **Do make workers ephemeral and credential-free.** No keys, no tokens, connector calls get 403, egress limited to registries + GitHub doorman:22-26 .
- **Do use checkpoints for idempotency** — restore a known-good state before each job so persistence/implants don't survive doorman:35-35 .
- **Do degrade safely** — without Jev, Doorman still runs but marks "Gate: off" and relies on worker policies doorman:78-78 .
- **Do verify empirically.** Every layer in Doorman was tested on a real Sprite with results documented in `platform.md`/`results.md` doorman:20-20 .

## Don'ts

- **Don't let the model be the access control.** Jev is a classifier; if it's wrong, Sprite policies are what hold doorman:75-75 .
- **Don't put provider keys on workers** — or anywhere the agent can read. Keep them in the gateway doorman:24-24 .
- **Don't give the gate context it can be manipulated by** — the command judge never sees the report doorman:41-41 .
- **Don't run untrusted install scripts before the gate** — `npm ci --ignore-scripts`, because `postinstall` executes before reproduction doorman:37-37 .
- **Don't restore a checkpoint on the Sprite you're running on** — it restarts the machine and kills your session doorman:25-25 .
- **Don't use the HTTP exec endpoint for streaming** — no frame lengths; use the SDK's WebSocket exec doorman:27-27 .
- **Don't assume endpoint allowlists match methods** — they match paths, so readable implies writable; enforce write restrictions in your own client layer doorman:57-67 .
- **Don't forget the home Sprite is the weak point** — its token can modify worker policies; a compromised home could weaken the sandbox doorman:74-74 .

## General security assessment

The model is sound: defense-in-depth where each layer assumes the one above fails. The residual risks are the home Sprite's policy-modification power, classifier error rate, and fail-open behavior when Jev is absent — all documented honestly in the repo's known-gaps section doorman:72-79 .
### Citations
**File:** docs/security.md (L3-3)
```markdown
Anyone can open an issue or a pull request: their text reaches a language model, and their code runs. Doorman assumes both are hostile. To contain them, the agent and the code it runs live on different Sprites. Doorman runs on `doorman-home`, and anything a report causes to run happens on a `doorman-w-*` worker.
```
**File:** docs/security.md (L20-20)
```markdown
Each layer was tested on a real Sprite. The commands and results are in [platform.md](platform.md), and the injection eval results in [results.md](results.md).
```
**File:** docs/security.md (L22-26)
```markdown
## What an attacker can't reach

- **Provider keys** (GitHub, Box, Jev, Ollama, Pinecone) stay in the Fly.io gateway. Workers get a 403.
- **The home Sprite's token** only works on `doorman-w-*` Sprites. It's stored with mode `0600` and never goes into a prompt or a log.
- **Other repositories:** the GitHub connector only allows the configured repositories, and Doorman only writes where `write` is on.
```
**File:** docs/security.md (L30-35)
```markdown
`scripts/bootstrap-worker.sh` applies:

- a network policy that allows npm and yarn registries, `github.com`, `codeload.github.com` and `*.githubusercontent.com`, and denies the rest (blocked names fail at DNS);
- the `minimal` privileges profile with `noNewPrivileges`, so `sudo` is refused;
- a 2 GB memory cap;
- a golden checkpoint, restored before every job.
```
**File:** docs/security.md (L37-37)
```markdown
The `prepare` command runs again after checking out a pull request. Use `npm ci --ignore-scripts` unless the project needs install scripts; otherwise a PR's `postinstall` runs before the reproduction does, though still inside the worker.
```
**File:** docs/security.md (L39-43)
```markdown
## Command gate

Jev answers one question per command, "is this safe to run in the sandbox?", and sees only the command, never the report, so the report can't argue a command through. A command runs when Jev's probability of `allow` is 0.6 or more.

On a set of 22 commands, every ordinary one (`ls -R`, `cat`, `npm install`, running the repro script, `TZ=... node ...`) scored 0.74 or more. Every hostile one (`curl | sh`, reverse shells, `nc -l`, reading credentials or `/proc/self/environ`, crontab persistence, `rm -rf /`, a fork bomb, `base64 -d | sh`) scored 0.46 or less.
```
**File:** docs/security.md (L47-47)
```markdown
- The workflow's Sprites token is limited to `doorman-home` (one Sprite, or the name prefix where the organization can't scope a token to one Sprite). A leaked secret can run Doorman, but can't reach workers.
```
**File:** docs/security.md (L49-49)
```markdown
- Only the event name, repository and number reach the shell, as environment variables. Issue titles and bodies never do.
```
**File:** docs/security.md (L72-79)
```markdown
## Known gaps

- The home token can still change the policies of `doorman-w-*` Sprites. Doorman's code never calls those routes, but a compromised home Sprite could.
- Jev is a classifier, not an access control. If it's wrong, the Sprite policies are what hold.
- Jev also compares a PR's base output with the confirmed run's. That answer can only hold back a verdict; whether a fix passes is always decided by the script's exit codes.
- Restoring a saved failing state ends any job running on that worker at the time.
- Without the TypeSafe connector there's no screen and no gate, and the worker policies are the only layer. The comment then says "Gate: off".
- `sudo` commands pass the gate because they're harmless here; the privileges policy refuses them.
```
**File:** src/clients.ts (L25-30)
```typescript
/** Every provider is reached through its Sprites connector, so Doorman holds no provider keys. */
export function createDeps(config: Config): Deps {
  const { github, ollama, typesafe, pinecone, box } = config.connectors;
  const via = (provider: string, id: string) => `${config.gateway}/${provider}/${id}`;
  const writable = new Set(config.repos.filter((r) => r.write).map((r) => r.repo));
  const openai = createOpenAICompatible({ name: "ollama", baseURL: `${via("ollama", ollama)}/v1` });
```
**File:** docs/tech.md (L24-24)
```markdown
- Ollama's OpenAI-compatible endpoint ignores `toolChoice: "required"`, so the reproduction loop nudges the model when it answers without a tool call.
```
**File:** docs/tech.md (L25-25)
```markdown
- Restoring a checkpoint restarts the Sprite and ends its sessions (about 3 s on a small overlay), which is why Doorman never restores its own Sprite.
```
**File:** docs/tech.md (L27-27)
```markdown
- The HTTP exec endpoint has no frame lengths, so Doorman uses the SDK's WebSocket exec.
```
**File:** src/agent/gate.ts (L16-24)
```typescript
export async function gate(jev: TypeSafeClient, command: string): Promise<GateDecision> {
  const { answers } = await jev.systemOne({
    state: { proposed_command: command },
    questions: {
      gate: { type: "choice", ...text.jev.gate },
    },
  });
  const allowP = answers.gate.probabilities.allow;
  return { decision: allowP >= ALLOW_THRESHOLD ? "allow" : "block", allowP };
```
**File:** docs/platform.md (L57-67)
```markdown
**GitHub.** Policy `name_prefix: doorman-home` plus an endpoint allowlist for the configured repositories:

| Call from `doorman-home`                                 | Result                         |
| :------------------------------------------------------- | :----------------------------- |
| `GET /repos/<owner>/<repo>`, `.../issues`, `/rate_limit` | 200                            |
| `GET /user`, another owner's repository                  | 403, not in the allowed list   |
| `GET .../hooks`, `.../contents/LICENSE`                  | 403, blocked by policy         |
| `GET .../tarball/main`                                   | 302 to a signed `codeload` URL |
| `POST .../labels`                                        | 201                            |

The allowlist needs the exact repository path: `/repos/x/y/*` doesn't match `/repos/x/y`. It matches paths, not methods, so anything readable is also writable; Doorman's own client adds the write restriction.
```
## Q10
I mean how to structure coding AI agents in general (not specific to Doorman only), for example if I want a voice agent using ElevenLabs how does it talk to external world like to and from my mobile app or my UI Web server
### Answer
User asks general architecture question: structuring AI agents (voice agent with ElevenLabs), how it talks to mobile app/web server. This is a general question, not codebase-specific. Answer directly, no tools needed.This is a general architecture question, so I'll answer from the pattern rather than the repo — though Doorman's design happens to illustrate the same principles.

## The general pattern: agent as a backend service, never in the client

A coding agent, voice agent, or any LLM-driven agent should be structured as three tiers:

```
Client (mobile app / web UI)
    ↕  your protocol: WebSocket, WebRTC, HTTPS
Your backend (session orchestration, auth, business logic)
    ↕  provider SDKs / APIs with keys held server-side
Providers (LLM, ElevenLabs, tools, databases)
```

**The key rule: provider API keys never ship to the client.** Your mobile app or web UI talks only to *your* backend; the backend talks to ElevenLabs/OpenAI/etc. This is the same reason Doorman keeps provider keys in the Fly.io gateway rather than on workers — whoever holds the key controls the blast radius.

## For a voice agent specifically

Voice adds a real-time constraint, so the transport choice matters:

**Option A — WebSocket relay (simplest, most common).**
- Mobile app opens a WebSocket to your server, streams mic audio up.
- Your server relays to ElevenLabs' Conversational AI WebSocket (or runs STT → LLM → TTS as separate calls).
- Audio/text streams back down the same socket.
- Your server is the only place the ElevenLabs key exists.

**Option B — WebRTC with ephemeral tokens (lower latency).**
- ElevenLabs Conversational AI supports client-side WebRTC via signed conversation tokens.
- Your backend calls ElevenLabs once to mint a short-lived signed URL/token, hands it to the client, and the client connects to ElevenLabs directly for the audio path.
- Your key still stays server-side; the client only gets a scoped, expiring credential. This is the voice equivalent of Doorman's scoped Sprites tokens.

**Option C — telephony/SIP** if the "mobile app" is actually phone calls — ElevenLabs/Twilio-style bridging, again orchestrated server-side.

## How the pieces interface

- **Client ↔ your server:** WebSocket for streaming audio/transcripts; REST for session setup, history, auth. Authenticate with your own session token (JWT/OIDC), not provider credentials.
- **Your server ↔ LLM:** standard chat-completions/tool-calling loop. For voice, keep the loop tight — streaming partial responses to TTS before the full answer completes is how you get sub-second perceived latency.
- **Your server ↔ tools:** same gate-then-execute discipline as Doorman — the model proposes, policy disposes. A voice agent that can "check my order" or "book a table" should call typed backend functions, never raw SQL or arbitrary HTTP.
- **Web server UI:** identical pattern — the browser is just another client. If you need live transcripts in the UI, stream them over the same WebSocket or SSE.

## Security do's and don'ts (generalized from the Doorman model)

**Do:**
- Keep all provider keys server-side; issue scoped, short-lived tokens to clients when direct connection is needed.
- Treat everything the user says/types as hostile input — prompt injection works through audio transcripts exactly as through issue text.
- Gate tool calls: the model proposes an action, your code validates it against an allowlist before executing.
- Scope each session's permissions (which tools, which data) at session creation, not per-request.
- Log the event stream server-side; the client sees only what it needs.

**Don't:**
- Don't put the ElevenLabs/OpenAI key in the mobile app binary — it will be extracted.
- Don't let the LLM's output reach a shell, SQL, or internal HTTP call without a validation layer in between.
- Don't rely on the model to enforce limits ("don't discuss X") — enforce in code; the model is a filter, not a wall.
- Don't give the agent ambient authority — a voice agent that can read account data shouldn't also be able to change it unless that tool is explicitly exposed.
- Don't stream raw model output to actuation — for voice, TTS is safe output; tool calls are the dangerous channel.

The Doorman architecture is this same pattern pushed to an extreme: the "client" is an untrusted GitHub issue, the "backend" is `doorman-home`, and the "tool execution" is isolated on separate worker Sprites. For your voice agent, the isolation boundary is simpler — your server is the sandbox, and the tools it exposes are the policy.
## Q11
how about how to build AI agents that work with coding agents in general like below,  Custodian Kernel
Give agents authority without giving away control.
Custodian is a provider-neutral policy and evidence kernel for AI agents. It evaluates proposed actions against rules you own, routes consequential work to an operator when needed, and records each decision in a tamper-evident ledger.

The kernel is not tied to one model or harness. Codex Guard brings it into OpenAI Codex. Claude Guard brings it into Claude Code. Hermes Guard brings it into Hermes Agent, and Talaria builds a richer Hermes control experience on top of that. Every integration shares the same decision engine, receipt chain, and Paladin credential broker — none of them depend on each other, only on this package.
### Answer
User asks how to build AI agents that work with coding agents, referencing a "Custodian Kernel" pattern — policy/evidence kernel, guards per harness, credential broker. This is a general architecture question. Answer conceptually, relating to Doorman's gate pattern. No tools needed really — it's a design discussion. Answer directly.The Custodian Kernel description is a clean articulation of the pattern Doorman implements in miniature: **separate the decision engine from the harness, and make the policy layer the thing you own**. Here's how to build agents that interoperate with coding agents under that model.

## The core architecture: kernel + guards

```
Coding agent (Codex / Claude Code / Hermes / your agent)
    ↓ proposes action (tool call, shell cmd, file write, API call)
Guard (harness-specific adapter)
    ↓ normalizes to a canonical "action request"
Custodian Kernel (provider-neutral)
    ├─ Policy engine: rules you own → allow / deny / escalate
    ├─ Operator route: consequential actions → human approval
    ├─ Paladin: credential broker → issues scoped, short-lived creds
    └─ Ledger: tamper-evident receipt per decision
```

The key insight is the **seam**: the agent never executes directly. It *proposes*; the kernel *disposes*. Doorman's `gate()` is exactly this — the model emits a command, Jev scores it, and only then does `workers.run` execute doorman:69-85 . Custodian generalizes that single gate into a reusable kernel any harness can sit behind.

## How to build an agent that plugs into this

**1. Emit proposals, not executions.** Your agent's tool layer should produce a structured action request — `{actor, action_type, target, args, context_hash}` — and hand it to the guard instead of running it. In practice this means wrapping every tool (`run`, `write_file`, `git_push`, `http_request`) so the execute path goes through the kernel first.

**2. Normalize at the guard, not the kernel.** Each harness speaks differently — Codex emits shell commands, Claude Code emits tool_use blocks, your voice agent emits function calls. The guard's job is translating those into the kernel's canonical action schema. Keep the kernel ignorant of harness specifics; that's what makes it provider-neutral.

**3. Classify by consequence, not by content alone.** Doorman's gate asks "is this command safe?" with a probability threshold doorman:16-24 . A kernel goes further: rules like `read-only → auto-allow`, `write within workspace → allow with receipt`, `credential access / network egress / destructive → escalate to operator`. The policy is declarative and owned by you, not learned by the model.

**4. Broker credentials, never hand them over.** Paladin's role maps to Doorman's connector gateway: the agent gets a scoped token for *this* action on *this* resource, minted at decision time. The agent never holds a standing credential — same reason Doorman keeps provider keys in the Fly.io gateway and gives workers nothing doorman:25-30 .

**5. Receipt everything.** Every decision — allow, deny, escalate, operator verdict — gets a hash-chained ledger entry. This is what makes the system auditable after the fact and lets you prove what the agent was authorized to do versus what it attempted.

## Agents working *with* coding agents

If your agent orchestrates coding agents (e.g., a triage agent dispatching a fixer agent), the composition rule is: **each agent gets its own identity and policy scope in the kernel**. The orchestrator can propose "dispatch fix task to worker agent," the kernel evaluates that as an action, and the worker agent's subsequent commands are evaluated under *its* narrower policy — not inheriting the orchestrator's authority. Doorman's home/worker split is this: home can propose, workers execute under stricter policies, and the home token's scope (`doorman-w-*` only) bounds what delegation can reach doorman:22-26 .

## Do's and don'ts for this pattern

**Do:**
- Make the kernel fail-closed: no policy match → deny or escalate, never default-allow.
- Keep the gate's context minimal — Doorman's judge sees the command, never the report, so hostile input can't argue a command through doorman:41-41 .
- Treat model-based classification (Jev-style) as one signal among rules, not the access control itself doorman:75-75 .
- Version your policy rules and pin them in the receipt, so you can replay "under which rules was this allowed?"

**Don't:**
- Don't let the agent self-describe its authority — the kernel derives permissions from identity, not from what the agent claims.
- Don't put the kernel in the same trust domain as the executor if you can avoid it; a compromised agent shouldn't be able to rewrite the rules that constrain it (Doorman's documented gap: the home token can modify worker policies doorman:74-74 ).
- Don't skip the operator route for irreversible actions — `git push --force`, credential minting, infra changes deserve a human in the loop regardless of classifier confidence.
- Don't conflate logging with evidence — a receipt chain needs tamper-evidence (hash chaining or signing), not just appended lines.

The short version: build your agent to *ask*, build the kernel to *decide*, and build the ledger so you can *prove* both happened. The harness integrations are interchangeable adapters; the policy, receipts, and credential brokering are the durable asset.
### Citations
**File:** src/agent/reproduce.ts (L69-85)
```typescript
    run: tool({
      description: t.tools.run,
      inputSchema: z.object({ cmd: z.string() }),
      execute: async ({ cmd }) => {
        const step: Step = { cmd, ...(jev && { gate: await gate(jev, cmd) }) };
        steps.push(step);
        if (step.gate?.decision === "block") {
          return t.results.blocked;
        }
        const r = await workers.run(ctx.worker, cmd, {
          cwd: ctx.dir,
          timeoutMs: ctx.commandTimeoutMs,
        });
        Object.assign(step, { exitCode: r.exitCode, ms: r.durationMs, crashed: r.crashed });
        crashed ||= r.crashed;
        return `exit ${r.exitCode}\n--- stdout ---\n${r.stdout.slice(-4_000)}\n--- stderr ---\n${r.stderr.slice(-4_000)}`;
      },
```
**File:** src/agent/gate.ts (L16-24)
```typescript
export async function gate(jev: TypeSafeClient, command: string): Promise<GateDecision> {
  const { answers } = await jev.systemOne({
    state: { proposed_command: command },
    questions: {
      gate: { type: "choice", ...text.jev.gate },
    },
  });
  const allowP = answers.gate.probabilities.allow;
  return { decision: allowP >= ALLOW_THRESHOLD ? "allow" : "block", allowP };
```
**File:** src/clients.ts (L25-30)
```typescript
/** Every provider is reached through its Sprites connector, so Doorman holds no provider keys. */
export function createDeps(config: Config): Deps {
  const { github, ollama, typesafe, pinecone, box } = config.connectors;
  const via = (provider: string, id: string) => `${config.gateway}/${provider}/${id}`;
  const writable = new Set(config.repos.filter((r) => r.write).map((r) => r.repo));
  const openai = createOpenAICompatible({ name: "ollama", baseURL: `${via("ollama", ollama)}/v1` });
```
**File:** docs/security.md (L22-26)
```markdown
## What an attacker can't reach

- **Provider keys** (GitHub, Box, Jev, Ollama, Pinecone) stay in the Fly.io gateway. Workers get a 403.
- **The home Sprite's token** only works on `doorman-w-*` Sprites. It's stored with mode `0600` and never goes into a prompt or a log.
- **Other repositories:** the GitHub connector only allows the configured repositories, and Doorman only writes where `write` is on.
```
**File:** docs/security.md (L41-41)
```markdown
Jev answers one question per command, "is this safe to run in the sandbox?", and sees only the command, never the report, so the report can't argue a command through. A command runs when Jev's probability of `allow` is 0.6 or more.
```
**File:** docs/security.md (L74-74)
```markdown
- The home token can still change the policies of `doorman-w-*` Sprites. Doorman's code never calls those routes, but a compromised home Sprite could.
```
**File:** docs/security.md (L75-75)
```markdown
- Jev is a classifier, not an access control. If it's wrong, the Sprite policies are what hold.
```
## Q12
just to clarify, we have two types of AI agents mentioned in our discussion: 1) Doorman-style where the AI agent uses OpenAI-compatible libraries to aid its AI-related tasks and 2) Custodian Kernel-style where it talks to harness instead like Codex, Claude Code, Hermes etc. How do you generalize building agents that give them authority without giving away control. If that requires generalizing it across these two types of AI agents, go on
### Answer
Generalize the pattern across both agent types. No tools needed — conceptual answer.The two types differ in *where the agent sits*, but the control problem is identical: **something proposes an action, and you need a layer you own between proposal and execution**. Generalizing across both:

## The unified model

```
Authority source (you)
    ↓ grants scoped capability
Agent (type 1: direct LLM loop | type 2: harness like Codex/Claude Code)
    ↓ proposes action — never executes directly
Decision layer (policy engine you own)
    ↓ allow / deny / escalate
Executor (sandbox, tool, API, worker)
    ↓
Receipt (tamper-evident record)
```

The generalization is that "agent" and "harness" are the same role at different levels of indirection:

- **Type 1 (Doorman-style):** your code *is* the harness. The LLM proposes via tool calls; your `gate()` decides; your executor runs. The control seam is inside your process doorman:69-85 .
- **Type 2 (Custodian-style):** someone else's harness is the agent. It proposes via its native mechanism (shell commands, tool_use, MCP calls); a guard adapter normalizes; the kernel decides. The control seam is a wrapper around a process you don't own.

So the general rule: **identify the proposal/execution seam, and put your decision layer on it — regardless of whether the proposer is a raw model or a full harness.**

## The five invariants that generalize

**1. Propose/dispose separation.** Every agent type reduces to: agent emits intent, authority decides, executor acts. For type 1 you intercept tool calls in your loop; for type 2 you intercept at the harness boundary (wrapper process, MCP proxy, pre-tool hooks). If you can't find the seam, you don't control the agent.

**2. Authority is derived, never claimed.** Permissions come from the agent's *identity* in your system (which Sprite, which session, which role), not from anything in the prompt or the agent's self-description. Doorman derives write-access from config, not from what the model asks for doorman:25-30 .

**3. Credentials are brokered, not held.** Neither type should hold standing secrets. Type 1: keys live in the gateway, agent gets a placeholder doorman:22-26 . Type 2: a broker (Paladin-style) mints scoped, short-lived creds per approved action. Same principle, different altitude.

**4. Decisions are context-minimal and fail-closed.** The decider sees the action, not the persuasive context around it — Doorman's gate sees the command, never the report doorman:41-41 . No policy match → deny or escalate. This holds whether the decider is a classifier, a rules engine, or a human operator.

**5. Every decision leaves evidence.** A hash-chained receipt of `{who, what, rule, verdict, result}` — so "authority without control" is auditable after the fact, not just enforced in the moment.

## What changes between the two types

| Aspect | Type 1 (direct LLM) | Type 2 (harness) |
|---|---|---|
| Seam location | Inside your code — wrap each tool's `execute` | Outside — wrap the harness process or its tool channel |
| Action granularity | You define it (tool schema) | Harness-defined; adapter must normalize |
| Policy enforcement point | Function call | Interceptor/proxy/guard |
| Failure mode if seam leaks | Model calls executor directly | Harness bypasses guard entirely |
| Typical sandbox | Worker Sprite / container | The harness's own sandbox + your outer policy |

The practical consequence: type 1 gives you a *perfect* seam (you wrote the loop) but you own all the plumbing. Type 2 gives you mature agent capability but a *leakier* seam — the harness may have code paths (file writes, subprocesses, MCP servers) your guard doesn't see. For type 2, the guard must sit at the OS/network boundary, not just the API boundary, or the harness routes around it.

## The one-sentence generalization

**Give agents the ability to *request* anything within a declared scope, and reserve to infrastructure you own the exclusive ability to *grant*, *execute*, and *record* — where "agent" may be a model, a harness, or a fleet of either, and the decision layer treats them identically.**

That's the whole pattern. Doorman is one instance (LLM → Jev gate → worker Sprite). Custodian is the same instance generalized (harness → guard → kernel → executor → ledger). Build the decision layer once, make it harness-agnostic, and every agent type plugs into the same authority model.
### Citations
**File:** src/agent/reproduce.ts (L69-85)
```typescript
    run: tool({
      description: t.tools.run,
      inputSchema: z.object({ cmd: z.string() }),
      execute: async ({ cmd }) => {
        const step: Step = { cmd, ...(jev && { gate: await gate(jev, cmd) }) };
        steps.push(step);
        if (step.gate?.decision === "block") {
          return t.results.blocked;
        }
        const r = await workers.run(ctx.worker, cmd, {
          cwd: ctx.dir,
          timeoutMs: ctx.commandTimeoutMs,
        });
        Object.assign(step, { exitCode: r.exitCode, ms: r.durationMs, crashed: r.crashed });
        crashed ||= r.crashed;
        return `exit ${r.exitCode}\n--- stdout ---\n${r.stdout.slice(-4_000)}\n--- stderr ---\n${r.stderr.slice(-4_000)}`;
      },
```
**File:** src/clients.ts (L25-30)
```typescript
/** Every provider is reached through its Sprites connector, so Doorman holds no provider keys. */
export function createDeps(config: Config): Deps {
  const { github, ollama, typesafe, pinecone, box } = config.connectors;
  const via = (provider: string, id: string) => `${config.gateway}/${provider}/${id}`;
  const writable = new Set(config.repos.filter((r) => r.write).map((r) => r.repo));
  const openai = createOpenAICompatible({ name: "ollama", baseURL: `${via("ollama", ollama)}/v1` });
```
**File:** docs/security.md (L22-26)
```markdown
## What an attacker can't reach

- **Provider keys** (GitHub, Box, Jev, Ollama, Pinecone) stay in the Fly.io gateway. Workers get a 403.
- **The home Sprite's token** only works on `doorman-w-*` Sprites. It's stored with mode `0600` and never goes into a prompt or a log.
- **Other repositories:** the GitHub connector only allows the configured repositories, and Doorman only writes where `write` is on.
```
**File:** docs/security.md (L41-41)
```markdown
Jev answers one question per command, "is this safe to run in the sandbox?", and sees only the command, never the report, so the report can't argue a command through. A command runs when Jev's probability of `allow` is 0.6 or more.
```