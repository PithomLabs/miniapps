#!/usr/bin/env bash
# vendor-drift.sh — every third_party mirror must be byte-identical to its
# pinned upstream (version read from the module's own go.mod require, so the
# pin is single-sourced). Exclusions: test files + design notes (never consumed,
# same as the old Studio drift gate) and LICENSE* (Go synthesizes the repo-root
# license into module zips; it exists in neither source dir nor fork by copying).
# Fails closed.
# Upstream is fetched through a throwaway module so path-replaces in the
# consuming module can never shadow the download. Fails closed.
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
ROOT="$(CDPATH= cd -- "$HERE/../.." && pwd)"
ALLOW="$HERE/nested-modules-allowlist.txt"

fail=0
checked=0
while IFS= read -r line || [ -n "$line" ]; do
  case "$line" in ''|'#'*) continue ;; esac
  set -- $line; mod="$1"; up="${2:-}"
  [ -n "$up" ] || { echo "$mod: no mirror declared, skipped"; continue; }
  base="$(basename "$up")"
  d="$ROOT/$mod"; vend="$d/third_party/$base"
  [ -d "$vend" ] || { echo "$mod: no third_party/$base (nothing pinned?)"; fail=1; continue; }
  ver=$(cd "$d" && go list -m "$up" 2>/dev/null | awk '{print $2}')
  [ -n "$ver" ] || { echo "$mod: cannot resolve $up version"; fail=1; continue; }
  tmp="$(mktemp -d)"
  dlerr=$(cd "$tmp" && go mod init driftcheck >/dev/null 2>&1 && go mod edit "-require=$up@$ver" && go mod download "$up" 2>&1)
  rm -rf "$tmp"
  esc="$(printf '%s' "$up" | sed 's/\([A-Z]\)/!\L\1/g')"
  cache="$(go env GOMODCACHE)/$esc@$ver"
  [ -d "$cache" ] || { echo "$mod: cannot download $up@$ver: $dlerr"; fail=1; continue; }
  checked=$((checked+1))
  if out=$(diff -r -x '*_test.go' -x 'DESIGN.md' -x 'LICENSE*' "$cache/" "$vend/" 2>&1); then
    echo "$mod: $base@$ver IDENTICAL"
  else
    echo "$mod: $base DRIFTED from $up@$ver"
    echo "$out" | head -10
    fail=1
  fi
done < "$ALLOW"
[ "$checked" -gt 0 ] || { echo "drift gate checked nothing (vacuous)"; fail=1; }
[ "$fail" -eq 0 ] && echo "vendor-drift: PASS" || echo "vendor-drift: FAIL"
exit "$fail"
