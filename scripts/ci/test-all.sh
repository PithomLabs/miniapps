#!/usr/bin/env bash
# test-all.sh [unit|build] — run gates across the root module plus every
# allowlisted nested module (scripts/ci/nested-modules-allowlist.txt).
# Single source for "which modules exist"; CI and humans run this, not raw go.
set -uo pipefail
ACTION="${1:-unit}"
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
ROOT="$(CDPATH= cd -- "$HERE/../.." && pwd)"
ALLOW="$HERE/nested-modules-allowlist.txt"

mods=()
[ -f "$ROOT/go.mod" ] && mods+=(".")
while IFS= read -r line || [ -n "$line" ]; do
  case "$line" in ''|'#'*) continue ;; esac
  set -- $line; mods+=("$1")
done < "$ALLOW"

# has_go: true iff the module has buildable packages. Uses `go list`
# (module-aware: nested modules and third_party mirrors excluded by
# the tool itself) so test-only roots and subdir-only trees are covered.
has_go() { (cd "$1" && go list ./... 2>/dev/null | grep -q .); }
# has_main: true iff the module has a main package (build -o needs one;
# test-only roots like scripts/ skip the build action, not the unit action).
has_main() { (cd "$1" && go list -f '{{.Name}}' ./... 2>/dev/null | grep -qx 'main'); }

fail=0
if [ "$ACTION" = "unit" ]; then
  (cd "$ROOT" && test -z "$(gofmt -l .)") || { echo "gofmt: DIRTY"; fail=1; }
else
  BUILDROOT="$(mktemp -d /tmp/miniapps-build-XXXXXX)"
  trap 'rm -rf "$BUILDROOT"' EXIT
fi
for m in "${mods[@]}"; do
  d="$ROOT/$m"
  [ -f "$d/go.mod" ] || { echo "$m: no go.mod (allowlist drift)"; fail=1; continue; }
  if ! has_go "$d"; then echo "$m: no Go files, skipped"; continue; fi
  if [ "$ACTION" = "unit" ]; then
    (cd "$d" && go vet ./...) || fail=1
    (cd "$d" && go test ./... -race -count=1) || fail=1
  else
    if ! has_main "$d"; then echo "$m: no main package, skipped"; continue; fi
    out="$BUILDROOT/$(echo "$m" | tr '/' '_')"
    mkdir -p "$out" && (cd "$d" && go build -o "$out/" ./...) || fail=1
  fi
done
[ "$fail" -eq 0 ] && echo "test-all($ACTION): PASS" || echo "test-all($ACTION): FAIL"
exit "$fail"
