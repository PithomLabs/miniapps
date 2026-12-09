#!/usr/bin/env python3
# Ported from PithomLabs/miniapp-studio@08ccb9c scripts/ci/countcheck.py (P1-later D-P1-08)
# verbatim
"""M4 nested-lane skip accounting: pins exact test counts.

Reads test2json from stdin (or files), tallies terminal test
events plus whole-package skips, and fails unless the counts
match the pinned expectation exactly (both directions — drift
either way curates, like the root allowlist). Failures and
package errors always fail. An empty/truncated stream fails
unless all pins are zero (no nested lane pins zero passes).

Usage: go test -json ./... | countcheck.py --label kernel
    --expect-pass 198 --expect-skip 52 --expect-pkskip 3
"""
import json
import sys


def main():
    label = "?"
    exp_pass = exp_skip = exp_pkskip = None
    files = []
    args = sys.argv[1:]
    i = 0
    while i < len(args):
        if args[i] == "--label" and i + 1 < len(args):
            label = args[i + 1]
            i += 2
        elif args[i] in ("--expect-pass", "--expect-skip", "--expect-pkskip") and i + 1 < len(args):
            try:
                val = int(args[i + 1])
            except ValueError:
                print(f"countcheck[{label}]: bad number for {args[i]}: {args[i + 1]}",
                      file=sys.stderr)
                return 2
            if args[i] == "--expect-pass":
                exp_pass = val
            elif args[i] == "--expect-skip":
                exp_skip = val
            else:
                exp_pkskip = val
            i += 2
        else:
            files.append(args[i])
            i += 1
    if exp_pass is None or exp_skip is None or exp_pkskip is None:
        print("countcheck: --expect-pass N --expect-skip N --expect-pkskip N required",
              file=sys.stderr)
        return 2

    results = {}
    pkg_skip = set()
    pkg_fail = set()
    streams = [open(f) for f in files] if files else [sys.stdin]
    for s in streams:
        for line in s:
            try:
                e = json.loads(line)
            except ValueError:
                continue
            pkg, test, action = e.get("Package", ""), e.get("Test", ""), e.get("Action")
            if test and action in ("pass", "fail", "skip"):
                results[(pkg, test)] = action
            elif not test and action == "fail":
                pkg_fail.add(pkg or "(unknown package)")
            elif not test and action == "skip":
                pkg_skip.add(pkg or "(unknown package)")
        if s is not sys.stdin:
            s.close()

    passed = sum(1 for a in results.values() if a == "pass")
    failed = sorted(f"{p} {t}" for (p, t), a in results.items() if a == "fail")
    skipped = sum(1 for a in results.values() if a == "skip")
    print(f"countcheck[{label}]: pass={passed} skip={skipped} pkskip={len(pkg_skip)} "
          f"(expected pass={exp_pass} skip={exp_skip} pkskip={exp_pkskip})")
    bad = False
    if failed or pkg_fail:
        bad = True
        print(f"countcheck[{label}]: FAILURES (must be zero)")
        for x in failed:
            print(f"  FAIL {x}")
        for x in sorted(pkg_fail):
            print(f"  PKG-FAIL {x}")
    if passed != exp_pass or skipped != exp_skip or len(pkg_skip) != exp_pkskip:
        bad = True
        print(f"countcheck[{label}]: COUNT DRIFT (curate the pins or fix the suite)")
    if bad:
        print(f"countcheck[{label}]: GATE FAILED")
        return 1
    print(f"countcheck[{label}]: clean")
    return 0


if __name__ == "__main__":
    sys.exit(main())
