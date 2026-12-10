#!/usr/bin/env python3
"""lifecycle.py — WP7 warm-wake battery (D-FLY-07).

Usage: lifecycle.py UI_BASE
Sends a fresh unique message and proves the warm-wake loop:
dispatch -> sprite wake -> agent exec -> callbacks -> durable
reply. Prints PASS per step + a JSON summary (run timings for
correlation with the hold sampler + service logs).
"""
import json
import sys
import time
import uuid
import urllib.request
import urllib.error
import urllib.parse
import http.cookiejar

SCRIPTED_REPLY = ("Hello from the scripted demo agent (no live model). "
                  "I received your message through Core intake.")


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
            with self.opener.open(req, timeout=60) as r:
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
    code, _ = b.get("/")
    check("w7-page-200", code == 200, f"GET / -> {code}")
    body = f"fly lifecycle {uuid.uuid4().hex[:8]}: testing warm wake"
    t_send = time.time()
    code, acc = b.post("/send", {"body": body})
    check("w7-send-200", code == 200, f"-> {code} {acc}")
    conv = acc.get("conversation_id", "")
    check("w7-send-accepted", bool(conv), f"{acc}")
    deadline = time.time() + 240
    page = ""
    while time.time() < deadline:
        _, page = b.get("/")
        if body in page:
            break
        time.sleep(2)
    check("w7-inbound-durable", body in page, "own message missing")
    deadline = time.time() + 240
    while SCRIPTED_REPLY not in page and time.time() < deadline:
        time.sleep(3)
        _, page = b.get("/")
    t_reply = time.time()
    check("w7-warm-reply", SCRIPTED_REPLY in page,
          "no scripted reply within 240s")
    print(json.dumps({"conversation": conv,
                      "send_epoch": round(t_send, 1),
                      "reply_epoch": round(t_reply, 1),
                      "reply_lag_s": round(t_reply - t_send, 1)}), flush=True)
    print("PASS w7-warm-complete", flush=True)


main()
