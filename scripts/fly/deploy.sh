#!/usr/bin/env bash
# deploy.sh — converge the hosted proof resources (D-FLY-04/05).
# Refuses unless bound. Creates (or converges): the app shell is
# expected from owner-bind; this script deploys the image (exactly
# 1 Machine), creates the Sprite (or converges), pushes binaries +
# config, creates the Service, flips the URL public only after
# the bearer proves live, narrows egress, sets the wake URL
# secret (Machine restarts into remote-wake mode), and verifies
# both network paths. Creation alone never claims success.
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
# shellcheck source=lib.sh
. "$HERE/lib.sh"

FLYBIN="$(fly_bin)" || exit 2
command -v python3 >/dev/null 2>&1 || { fly_err "python3 missing"; exit 2; }
command -v go >/dev/null 2>&1 || { fly_err "go toolchain missing (sprite builds)"; exit 2; }
command -v curl >/dev/null 2>&1 || { fly_err "curl missing"; exit 2; }
fly_bound || { fly_err "not bound (run task fly:owner-bind first)"; exit 2; }
[ -f "$FLY_DIR/tokens.json" ] || { fly_err "token staging missing (.fly/tokens.json)"; exit 2; }

TMPD="$(mktemp -d "${TMPDIR:-/tmp}/flydeploy.XXXXXX")"
trap 'rm -rf "$TMPD"' EXIT INT TERM

# --- 1. App must exist (owner-bind created the shell) ---
"$FLYBIN" apps list --json -o "$FLY_ORG" 2>/dev/null | python3 -c 'import json,sys; sys.exit(0 if any(a["Name"]=="'"$FLY_APP"'" for a in json.load(sys.stdin)) else 1)' \
  || { fly_err "app $FLY_APP missing (re-run task fly:owner-bind)"; exit 2; }
echo "fly:deploy: app ok: $FLY_APP" >&2

# --- 2. Secrets present (names only) ---
have="$("$FLYBIN" secrets list -a "$FLY_APP" --json 2>/dev/null | python3 -c 'import json,sys; print(" ".join(sorted(s["name"] for s in json.load(sys.stdin))))' 2>/dev/null || true)"
for n in $FLY_SECRETS_OWNER; do
  case " $have " in *" $n "*) ;; *) fly_err "secret missing: $n (re-run task fly:owner-bind)"; exit 2 ;; esac
done
echo "fly:deploy: 5 owner secrets present" >&2

# --- 3. Deploy the image (exactly 1 Machine) ---
(cd "$FLY_ROOT" && "$FLYBIN" deploy --config fly/fly.toml --dockerfile fly/Dockerfile -a "$FLY_APP" --remote-only --ha=false) || {
  fly_err "fly deploy failed"; exit 2
}
machines="$("$FLYBIN" machine list -a "$FLY_APP" --json 2>/dev/null | python3 -c 'import json,sys; print(len(json.load(sys.stdin)))' 2>/dev/null || echo '?')"
[ "$machines" = "1" ] || { fly_err "refusing: $machines machines (want exactly 1)"; exit 2; }
echo "fly:deploy: 1 machine deployed" >&2
ui="https://$FLY_APP.fly.dev"
deadline=$((SECONDS + 180))
until curl -fsS --max-time 5 "$ui/readyz" >/dev/null 2>&1; do
  [ "$SECONDS" -lt "$deadline" ] || { fly_err "UI never became ready: $ui/readyz"; exit 2; }
  sleep 5
done
echo "fly:deploy: UI ready: $ui" >&2

# --- 4. Sprite: create (or converge) ---
sprite_resolve "$FLYBIN" || exit 2
if [ "$SPRITE_ACTION" = "create" ]; then
  "$FLYBIN" sprites create --skip-console -o "$FLY_ORG" "$FLY_SPRITE" >/dev/null || { fly_err "sprite create failed"; exit 2; }
  echo "fly:deploy: sprite created: $FLY_SPRITE" >&2
else
  echo "fly:deploy: sprite converged: $FLY_SPRITE" >&2
fi
SPRITE_URL="$("$FLYBIN" sprites info -s "$FLY_SPRITE" -o "$FLY_ORG" 2>/dev/null | grep -i "^URL:" | awk '{print $2}' | tr -d '\r')"
[ -n "$SPRITE_URL" ] || { fly_err "cannot read sprite URL"; exit 2; }

# --- 5. Sprite arch, then builds (agent + listener + model) ---
arch="$("$FLYBIN" sprites exec -o "$FLY_ORG" -s "$FLY_SPRITE" -- uname -m 2>/dev/null | tr -d '\r\n ')"
case "$arch" in
  x86_64) GOARCH=amd64 ;;
  aarch64) GOARCH=arm64 ;;
  *) fly_err "refusing: unknown sprite arch: $arch"; exit 2 ;;
