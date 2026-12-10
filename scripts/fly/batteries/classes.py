#!/usr/bin/env python3
"""classes.py — WP8 hosted A-D battery, browser phase (D-FLY-08).

Usage: classes.py UI_BASE
Drives the HOSTED UI: Class A create+readback, Class C import,
Class D approve+reject flows, SSE liveness. Prints PASS per step
plus a JSON summary (ids + outcomes for the wrapper's B-proof,
restart, and persistence checks).
"""
import json
import sys
import time
import uuid
import urllib.request
import urllib.error
import urllib.parse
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
            with self.opener.open(req, timeout=30) as r:
                return r.status, r.read().decode()
        except urllib.error.HTTPError as e:
            return e.code, e.read().decode(errors="replace")

    def post(self, path, body):
        raw = json.dumps(body).encode()
        req = urllib.request.Request(self.base + path, data=raw, method="POST",
                                     headers={"Content-Type": "application/json",
                                              "X-CSRF-Token": self.csrf()})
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
    ui_base = sys.argv[1]
    b = Browser(ui_base)
    tag = uuid.uuid4().hex[:8]
    code, _ = b.get("/")
    check("w8-page-200", code == 200, f"GET / -> {code}")

    # A: create + readback (relay does both; one round trip).
    code, out = b.post("/demo/a", {"title": f"fly w8 {tag}"})
    req = (out or {}).get("request", {})
    check("w8-a", code == 200 and req.get("title") == f"fly w8 {tag}"
          and req.get("status") == "new" and req.get("id"),
          f"{code} {out}")
    request_id = req["id"]

    # C: import the three stable records.
    code, out = b.post("/demo/c", {})
    check("w8-c", code == 200 and out.get("imported") == 3
          and out.get("ids") == ["rec-001", "rec-002", "rec-003"],
          f"{code} {out}")

    # D: approve one flow, reject another.
    flows = {}
    for decision, want in (("approve", "approved"), ("reject", "rejected")):
        code, started = b.post("/demo/d-start", {"title": f"fly w8 {tag} {decision}"})
        ref = (started or {}).get("exec_ref", "")
        rid = (started or {}).get("request_id", "")
        check(f"w8-d-start-{decision}", code == 200 and ref and rid,
              f"{code} {started}")
        code, out = b.post("/demo/d-decide", {"exec_ref": ref,
                                              "request_id": rid,
                                              "decision": decision})
        check(f"w8-d-{decision}", code == 200 and out.get("status") == want,
              f"{code} {out}")
        flows[decision] = {"exec_ref": ref, "request_id": rid, "status": want}

    # SSE liveness (rigorous resume proven in WP6; here: the
    # stream opens and flows after all four classes ran).
    code, acc = b.post("/send", {"body": f"fly w8 {tag} sse ping"})
    check("w8-send-200", code == 200, f"-> {code}")
    conv = acc.get("conversation_id", "")
    check("w8-send-accepted", bool(conv), f"{acc}")
    req = urllib.request.Request(
        ui_base + "/events?conv=" + urllib.parse.quote(conv), method="GET")
    try:
        with b.opener.open(req, timeout=40) as r:
            if r.status != 200:
                raise Fail(f"sse status {r.status}")
            deadline = time.time() + 25
            got = 0
            while time.time() < deadline and got < 2:
                line = r.readline().decode(errors="replace")
                if line == "":
                    break
                if line.startswith("id:"):
                    got += 1
    except (urllib.error.HTTPError, TimeoutError, OSError) as e:
        raise Fail(f"sse failed: {e}")
    check("w8-sse-live", got >= 1, "no events flowed")

    print(json.dumps({"a_request_id": request_id, "flows": flows,
                      "conversation": conv}), flush=True)
    print("PASS w8-browser-complete", flush=True)


main()
