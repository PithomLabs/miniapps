#!/usr/bin/env bash
# vendor-drift.sh — every third_party mirror must be byte-identical to its
# pinned upstream (version read from the module's own go.mod require, so the
# pin is single-sourced). Exclusions: test files + design notes (never consumed,
# same as the old Studio drift gate) and LICENSE* (Go synthesizes the repo-root
# license into module zips; it exists in neither source dir nor fork by copying).
# Fails closed.
# Upstream is fetched through a throwaway module so path-replaces in the
# consuming module can never shadow the download. Fails closed.
# `.gitmirror-keep` placeholders preserve otherwise-empty mirror dirs
# (upstream holds only excluded files there); excluded from comparison.
# Allowlist format v2: "<moddir> <up1[,up2,...]>" (comma-separated mirrors,
# no spaces); a bare moddir (no second field) is skipped, not failed.
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
ROOT="$(CDPATH= cd -- "$HERE/../.." && pwd)"
ALLOW="$HERE/nested-modules-allowlist.txt"

check_mirror() {
  mod="$1"; up="$2"
  base="$(basename "$up")"
  d="$ROOT/$mod"; vend="$d/third_party/$base"
  [ -d "$vend" ] || { echo "$mod: no third_party/$base (nothing pinned?)"; return 1; }
  ver=$(cd "$d" && go list -m "$up" 2>/dev/null | awk '{print $2}')
  [ -n "$ver" ] || { echo "$mod: cannot resolve $up version"; return 1; }
  tmp="$(mktemp -d)"
  dlerr=$(cd "$tmp" && go mod init driftcheck >/dev/null 2>&1 && go mod edit "-require=$up@$ver" && go mod download "$up" 2>&1)
  rm -rf "$tmp"
  esc="$(printf '%s' "$up" | sed 's/\([A-Z]\)/!\L\1/g')"
  cache="$(go env GOMODCACHE)/$esc@$ver"
  [ -d "$cache" ] || { echo "$mod: cannot download $up@$ver: $dlerr"; return 1; }
  if out=$(diff -r -x '*_test.go' -x 'DESIGN.md' -x 'LICENSE*' -x '.gitmirror-keep' "$cache/" "$vend/" 2>&1); then
    echo "$mod: $base@$ver IDENTICAL"
  else
    echo "$mod: $base DRIFTED from $up@$ver"
    echo "$out" | head -10
    return 1
  fi
}

fail=0
checked=0
while IFS= read -r line || [ -n "$line" ]; do
  case "$line" in ''|'#'*) continue ;; esac
  set -- $line; mod="$1"; ups="${2:-}"
  [ -n "$ups" ] || { echo "$mod: no mirror declared, skipped"; continue; }
  # shellcheck disable=SC2086
  for up in ${ups//,/ }; do
    if check_mirror "$mod" "$up"; then
      checked=$((checked+1))
    else
      checked=$((checked+1)); fail=1
    fi
  done
done < "$ALLOW"
[ "$checked" -gt 0 ] || { echo "drift gate checked nothing (vacuous)"; fail=1; }
[ "$fail" -eq 0 ] && echo "vendor-drift: PASS" || echo "vendor-drift: FAIL"
exit "$fail"
