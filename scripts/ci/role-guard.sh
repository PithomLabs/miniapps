#!/usr/bin/env bash
# role-guard.sh — enforce the R-0 placement ruling + Role 2a/2b boundaries.
# Fails closed on: Go implementation outside ruled locations; contract
# impurity (v1 must import stdlib only); fakes imported outside tests +
# dev tooling; Role 2a code outside distance/agent/; database-capable
# imports in agent production code (P5: agent holds no DB handles);
# database/Core imports in UI production code (WP1: UI is HTTP-only).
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

# 4. Role 2a lives ONLY in distance/agent/ (P5 owns it): agent-runtime
# symbols in production code must sit under distance/agent/ (fixtures
# and tests exempt everywhere, as before).
while IFS= read -r f; do
  echo "role-guard: agent-runtime symbol outside distance/agent/: $f"; fail=1
done < <(cd "$ROOT" && grep -rliE 'openai|anthropic|chatcompletion|systemprompt|prompttemplate|\bllm\b' --include='*.go' . 2>/dev/null \
  | grep -v '^\./\.git/' | grep -v '/third_party/' | grep -v '_test\.go$' \
  | grep -v '^\./distance/fakes/' | grep -v '^\./distance/agent/' | sed 's|^\./||')

# 5. Agent production code is database-free (P5): no pgx/database-sql,
# no distance/db, no distance/core implementations (the v1 contract
# alone is allowed), no DB-bearing local packages, no Studio modules
# at all (the agent needs nothing from Studio in P5 — HTTP + v1 only).
# Applies to non-test .go under distance/agent/; tests stay exempt.
while IFS= read -r f; do
  while IFS= read -r imp; do
    case "$imp" in
      *distance/core/runtime/v1*) continue ;; # the one Core exception
    esac
    echo "role-guard: forbidden agent import in $f: $imp"; fail=1
  done < <(grep -hEo '^[[:space:]]*(import[[:space:]]+)?([A-Za-z0-9_.]+[[:space:]]+)?"[^"]+"' "$ROOT/$f" 2>/dev/null \
    | grep -E 'jackc/pgx|database/sql|miniapp-studio|distance/db|distance/core/|distance/local' | sort -u)
done < <(cd "$ROOT" && [ -d distance/agent ] && find distance/agent -name '*.go' -not -name '*_test.go' 2>/dev/null | sed 's|^\./||'; true)

# 6. UI production code is database- and Core-free (WP1): the UI is
# HTTP + stdlib only — no pgx/database-sql, no distance/db, no
# distance/core or distance/agent privates, no local wiring, no
# Studio modules, no fakes (the browser surface relays to Core;
# anything else is a bypass). Applies to non-test .go under
# distance/ui/; tests stay exempt.
while IFS= read -r f; do
  while IFS= read -r imp; do
    echo "role-guard: forbidden UI import in $f: $imp"; fail=1
  done < <(grep -hEo '^[[:space:]]*(import[[:space:]]+)?([A-Za-z0-9_.]+[[:space:]]+)?"[^"]+"' "$ROOT/$f" 2>/dev/null \
    | grep -E 'jackc/pgx|database/sql|miniapp-studio|distance/db|distance/core|distance/agent|distance/local|distance/fakes' | sort -u)
done < <(cd "$ROOT" && [ -d distance/ui ] && find distance/ui -name '*.go' -not -name '*_test.go' 2>/dev/null | sed 's|^\./||'; true)

[ "$fail" -eq 0 ] && echo "role-guard: PASS" || echo "role-guard: FAIL"
exit "$fail"
