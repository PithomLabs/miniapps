#!/usr/bin/env python3
"""check.py — scripted local proof for the POC demo (D-REF-07).

Usage: check.py UI_BASE CORE_BASE NOTIFY_BASE (from demo.sh test).
Drives the RUNNING demo over HTTP like a browser: session + CSRF,
conversation round-trip with the scripted sidecar agent, all four
API v3 example actions, and the negative battery. Every step prints
PASS or raises with the cause (exit nonzero on first failure).
Timeouts bound every poll; nothing sleeps blindly. Cookie values
are never printed (session material stays out of transcripts).
"""
import json
import sys
import time
import urllib.request
import urllib.error
import http.cookiejar


class Fail(Exception):
    pass


class Browser:
    def __init__(self, base):
        self.base = base
        self.jar = http.cookiejar.CookieJar()
        self.opener = urllib.request.build_opener(
            urllib.request.HTTPCookieProcessor(self.jar))

    def csrf(self):
        for c in self.jar:
            if c.name == "csrf":
                return c.value
        raise Fail("no csrf cookie minted")

    def get(self, path):
        req = urllib.request.Request(self.base + path, method="GET")
        try:
            with self.opener.open(req, timeout=15) as r:
                return r.status, r.read().decode()
        except urllib.error.HTTPError as e:
            return e.code, e.read().decode(errors="replace")

    def post(self, path, body, csrf=True):
        raw = json.dumps(body).encode()
        req = urllib.request.Request(self.base + path, data=raw, method="POST",
                                     headers={"Content-Type": "application/json"})
        if csrf:
            req.add_header("X-CSRF-Token", self.csrf())
        try:
            with self.opener.open(req, timeout=120) as r:
                return r.status, json.loads(r.read().decode() or "{}")
        except urllib.error.HTTPError as e:
            return e.code, {}


def check(name, cond, detail=""):
    if not cond:
        raise Fail(f"{name}: {detail or 'failed'}")
    print(f"PASS {name}", flush=True)


def main():
    ui_base, core_base, notify_base = sys.argv[1], sys.argv[2], sys.argv[3]
    b = Browser(ui_base)

    # 1. Page + session + all examples enabled.
    code, page = b.get("/")
    check("page-200", code == 200, f"GET / -> {code}")
    for want in ("Reference Miniapp", "Agent conversation",
                 "A \u00b7 Query / Command", "B \u00b7 Job",
                 "C \u00b7 Batch", "D \u00b7 Flow"):
        check(f"page-has-{want[:8]}", want in page, "missing")
    check("examples-enabled", "not implemented yet" not in page,
          "a demo button is still disabled")

    # 2. Negative battery (no creds, no bypass).
    code, _ = b.post("/send", {"body": "x"}, csrf=False)
    check("send-csrf-403", code == 403, f"-> {code}")
    naked = Browser(ui_base)  # no session cookie
    code, _ = naked.post("/send", {"body": "x"}, csrf=False)
    check("send-session-401", code == 401, f"-> {code}")
    for path in ("/v1/demo/request.create", "/v1/ui/messages"):
        req = urllib.request.Request(core_base + path, data=b"{}",
                                     method="POST",
                                     headers={"Content-Type": "application/json"})
        try:
            with urllib.request.urlopen(req, timeout=15):
                code = 200
        except urllib.error.HTTPError as e:
            code = e.code
        check(f"core-gate-401{path[-8:]}", code == 401, f"{path} -> {code}")

    # 3. Conversation round-trip (scripted sidecar agent replies).
    code, acc = b.post("/send", {"body": "hello demo"})
    check("send-200", code == 200, f"-> {code} {acc}")
    check("send-accepted", bool(acc.get("conversation_id")),
          f"{acc}")
    deadline = time.time() + 90
    seen = False
    while time.time() < deadline:
        _, page = b.get("/")
        if "scripted demo agent" in page:
            seen = True
            break
        time.sleep(2)
    check("agent-reply", seen, "no scripted reply within 90s")

    # 4. Class A: create + readback.
    code, out = b.post("/demo/a", {"title": "check faucet"})
    req = (out or {}).get("request", {})
    check("demo-a", code == 200 and req.get("title") == "check faucet"
          and req.get("status") == "new", f"{code} {out}")

    # 5. Class B executes (stub got the ack Effect for our request).
    req_id = req.get("id", "")
    deadline = time.time() + 60
    got = False
    while time.time() < deadline:
        with urllib.request.urlopen(notify_base + "/received",
                                    timeout=15) as r:
            recs = json.loads(r.read().decode())
        if any(m.get("request_id") == req_id for m in recs):
            got = True
            break
        time.sleep(2)
    check("demo-b-effect", got, f"no stub receipt for {req_id}")

    # 6. Class C: import three.
    code, out = b.post("/demo/c", {})
    check("demo-c", code == 200 and out.get("imported") == 3,
          f"{code} {out}")

    # 7. Class D: approve one, reject another.
    for decision, want in (("approve", "approved"),
                           ("reject", "rejected")):
        code, started = b.post("/demo/d-start", {"title": "check " + decision})
        ref = (started or {}).get("exec_ref", "")
        rid = (started or {}).get("request_id", "")
        check(f"d-start-{decision}", code == 200 and ref and rid,
              f"{code} {started}")
        code, out = b.post("/demo/d-decide", {"exec_ref": ref,
                                              "request_id": rid,
                                              "decision": decision})
        check(f"d-{decision}", code == 200 and out.get("status") == want,
              f"{code} {out}")

    print("demo:test ALL GREEN", flush=True)


if __name__ == "__main__":
    try:
        main()
    except Fail as e:
        print(f"FAIL {e}", flush=True)
        sys.exit(1)
