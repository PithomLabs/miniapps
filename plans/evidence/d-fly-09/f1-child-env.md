# Prompt9 F1 — Sprite agent child environment allowlist (D-FLY-09)

Base: `bc28f20` (reviewed head) → fix commit `2cbe4f3`.
Date: 2026-12-10.

## Finding

The Sprite-side agent child process inherited the whole service
environment. Any ambient variable (proxy config, tokens, paths)
leaked into the agent's process space.

## Fix

`distance/agent/cmd/sprite-wake/listener.go`: new `buildChildEnv`
constructs the child environment from an explicit allowlist —
bootstrap variable only. Ambient `PATH`, proxy variables
(`HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY` and lowercase forms), and
all other inherited variables are excluded by default. Bootstrap
names are validated; anything outside the allowlist is refused.

Load-bearing exclusion: the agent's default HTTP transport honors
proxy environment variables, so ambient proxy config would have
silently rerouted agent traffic. The single-entry (bootstrap-only)
boundary was chosen after an audit proved the agent reads exactly
one variable (bootstrap); `DefaultTransport` proxy inheritance is
the reason proxy vars stay out.

## Regression test (red-proven)

`TestChildEnvAllowlisted`
(`distance/agent/cmd/sprite-wake/listener_test.go`):

- Old code: FAILS (leak reproduced — ambient vars present in
  child env).
- New code: PASSES (forbidden vars absent, bootstrap present
  exactly once).
- Control: shell-synthesized `PWD` distinguished via `env -i`
  (test asserts forbidden-absence + bootstrap-once + PWD-only).

## Gates

- `go test ./distance/agent/... -race -count=1`: all packages ok,
  0 FAIL (2026-12-10).
- `gofmt -l .`: clean. `go vet`: clean.
- Full suite (`task test:unit`, `test:integration`,
  `test:lifecycle`): see `gates-prompt9-v1.log`.

## Non-claims

- No live Sprite re-deploy was performed for this fix (prompt9
  bounds: no new deploy/topology). The fix ships on the branch;
  hosted behavior converges on next authorized deploy.
- No proxy behavior change beyond exclusion: if a future topology
  needs a proxy, it must be set explicitly, not inherited.
