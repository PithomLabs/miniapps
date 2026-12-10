# Sprite service spec (D-FLY-02; consumed by WP5 deploy)

Service name: `agent-wake` (stable role name).

Created after binaries land (WP5 script, never by hand):

```
sprite-env services create agent-wake \
  --cmd /home/sprite/ref/agent/sprite-wake \
  --args "--port,8080,--config,/home/sprite/ref/agent/wake.json,--core-url,https://<app>.fly.dev/_agent,--tenant,<demo-tenant>,--agent-bin,/home/sprite/ref/agent/agent,--model-script,/home/sprite/ref/agent/model.json,--model-script-sha256,<digest>" \
  --http-port 8080
```

Notes (binding on WP5):

- `--cmd` is the executable only; all configuration rides
  explicit flags (no caller-controlled values anywhere).
- Service env carries NO secrets (wake bearer + bootstrap
  live only in the 0600 `wake.json`, verified by digest at
  every listener boot for the model file).
- The Service owns boot/cold-wake restart; the listener owns
  per-run Tasks holds (5m TTL, 60s heartbeat, DELETE on all
  exits, natural expiry on crash).
- URL auth flips to public only after the bearer is verified
  live (WP5 gate); the listener enforces its own auth.
- Egress narrowed to the Core hostname where supported.
