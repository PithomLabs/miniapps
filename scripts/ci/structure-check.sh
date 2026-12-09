#!/usr/bin/env bash
# structure-check.sh — enforce the locked repository organization (prompt §5):
# root module path, role dirs + READMEs, contracts/, planning files present,
# and no unauthorized nested Go modules (role dirs must have NO go.mod).
# Entries file: scripts/ci/required-structure.txt (trailing / = directory).
set -uo pipefail
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
ROOT="$(CDPATH= cd -- "$HERE/../.." && pwd)"
REQ="$HERE/required-structure.txt"
ALLOW="$HERE/nested-modules-allowlist.txt"

fail=0
[ -f "$REQ" ] || { echo "structure: missing $REQ"; exit 1; }
while IFS= read -r line || [ -n "$line" ]; do
  case "$line" in ''|'#'*) continue ;; esac
  case "$line" in
    */) [ -d "$ROOT/$line" ] || { echo "structure: missing dir $line"; fail=1; } ;;
    *)  [ -f "$ROOT/$line" ] || { echo "structure: missing file $line"; fail=1; } ;;
  esac
done < "$REQ"

grep -q '^module github.com/PithomLabs/miniapps$' "$ROOT/go.mod" \
  || { echo "structure: root go.mod module mismatch"; fail=1; }

for r in distance-agent-2a distance-agent-2b-ui; do
  [ ! -e "$ROOT/$r/go.mod" ] \
    || { echo "structure: unauthorized nested module: $r/go.mod"; fail=1; }
done

while IFS= read -r g; do
  d="${g#./}"; d="${d%/go.mod}"; [ "$d" = "go.mod" ] && d="."
  [ "$d" = "." ] && continue
  case "$d" in */third_party/*) continue ;; esac
  grep -qE "^$d( |$)" "$ALLOW" || { echo "structure: unblessed nested module: $d"; fail=1; }
done < <(cd "$ROOT" && find . -name go.mod -not -path './.git/*')

# Mirror dirs must never be empty in the tree: git tracks no empty dirs,
# so an empty mirror dir silently vanishes from commits while local
# drift still passes (worktree-vs-committed skew). Upstream dirs holding
# only excluded files carry a .gitmirror-keep placeholder instead.
while IFS= read -r e; do
  echo "structure: empty mirror dir (add .gitmirror-keep or refresh): $e"; fail=1
done < <(cd "$ROOT" && find . -path '*/third_party/*' -type d -empty -not -path './.git/*')

[ "$fail" -eq 0 ] && echo "structure-check: PASS" || echo "structure-check: FAIL"
exit "$fail"
