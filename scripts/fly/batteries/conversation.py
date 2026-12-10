#!/usr/bin/env python3
"""conversation.py — WP6 live browser-to-Sprite battery (D-FLY-06).

Usage: conversation.py UI_BASE
Drives the HOSTED UI like a browser: unique synthetic message,
durable round-trip through the real Sprite agent, exact scripted
reply match, SSE delivery + resume, refresh persistence. Prints
PASS per step; raises with cause on first failure. Timeouts bound
every poll. Cookies/session material never printed.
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

    def get(self, path, headers=None):
        req = urllib.request.Request(self.base + path, method="GET",
                                     headers=headers or {})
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

    def sse(self, conv, last_id="", timeout=30):
        """Open the event stream; yield (id, data) until timeout."""
        headers = {}
        if last_id:
            headers["Last-Event-ID"] = last_id
        req = urllib.request.Request(
            self.base + "/events?conv=" + urllib.parse.quote(conv),
            method="GET", headers=headers)
        events = []
        cur_id, cur_data = "", []
        deadline = time.time() + timeout
        try:
            with self.opener.open(req, timeout=timeout + 10) as r:
                if r.status != 200:
                    raise Fail(f"sse status {r.status}")
                while time.time() < deadline:
                    line = r.readline().decode(errors="replace")
                    if line == "":
                        break
                    line = line.rstrip("\n")
                    if line.startswith("id:"):
                        cur_id = line[3:].strip()
                    elif line.startswith("data:"):
                        cur_data.append(line[5:].strip())
                    elif line == "" and (cur_id or cur_data):
                        events.append((cur_id, "\n".join(cur_data)))
                        cur_id, cur_data = "", []
        except (urllib.error.HTTPError, TimeoutError, OSError) as e:
            raise Fail(f"sse failed: {e}")
        return events


def check(name, cond, detail=""):
    if not cond:
        raise Fail(f"{name}: {detail or 'failed'}")
    print(f"PASS {name}", flush=True)


def main():
    ui_base = sys.argv[1]
    b = Browser(ui_base)
    t0 = time.time()

    # 1-2. New session, unique synthetic message.
    code, page = b.get("/")
    check("w6-page-200", code == 200, f"GET / -> {code}")
    body = f"fly proof {uuid.uuid4().hex[:8]}: the lobby fountain is gurgling"
    code, acc = b.post("/send", {"body": body})
    check("w6-send-200", code == 200, f"-> {code} {acc}")
    conv = acc.get("conversation_id", "")
    check("w6-send-accepted", bool(conv), f"{acc}")
    print(f"INFO conversation={conv} elapsed={time.time()-t0:.1f}s", flush=True)

    # 3. Durable inbound (our message renders from Core state).
    _, page = b.get("/")
    check("w6-inbound-durable", body in page, "own message missing")

    # 4-9. Scripted reply arrives (Sprite agent executed, called
    # back through the proxy, Core persisted + fenced + delivered).
    deadline = time.time() + 240
    while SCRIPTED_REPLY not in page and time.time() < deadline:
        time.sleep(3)
        _, page = b.get("/")
    check("w6-agent-reply", SCRIPTED_REPLY in page,
          "no scripted reply within 240s")
    print(f"INFO reply elapsed={time.time()-t0:.1f}s", flush=True)

    # 10. SSE delivers the reply live.
    evs = b.sse(conv, timeout=30)
    joined = "\n".join(d for _, d in evs)
    check("w6-sse-reply", SCRIPTED_REPLY in joined,
          f"{len(evs)} events, reply absent")
    ids = [i for i, _ in evs if i]
    check("w6-sse-ids", len(ids) > 0, "no event ids")

    # 12. Resume is id-set based (a concurrent run update may
    # legitimately add events mid-test): from the last id, no
    # already-seen id may redeliver; from the previous id, the
    # tail id must redeliver exactly once.
    seen = set(ids)
    again = b.sse(conv, last_id=ids[-1], timeout=8)
    dups = [i for i, _ in again if i in seen]
    check("w6-resume-quiet", len(dups) == 0,
          f"duplicate delivery: {dups[:2]}")
    if len(ids) >= 2:
        rep = b.sse(conv, last_id=ids[-2], timeout=15)
        tails = [i for i, _ in rep if i == ids[-1]]
        check("w6-resume-replay", len(tails) == 1,
              f"tail replayed {len(tails)}x (want 1)")

    # 11. Refresh: conversation persists.
    _, page2 = b.get("/")
    check("w6-refresh", body in page2 and SCRIPTED_REPLY in page2,
          "conversation lost on refresh")

    print(json.dumps({"conversation": conv, "events": len(evs),
                      "elapsed_s": round(time.time() - t0, 1)}), flush=True)
    print("PASS w6-conversation-complete", flush=True)


main()
