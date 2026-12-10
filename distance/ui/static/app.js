// POC UI: send messages, stream durable events, render idempotently.
// Rendered ids are tracked so stream replays (initial catch-up,
// reconnects) never duplicate displayed rows.
(function () {
  "use strict";
  var state = window.DEMO || { conv: "", cursor: "" };
  var seen = {};
  document.querySelectorAll("#messages li[data-id]").forEach(function (li) {
    seen[li.getAttribute("data-id")] = true;
  });
  var statusEl = document.getElementById("status");
  var listEl = document.getElementById("messages");
  var runsEl = document.getElementById("runs");

  function setStatus(t) { statusEl.textContent = t; }

  function cookie(name) {
    var parts = ("; " + document.cookie).split("; " + name + "=");
    return parts.length === 2 ? parts.pop().split(";").shift() : "";
  }

  function addMessage(m) {
    if (!m || !m.id || seen[m.id]) return;
    seen[m.id] = true;
    var li = document.createElement("li");
    li.className = m.direction === "in" ? "in" : "out";
    li.setAttribute("data-id", m.id);
    var who = document.createElement("span");
    who.className = "who";
    who.textContent = m.direction === "in" ? "You" : "Agent";
    li.appendChild(who);
    if (m.proposal_ref) {
      var pend = document.createElement("span");
      pend.className = "pend";
      pend.textContent = " (pending proposal)";
      li.appendChild(pend);
    }
    li.appendChild(document.createElement("br"));
    li.appendChild(document.createTextNode(m.body || ""));
    listEl.appendChild(li);
  }

  function upsertRun(r) {
    if (!r || !r.id) return;
    var sel = 'div[data-run="' + r.id + '"]';
    var div = runsEl.querySelector(sel);
    if (!div) {
      div = document.createElement("div");
      div.setAttribute("data-run", r.id);
      runsEl.appendChild(div);
    }
    div.textContent = "run " + r.id + ": " + r.status + (r.reason ? " (" + r.reason + ")" : "");
  }

  var es = null;
  function connect() {
    if (!state.conv || es) return;
    var url = "/events?conv=" + encodeURIComponent(state.conv);
    if (state.cursor) url += "&cursor=" + encodeURIComponent(state.cursor);
    es = new EventSource(url);
    es.onopen = function () { setStatus("connected"); };
    es.onerror = function () { setStatus("reconnecting…"); };
    es.addEventListener("message", function (ev) {
      try { addMessage(JSON.parse(ev.data)); } catch (e) { /* ignore */ }
    });
    es.addEventListener("run", function (ev) {
      try { upsertRun(JSON.parse(ev.data)); } catch (e) { /* ignore */ }
    });
  }

  document.getElementById("send").addEventListener("submit", function (ev) {
    ev.preventDefault();
    var input = document.getElementById("body");
    var body = input.value.trim();
    if (!body) return;
    input.value = "";
    fetch("/send", {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-CSRF-Token": cookie("csrf") },
      body: JSON.stringify({ conversation_id: state.conv, body: body })
    }).then(function (resp) {
      if (!resp.ok) throw new Error("send failed: " + resp.status);
      return resp.json();
    }).then(function (acc) {
      if (acc && acc.conversation_id) {
        if (state.conv !== acc.conversation_id) {
          state.conv = acc.conversation_id;
          if (es) { es.close(); es = null; }
        }
        connect();
      }
    }).catch(function (err) { setStatus(String(err)); });
  });

  function runDemo(path, body, resEl) {
    resEl.textContent = "running…";
    fetch(path, {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-CSRF-Token": cookie("csrf") },
      body: JSON.stringify(body || {})
    }).then(function (resp) {
      if (!resp.ok) throw new Error("demo failed: " + resp.status);
      return resp.json();
    }).then(function (out) {
      resEl.textContent = JSON.stringify(out);
    }).catch(function (err) { resEl.textContent = String(err); });
  }

  document.querySelector('button[data-op="a"]').addEventListener("click", function () {
    var title = document.getElementById("title-a").value.trim();
    runDemo("/demo/a", { title: title }, document.getElementById("res-a"));
  });

  document.querySelector('button[data-op="c"]').addEventListener("click", function () {
    runDemo("/demo/c", {}, document.getElementById("res-c"));
  });

  var approval = { execRef: "", requestId: "" };
  var approveBtn = document.querySelector('button[data-op="d-approve"]');
  var rejectBtn = document.querySelector('button[data-op="d-reject"]');
  var resD = document.getElementById("res-d");
  document.querySelector('button[data-op="d-start"]').addEventListener("click", function () {
    resD.textContent = "starting…";
    approveBtn.disabled = true;
    rejectBtn.disabled = true;
    fetch("/demo/d-start", {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-CSRF-Token": cookie("csrf") },
      body: JSON.stringify({})
    }).then(function (resp) {
      if (!resp.ok) throw new Error("start failed: " + resp.status);
      return resp.json();
    }).then(function (out) {
      approval.execRef = out.exec_ref;
      approval.requestId = out.request_id;
      approveBtn.disabled = false;
      rejectBtn.disabled = false;
      resD.textContent = "waiting for decision on " + out.request_id;
    }).catch(function (err) { resD.textContent = String(err); });
  });
  function decide(decision) {
    if (!approval.execRef) return;
    approveBtn.disabled = true;
    rejectBtn.disabled = true;
    runDemo("/demo/d-decide", { exec_ref: approval.execRef, request_id: approval.requestId, decision: decision }, resD);
  }
  approveBtn.addEventListener("click", function () { decide("approve"); });
  rejectBtn.addEventListener("click", function () { decide("reject"); });

  connect();
})();
