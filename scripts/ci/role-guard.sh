#!/usr/bin/env bash
# role-guard.sh — enforce the R-0 placement ruling + Role 2a/2b boundaries.
# Fails closed on: Go implementation outside ruled locations; contract
# impurity (v1 must import stdlib only); fakes imported outside tests +
# dev tooling; premature Role 2a implementation (P5 owns it, not P4).
# Style follows dsn-guard.sh/spec-guard.sh (same CI guard job).
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
ROOT="$(CDPATH= cd -- "$HERE/../.." && pwd)"

fail=0

# 1. Positive implementation-root allowlist (R5): every .go file must
# live under a ruled root (role-roots-allowlist.txt: R-0 map +
# deployable example modules + scripts). Deny-by-default beats the old
# prohibited-dirs list — a new top directory with Go code fails until
# the allowlist deliberately admits it. third_party mirrors stay
# exempt (owned by vendor-drift.sh).
ALLOW="$HERE/role-roots-allowlist.txt"
[ -f "$ALLOW" ] || { echo "role-guard: allowlist missing: $ALLOW"; fail=1; }
while IFS= read -r f; do
  top="${f%%/*}"
  [ "$f" = "$top" ] && top="."
  grep -qE "^$top$" "$ALLOW" 2>/dev/null || { echo "role-guard: go file outside allowlisted roots: $f"; fail=1; }
done < <(cd "$ROOT" && find . -name '*.go' -not -path './.git/*' -not -path '*/third_party/*' 2>/dev/null | sed 's|^\./||')

# 2. Contract purity: v1 imports stdlib only (no miniapps/miniapp-studio internal).
if command -v go >/dev/null 2>&1; then
  bad="$(cd "$ROOT" && go list -f '{{ join .Imports "\n" }}' ./distance/core/runtime/v1/ 2>/dev/null | grep -E 'miniapps/|miniapp-studio' || true)"
  if [ -n "$bad" ]; then
    echo "role-guard: v1 contract imports internal packages:"; echo "$bad"; fail=1
  fi
else
  echo "role-guard: go toolchain missing (cannot check v1 purity)"; fail=1
fi

# 3. Fakes importable only by *_test.go + distance/local/** dev tooling
# (startup selfcheck) + within distance/fakes/** itself.
while IFS= read -r f; do
  echo "role-guard: fakes imported outside tests/dev-tooling: $f"; fail=1
done < <(cd "$ROOT" && grep -rln 'distance/fakes' --include='*.go' . 2>/dev/null \
  | grep -v '^\./\.git/' | grep -v '/third_party/' | grep -v '_test\.go$' \
  | grep -v '^\./distance/fakes/' | grep -v '^\./distance/local/' | sed 's|^\./||')

# 4. No premature Role 2a implementation: distance/agent/ must not exist
# (P5), and agent-runtime symbols must appear only in fixtures/tests.
if [ -e "$ROOT/distance/agent" ]; then
  echo "role-guard: distance/agent/ exists before P5 authorization"; fail=1
fi
while IFS= read -r f; do
  echo "role-guard: agent-runtime symbol outside fixtures/tests: $f"; fail=1
done < <(cd "$ROOT" && grep -rliE 'openai|anthropic|chatcompletion|systemprompt|prompttemplate|\bllm\b' --include='*.go' . 2>/dev/null \
  | grep -v '^\./\.git/' | grep -v '/third_party/' | grep -v '_test\.go$' \
  | grep -v '^\./distance/fakes/' | sed 's|^\./||')

[ "$fail" -eq 0 ] && echo "role-guard: PASS" || echo "role-guard: FAIL"
exit "$fail"
