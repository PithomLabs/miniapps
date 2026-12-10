#!/usr/bin/env bash
# neon-lineage.sh — authoritative Neon branch lineage verifier (prompt9 F2).
# Usage: neon-lineage.sh DSN_HOST
# Owner-side, read-only: uses the owner's existing Neon CLI
# authentication (stored login — never a pasted key) to retrieve
# live project/endpoint/branch metadata and prove:
#   1. The DSN host maps to exactly one endpoint (direct read_write).
#   2. That endpoint belongs to exactly one branch in one project.
#   3. The branch's parent chain walks gap-free to a root.
#   4. The root is an explicitly designated empty/synthetic-only
#      source (owner attestation on first bind, enforced after).
# Writes/refreshes gitignored .fly/lineage.json (IDs + chain +
# timestamps, never credentials). Exit 0 = proven; exit 2 with a
# reason = fail closed. NEVER prints the DSN, passwords, or keys
# (it receives only the hostname).
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
# shellcheck source=lib.sh
. "$HERE/lib.sh"

HOST="${1:?usage: neon-lineage.sh DSN_HOST}"
# NEONBIN override exists ONLY for the automated test harness.
if [ -n "${NEONBIN:-}" ]; then
  NEON="$NEONBIN"
else
  command -v neon >/dev/null 2>&1 || { fly_err "neon CLI unavailable (install it, then run: neon login)"; exit 2; }
  NEON=neon
fi
TMPD="$(mktemp -d "${TMPDIR:-/tmp}/neonlin.XXXXXX")"
trap 'rm -rf "$TMPD"' EXIT INT TERM

# --- 0. Management authentication present (never printed) ---
if ! "$NEON" me -o json >/dev/null 2>&1; then
  fly_err "Neon CLI authentication unavailable (owner prerequisite: run: neon login); refusing"
  exit 2
fi

# --- 1. Project enumeration + exact endpoint match ---
"$NEON" projects list -o json >"$TMPD/projects.json" 2>/dev/null || { fly_err "Neon project list failed; refusing"; exit 2; }
python3 - "$TMPD/projects.json" >"$TMPD/pids.txt" <<'EOF' || { fly_err "cannot parse project list; refusing"; exit 2; }
import json, sys
d = json.load(open(sys.argv[1]))
ps = d.get("projects", []) if isinstance(d, dict) else d
print("\n".join(p["id"] for p in ps if p.get("id")))
EOF
MATCHES=0
EP_JSON=""
PID_FOUND=""
while IFS= read -r pid; do
  [ -n "$pid" ] || continue
  if ! "$NEON" api "/projects/$pid/endpoints" -o json >"$TMPD/eps.json" 2>/dev/null; then
    fly_err "endpoint list failed for a project; refusing (partial view)"
    exit 2
  fi
  while IFS= read -r line; do
    MATCHES=$((MATCHES + 1))
    EP_JSON="$line"
    PID_FOUND="$pid"
  done < <(python3 - "$TMPD/eps.json" "$HOST" <<'EOF'
import json, sys
d = json.load(open(sys.argv[1]))
es = d.get("endpoints", d if isinstance(d, list) else [])
for e in es:
    if e.get("host") == sys.argv[2]:
        print(json.dumps(e))
EOF
)
done <"$TMPD/pids.txt"
[ "$MATCHES" -eq 1 ] || { fly_err "DSN host maps to $MATCHES endpoints (want exactly 1); refusing"; exit 2; }
EP_ID="$(printf '%s' "$EP_JSON" | python3 -c 'import json,sys; print(json.load(sys.stdin).get("id",""))')"
EP_TYPE="$(printf '%s' "$EP_JSON" | python3 -c 'import json,sys; print(json.load(sys.stdin).get("type",""))')"
BRANCH_ID="$(printf '%s' "$EP_JSON" | python3 -c 'import json,sys; print(json.load(sys.stdin).get("branch_id",""))')"
[ -n "$EP_ID" ] && [ -n "$BRANCH_ID" ] || { fly_err "endpoint record lacks id/branch; refusing"; exit 2; }
[ "$EP_TYPE" = "read_write" ] || { fly_err "endpoint is $EP_TYPE (want read_write direct); refusing"; exit 2; }
echo "lineage: host -> endpoint $EP_ID branch $BRANCH_ID project $PID_FOUND" >&2

# --- 2. Parent chain walk to root (gap-free or fail) ---
CHAIN="$TMPD/chain.txt"
: >"$CHAIN"
CUR="$BRANCH_ID"
DEPTH=0
while [ -n "$CUR" ]; do
  DEPTH=$((DEPTH + 1))
  [ "$DEPTH" -le 25 ] || { fly_err "lineage depth exceeded (cycle?); refusing"; exit 2; }
  if grep -qxF "id=$CUR" "$CHAIN" 2>/dev/null; then
    fly_err "lineage cycle at $CUR; refusing"
    exit 2
  fi
  if ! "$NEON" api "/projects/$PID_FOUND/branches/$CUR" -o json >"$TMPD/br.json" 2>/dev/null; then
    fly_err "cannot retrieve branch $CUR metadata; refusing"
    exit 2
  fi
  python3 - "$TMPD/br.json" >>"$CHAIN" <<'EOF' || { fly_err "cannot parse branch metadata; refusing"; exit 2; }