esac
echo "fly:deploy: sprite arch: $arch" >&2
(cd "$FLY_ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH="$GOARCH" go build -trimpath -o "$TMPD/agent" ./distance/agent/cmd/agent) || exit 2
(cd "$FLY_ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH="$GOARCH" go build -trimpath -o "$TMPD/sprite-wake" ./distance/agent/cmd/sprite-wake) || exit 2
MODEL="$FLY_ROOT/scripts/demo/model.json"
[ -f "$MODEL" ] || { fly_err "model fixture missing: $MODEL"; exit 2; }
MDIGEST="$(sha256sum "$MODEL" | cut -d' ' -f1)"
echo "fly:deploy: sprite binaries built ($GOARCH); model digest recorded" >&2

# --- 6. Push files (binaries + model + 0600 wake config) ---
RDIR="$FLY_SPRITE_DIR"
"$FLYBIN" sprites exec -o "$FLY_ORG" -s "$FLY_SPRITE" -- mkdir -p "$RDIR" >/dev/null || exit 2
# Stop a running listener first (a live binary cannot be
# overwritten — "text file busy"; absent on fresh sprites).
"$FLYBIN" sprites exec -o "$FLY_ORG" -s "$FLY_SPRITE" -- sprite-env services stop agent-wake >/dev/null 2>&1 || true
"$FLYBIN" sprites file push -o "$FLY_ORG" -s "$FLY_SPRITE" "$TMPD/agent" "$RDIR/agent" >/dev/null || exit 2
"$FLYBIN" sprites file push -o "$FLY_ORG" -s "$FLY_SPRITE" "$TMPD/sprite-wake" "$RDIR/sprite-wake" >/dev/null || exit 2
"$FLYBIN" sprites file push -o "$FLY_ORG" -s "$FLY_SPRITE" "$MODEL" "$RDIR/model.json" >/dev/null || exit 2
python3 -c 'import json; s=json.load(open("'"$FLY_DIR/tokens.json"'")); json.dump({"wake_bearer":s["wake_bearer"],"agent_bootstrap":s["agent_bootstrap"]}, open("'"$TMPD/wake.json"'","w"))'
chmod 600 "$TMPD/wake.json"
"$FLYBIN" sprites file push -o "$FLY_ORG" -s "$FLY_SPRITE" "$TMPD/wake.json" "$RDIR/wake.json" >/dev/null || exit 2
# Permissions + checksums verified on the sprite (never cat secrets).
"$FLYBIN" sprites exec -o "$FLY_ORG" -s "$FLY_SPRITE" -- sh -c "chmod 755 $RDIR/agent $RDIR/sprite-wake && chmod 600 $RDIR/wake.json && chmod 644 $RDIR/model.json && stat -c '%a %n' $RDIR/wake.json && sha256sum $RDIR/agent $RDIR/sprite-wake $RDIR/model.json" || exit 2
echo "fly:deploy: sprite files pushed + verified" >&2

# --- 7. Service (boot/cold-wake supervision) ---
TENANT="tn_demo01"
# Delete-then-create: deterministic on both fresh and converged sprites.
"$FLYBIN" sprites exec -o "$FLY_ORG" -s "$FLY_SPRITE" -- sprite-env services delete agent-wake >/dev/null 2>&1 || true
"$FLYBIN" sprites exec -o "$FLY_ORG" -s "$FLY_SPRITE" -- sprite-env services create agent-wake \
  --cmd "$RDIR/sprite-wake" \
  --args "--port,8080,--config,$RDIR/wake.json,--core-url,$ui/_agent,--tenant,$TENANT,--agent-bin,$RDIR/agent,--model-script,$RDIR/model.json,--model-script-sha256,$MDIGEST" \
  --http-port 8080 --no-stream >/dev/null || { fly_err "service create failed"; exit 2; }
echo "fly:deploy: service created (agent-wake :8080)" >&2
sleep 5 # service start grace

# --- 8. Bearer live BEFORE the URL goes public ---
# NOTE: the pre-public external probe CANNOT verify our bearer —
# the platform's own URL auth 302-redirects unauthenticated
# requests to Fly login before our listener sees them. So: prove
# the bearer from INSIDE the sprite (curl loopback, bypassing
# platform auth), flip to public, then prove end-to-end from
# outside (platform auth gone — only our bearer can 401).
code="$("$FLYBIN" sprites exec -o "$FLY_ORG" -s "$FLY_SPRITE" -- curl -s -o /dev/null -w '%{http_code}' --max-time 15 -X POST http://127.0.0.1:8080/wake -H 'Content-Type: application/json' -d '{"run_id":"preflight"}' 2>/dev/null | tr -d '\r\n ')"
[ "$code" = "401" ] || { fly_err "refusing: inside bearer probe is $code (want 401 — bearer must gate first)"; exit 2; }
echo "fly:deploy: bearer verified live from inside (401)" >&2
"$FLYBIN" sprites config update -o "$FLY_ORG" -s "$FLY_SPRITE" --url-auth public >/dev/null || exit 2
echo "fly:deploy: URL public (bearer verified live first)" >&2
code="$(curl -s -o /dev/null -w '%{http_code}' --max-time 15 -X POST "$SPRITE_URL/wake" -H 'Content-Type: application/json' -d '{"run_id":"preflight"}')"
[ "$code" = "401" ] || { fly_err "post-public probe is $code (want 401)"; exit 2; }
echo "fly:deploy: post-public probe 401 (listener gates, not the platform)" >&2

# --- 9. Egress: narrow to the Core hostname (read-replace-read) ---
# The agent needs exactly one destination (public Core hostname);
# the Tasks API is a local socket, supervision/checkpoints are
# platform-side. Update REPLACES the whole set: read current
# (logged, redacted), write the narrow set, read back and verify
# equality. The step-11 smoke then proves Core is still reachable.
COREHOST="$FLY_APP.fly.dev"
BEFORE="$("$FLYBIN" sprites api --org "$FLY_ORG" "/v1/sprites/$FLY_SPRITE/policy/network" 2>/dev/null | tr -d '\r\n ' || true)"
echo "fly:deploy: egress before: $BEFORE" >&2
WANT="$(python3 -c 'import json,sys; print(json.dumps({"rules":[{"domain":sys.argv[1],"action":"allow"}]}))' "$COREHOST")"
"$FLYBIN" sprites api --org "$FLY_ORG" "/v1/sprites/$FLY_SPRITE/policy/network" \
  -X POST -H "Content-Type: application/json" -d "$WANT" >/dev/null || { fly_err "egress replace failed"; exit 2; }
AFTER="$("$FLYBIN" sprites api --org "$FLY_ORG" "/v1/sprites/$FLY_SPRITE/policy/network" 2>/dev/null || true)"
if ! python3 -c 'import json,sys; sys.exit(0 if json.loads(sys.argv[1])==json.loads(sys.argv[2]) else 1)' "$AFTER" "$WANT" 2>/dev/null; then
  fly_err "egress readback mismatch: $AFTER"
  exit 2
fi
echo "fly:deploy: egress narrowed to $COREHOST (verified)" >&2

# --- 10. Wake URL secret (Machine restarts into remote-wake mode) ---
printf 'DISTANCE_SPRITE_WAKE_URL=%s\n' "$SPRITE_URL" | "$FLYBIN" secrets import -a "$FLY_APP" >/dev/null || exit 2
echo "fly:deploy: wake URL secret set (machine restarting)" >&2
deadline=$((SECONDS + 180))
until curl -fsS --max-time 5 "$ui/readyz" >/dev/null 2>&1; do
  [ "$SECONDS" -lt "$deadline" ] || { fly_err "UI never ready after wake-url restart"; exit 2; }
  sleep 5
done

# --- 11. Path verification (creation alone is not success) ---
WAKE_TOKEN="$(python3 -c 'import json;print(json.load(open("'"$FLY_DIR/tokens.json"'"))["wake_bearer"])')"
code="$(curl -s -o /dev/null -w '%{http_code}' --max-time 30 -X POST "$SPRITE_URL/wake" -H "Authorization: Bearer $WAKE_TOKEN" -H 'Content-Type: application/json' -d '{"run_id":"deploy-smoke"}')"
[ "$code" = "202" ] || { fly_err "deploy smoke wake is $code (want 202)"; exit 2; }
echo "fly:deploy: smoke wake accepted (agent drains no_work — no runs exist)" >&2
sleep 8 # agent drain window (scripted no_work exits fast)
TASKS="$("$FLYBIN" sprites exec -o "$FLY_ORG" -s "$FLY_SPRITE" -- sprite-env curl /v1/tasks 2>/dev/null | tr -d '\r\n ')"
case "$TASKS" in
  *'"tasks":[]'*|*'tasks": []'*) echo "fly:deploy: no leaked holds after smoke" >&2 ;;
  *) fly_err "smoke leaked a hold: $TASKS"; exit 2 ;;
esac

# --- 12. Deployed record (non-secret: names, digests, timestamps) ---
{
  echo "ts=$(date -u +%FT%TZ)"
  echo "app=$FLY_APP"
  echo "sprite=$FLY_SPRITE"
  echo "sprite_url=$SPRITE_URL"
  echo "ui=$ui"
  echo "region=$FLY_REGION"
  echo "goarch=$GOARCH"
  echo "model_sha256=$MDIGEST"
  echo "agent_sha256=$(sha256sum "$TMPD/agent" | cut -d' ' -f1)"
  echo "listener_sha256=$(sha256sum "$TMPD/sprite-wake" | cut -d' ' -f1)"
} >"$FLY_DIR/deployed"
chmod 600 "$FLY_DIR/deployed"
echo "fly:deploy: DEPLOYED ($ui ; sprite $SPRITE_URL)" >&2
