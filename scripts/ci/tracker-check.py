#!/usr/bin/env python3
"""Tracker integrity gate (A-18): no done-without-proof, no dangling IDs.

Parses plans/cards/*.md headers (ID/State/Depends-On/Evidence) and fails closed.
tracker.md drift (card missing from the rollup) also fails: update both together.
"""
import os
import re
import sys

REPO = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
CARDS = os.path.join(REPO, "plans", "cards")
STATES = {"todo", "doing", "blocked", "review", "done"}


def parse(path):
    card = {"_file": path, "Evidence": []}
    section = None
    with open(path, encoding="utf-8") as fh:
        for raw in fh:
            line = raw.rstrip("\n")
            m = re.match(r"^([A-Za-z-]+):\s*(.*)$", line)
            if m:
                section = m.group(1)
                val = m.group(2).strip()
                if section == "Evidence":
                    card["Evidence"] = []
                    if val.startswith("- "):
                        card["Evidence"].append(val[2:].strip())
                else:
                    card[section] = val
                continue
            if section == "Evidence":
                b = re.match(r"^\s+-\s+(\S+)", line)
                if b:
                    card["Evidence"].append(b.group(1))
    return card


def main():
    fails = []
    cards = {}
    for fn in sorted(os.listdir(CARDS)):
        if not fn.endswith(".md") or fn == "README.md":
            continue
        c = parse(os.path.join(CARDS, fn))
        cid = c.get("ID", "")
        if not cid:
            fails.append(f"{fn}: missing ID")
            continue
        if cid in cards:
            fails.append(f"{fn}: duplicate ID {cid}")
        cards[cid] = c
    for cid, c in cards.items():
        st = c.get("State", "")
        if st not in STATES:
            fails.append(f"{cid}: bad State {st!r}")
        deps = [d.strip() for d in c.get("Depends-On", "").split(",") if d.strip()]
        for d in deps:
            if d.lower() in ("(none)", "none"):
                continue
            if d not in cards:
                fails.append(f"{cid}: dangling Depends-On {d}")
        if st == "done":
            ev = c.get("Evidence", [])
            if not ev:
                fails.append(f"{cid}: done without Evidence")
            for p in ev:
                if not os.path.exists(os.path.join(REPO, p)):
                    fails.append(f"{cid}: missing evidence file {p}")
    tracker = os.path.join(REPO, "plans", "tracker.md")
    if os.path.exists(tracker):
        body = open(tracker, encoding="utf-8").read()
        for cid in cards:
            if cid not in body:
                fails.append(f"{cid}: absent from plans/tracker.md")
    else:
        fails.append("plans/tracker.md missing")
    if fails:
        print("tracker:check FAIL")
        for f in fails:
            print(" -", f)
        return 1
    print(f"tracker:check PASS ({len(cards)} cards)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