import json, sys
d = json.load(open(sys.argv[1]))
b = d.get("branch", d)
bid = b.get("id", "")
if not bid:
    sys.exit(1)
print("id=%s" % bid)
print("name=%s" % b.get("name", ""))
print("parent=%s" % (b.get("parent_id") or ""))
print("created=%s" % b.get("created_at", ""))
print("---")
EOF
  CUR="$(python3 -c 'import json; print(json.load(open("'"$TMPD/br.json"'")).get("branch",{}).get("parent_id") or "")' 2>/dev/null)"
done
ROOT="$(grep '^id=' "$CHAIN" | tail -1 | cut -d= -f2-)"
[ -n "$ROOT" ] || { fly_err "empty lineage chain; refusing"; exit 2; }
echo "lineage: chain depth $DEPTH, root $ROOT" >&2
sed 's/^/lineage: /' "$CHAIN" >&2

# --- 3. Policy: attest-once (interactive), enforce-after ---
POLICY="$FLY_DIR/lineage.json"
chain_json() {
  python3 - "$CHAIN" <<'EOF'
import json, sys
chain, cur = [], {}
for line in open(sys.argv[1]):
    line = line.rstrip("\n")
    if line == "---":
        if cur: chain.append(cur); cur = {}
    elif "=" in line:
        k, v = line.split("=", 1)
        cur[k] = v
print(json.dumps(chain))
EOF
}
if [ ! -f "$POLICY" ]; then
  # First bind: the owner designates the root. Neon metadata
  # proves the RELATIONSHIP (this endpoint descends from this
  # root); only the owner can attest what the root CONTAINED.
  # An empty-today database is NOT the question being asked.
  choice="${FLY_LINEAGE_ATTEST:-}"
  if [ -z "$choice" ]; then
    [ -t 0 ] || { fly_err "no TTY: attestation requires interaction; refusing"; exit 2; }
    printf 'ATTESTATION REQUIRED (read carefully):\n' >&2
    printf 'The chain above was retrieved live from the Neon API.\n' >&2
    printf 'Confirm that root branch ID %s is an approved empty/synthetic-only source\n' "$ROOT" >&2
    printf 'that has NEVER contained production-derived data.\n' >&2
    printf 'This is about the root\x27s provenance, NOT about whether data exists today.\n' >&2
    printf 'Type the exact root branch ID to attest, or anything else to refuse: ' >&2
    IFS= read -r choice < /dev/tty || { fly_err "read failed"; exit 2; }
    printf '\n' >&2
  fi
  [ "$choice" = "$ROOT" ] || { fly_err "root not attested (want exact ID $ROOT); refusing"; exit 2; }
  mkdir -p "$FLY_DIR"
  umask 077
  python3 - "$POLICY" "$PID_FOUND" "$EP_ID" "$HOST" "$BRANCH_ID" "$ROOT" "$(chain_json)" <<'EOF' || { fly_err "policy write failed"; exit 2; }
import json, sys, datetime
_, path, pid, epid, host, bid, root, chain = sys.argv
now = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
json.dump({"project_id": pid, "endpoint_id": epid, "host": host,
           "branch_id": bid, "chain": json.loads(chain),
           "approved_root": root, "attested_at": now,
           "last_verified_at": now, "verifier": "neon-lineage.sh v1"},
          open(path, "w"), indent=2)
EOF
  chmod 600 "$POLICY"
  echo "lineage: PROVEN (root $ROOT attested and recorded)" >&2
  exit 0
fi
# Enforce: live chain must match the recorded policy exactly.
python3 - "$POLICY" "$PID_FOUND" "$EP_ID" "$HOST" "$BRANCH_ID" "$ROOT" "$(chain_json)" <<'EOF' >&2 || exit 2
import json, sys
_, path, pid, epid, host, bid, root, chain = sys.argv
try:
    pol = json.load(open(path))
except Exception as e:
    print("lineage: policy unreadable (%s); refusing" % e)
    sys.exit(2)
live = json.loads(chain)
problems = []
if pol.get("project_id") != pid:
    problems.append("project mismatch (recorded %s, live %s)" % (pol.get("project_id"), pid))
if pol.get("endpoint_id") != epid or pol.get("host") != host:
    problems.append("endpoint drift (DSN no longer maps to the verified endpoint)")
if pol.get("branch_id") != bid:
    problems.append("branch drift (endpoint now serves %s)" % bid)
if [c.get("id") for c in pol.get("chain", [])] != [c.get("id") for c in live]:
    problems.append("ancestry drift (parent chain changed since attestation)")
if pol.get("approved_root") != root:
    problems.append("root drift (live root %s)" % root)
if problems:
    print("lineage: REFUSED: " + "; ".join(problems))
    sys.exit(2)
pol["last_verified_at"] = __import__("datetime").datetime.now(__import__("datetime").timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
json.dump(pol, open(path, "w"), indent=2)
print("lineage: PROVEN (live chain matches attested policy; root %s)" % root)
EOF
