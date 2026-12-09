#!/usr/bin/env bash
# Ported from PithomLabs/miniapp-studio@08ccb9c scripts/mompop/probe_emit.sh (P1-later D-P1-08)
# verbatim
# probe_emit.sh — independence-probe evidence emission.
# Sourced by indep-probe.sh; driven directly by regression tests.
# Records are control-character framed (never JSON-interpolated);
# the artifact is built by python3's json encoder (repo-approved
# pattern, cf. scripts/w0/probe-github.sh) and published atomically.
# shellcheck disable=SC2034
PROBE_EMIT_LIB=1

probe_records=""

# probe_wait_serve URL PID TIMEOUT_S — poll URL until 200, the
# process dies, or the timeout elapses. Prints one outcome line.
# Exit: 0 ready (prints ready-after Ns), 1 process died (prints
# died-after Ns), 2 timeout with process alive (prints timeout Ns).
probe_wait_serve() {
  local url="$1" pid="$2" timeout="$3" i=0
  while [ "$i" -lt "$timeout" ]; do
    if curl -sk -o /dev/null --max-time 2 "$url" 2>/dev/null; then
      echo "ready-after ${i}s"
      return 0
    fi
    if ! kill -0 "$pid" 2>/dev/null; then
      echo "died-after ${i}s"
      return 1
    fi
    i=$((i+1))
    sleep 1
  done
  echo "timeout ${timeout}s (process alive)"
  return 2
}

probe_check() { # name, result(0/1)
  if [ "$2" = 0 ]; then r=true; else r=false; fi
  # Names are static call-site literals; framing uses US/RS
  # control bytes which cannot appear in shell identifiers.
  probe_records="${probe_records}$1"$'\x1f'"$r"$'\x1e'
}

probe_emit() { # outfile, ts, head, estdir (counts DERIVED from records)
  PROBE_RECORDS="$probe_records" python3 - "$1" "$2" "$3" "$4" <<'EOF'
import json, os, sys
out, ts, head, estdir = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]
checks, npass, nfail = [], 0, 0
for rec in os.environ.get("PROBE_RECORDS", "").split("\x1e"):
    if not rec:
        continue
    name, ok = rec.split("\x1f", 1)
    passed = (ok == "true")
    checks.append({"name": name, "pass": passed})
    if passed:
        npass += 1
    else:
        nfail += 1
doc = {"ts": ts, "head": head, "estdir": estdir,
       "pass": npass, "fail": nfail, "checks": checks}
tmp = out + ".tmp"
with open(tmp, "w") as f:
    json.dump(doc, f)
    f.write("\n")
with open(tmp) as f:  # validate before publishing
    json.load(f)
os.replace(tmp, out)
EOF
}
