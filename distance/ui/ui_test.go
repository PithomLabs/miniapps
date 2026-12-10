package ui

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// stubCore is a scripted uiapi wire double (test-only): captures
// sends, serves canned reads, streams canned SSE frames.
type stubCore struct {
	t *testing.T

	currentID string
	conv      map[string]any
	sends     []map[string]any
	frames    []string // raw SSE frame bodies (without trailing blank)
	lastIDs   []string // forwarded resume cursors, per events call
	pingOK    bool

	demoCreates  []map[string]any
	demoGets     []map[string]any
	demoStarts   []map[string]any
	demoFlowKeys []map[string]any
	demoDecides  []map[string]any
	demoStatus   map[string]string
	demoFail     bool
	decideFails  int
}

func (s *stubCore) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if !s.pingOK {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /v1/ui/conversation", func(w http.ResponseWriter, r *http.Request) {
		s.checkAuth(w, r)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"conversation_id": s.currentID, "state": "active_agent", "generation": 0})
	})
	mux.HandleFunc("GET /v1/ui/conversations/{id}", func(w http.ResponseWriter, r *http.Request) {
		s.checkAuth(w, r)
		_ = json.NewEncoder(w).Encode(s.conv)
	})
	mux.HandleFunc("POST /v1/ui/messages", func(w http.ResponseWriter, r *http.Request) {
		s.checkAuth(w, r)
		var m map[string]any
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s.sends = append(s.sends, m)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"conversation_id": "cv_stub", "message_id": "ms_stub",
			"run_id": "rn_stub", "is_new": true, "dispatched": true})
	})
	mux.HandleFunc("POST /v1/demo/request.create", func(w http.ResponseWriter, r *http.Request) {
		s.checkAuth(w, r)
		if s.demoFail {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		s.demoCreates = append(s.demoCreates, m)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": m["request_id"], "title": m["title"], "status": "new"})
	})
	mux.HandleFunc("POST /v1/demo/request.get", func(w http.ResponseWriter, r *http.Request) {
		s.checkAuth(w, r)
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		s.demoGets = append(s.demoGets, m)
		status, ok := s.demoStatus[m["request_id"].(string)]
		if !ok {
			status = "new"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": m["request_id"], "title": "stub-title", "status": status})
	})
	mux.HandleFunc("POST /v1/demo/request.approval-start", func(w http.ResponseWriter, r *http.Request) {
		s.checkAuth(w, r)
		if s.demoFail {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		s.demoFlowKeys = append(s.demoFlowKeys, m)
		id, _ := m["request_id"].(string)
		if s.demoStatus == nil {
			s.demoStatus = map[string]string{}
		}
		s.demoStatus[id] = "new"
		_ = json.NewEncoder(w).Encode(map[string]any{
			"key": "approval:" + id, "exec_ref": "v1:stub-" + id})
	})
	mux.HandleFunc("POST /v1/demo/request.approval-decide", func(w http.ResponseWriter, r *http.Request) {
		s.checkAuth(w, r)
		if s.decideFails > 0 {
			s.decideFails--
			w.WriteHeader(http.StatusUnprocessableEntity)
			return
		}
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		s.demoDecides = append(s.demoDecides, m)
		ref, _ := m["exec_ref"].(string)
		dec, _ := m["decision"].(string)
		id := strings.TrimPrefix(ref, "v1:stub-")
		if dec == "approve" {
			s.demoStatus[id] = "approved"
		} else if dec == "reject" {
			s.demoStatus[id] = "rejected"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"applied": true})
	})
	mux.HandleFunc("POST /v1/demo/request.import-start", func(w http.ResponseWriter, r *http.Request) {
		s.checkAuth(w, r)
		if s.demoFail {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		s.demoStarts = append(s.demoStarts, m)
		_ = json.NewEncoder(w).Encode(map[string]any{"key": "v1:stub-batch"})
	})
	mux.HandleFunc("GET /v1/ui/conversations/{id}/events", func(w http.ResponseWriter, r *http.Request) {
		s.checkAuth(w, r)
		last := r.Header.Get("Last-Event-ID")
		if last == "" {
			last = r.URL.Query().Get("cursor")
		}
		s.lastIDs = append(s.lastIDs, last)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, f := range s.frames {
			_, _ = fmt.Fprintf(w, "%s\n\n", f)
		}
	})
	return mux
}

func (s *stubCore) checkAuth(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer test-service-token-32bytes!!" {
		w.WriteHeader(http.StatusUnauthorized)
	}
}

var testSecret = []byte("test-session-secret-32bytes!!!!!")

func testUI(t *testing.T, stub *stubCore) (*Server, *httptest.Server) {
	t.Helper()
	core := httptest.NewServer(stub.handler())
	t.Cleanup(core.Close)
	srv, err := New(Config{
		CoreBase: core.URL, ServiceToken: "test-service-token-32bytes!!",
		SessionSecret: testSecret,
	})
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(srv.Routes())
	t.Cleanup(front.Close)
	return srv, front
}

// visit fetches / and returns did + csrf cookies.
func visit(t *testing.T, front string) (*http.Cookie, *http.Cookie) {
	t.Helper()
	resp, err := http.Get(front + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	var did, csrf *http.Cookie
	for _, c := range resp.Cookies() {
		switch c.Name {
		case "did":
			did = c
		case "csrf":
			csrf = c
		}
	}
	if did == nil || csrf == nil {
		t.Fatalf("mint missing: %+v", resp.Cookies())
	}
	return did, csrf
}

// TestUISession proves first visits mint session + CSRF cookies
// and revisit with a valid session mints nothing new.
func TestUISession(t *testing.T) {
	stub := &stubCore{pingOK: true}
	_, front := testUI(t, stub)
	did, _ := visit(t, front.URL)
	if did.HttpOnly != true {
		t.Fatalf("session cookie must be HttpOnly")
	}
	req, _ := http.NewRequest("GET", front.URL+"/", nil)
	req.AddCookie(did)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	for _, c := range resp.Cookies() {
		if c.Name == "did" {
			t.Fatalf("valid session re-minted")
		}
	}
	// Forged sessions re-mint (fail-closed, never honored).
	req2, _ := http.NewRequest("POST", front.URL+"/send",
		strings.NewReader(`{"body":"x"}`))
	req2.AddCookie(&http.Cookie{Name: "did", Value: "forged.payload.sig"})
	req2.Header.Set("X-CSRF-Token", "x")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("forged session: %d (want 401)", resp2.StatusCode)
	}
}

// TestUICSRF proves mutations need session + matching double-
// submit token, and that sends relay with a server-minted unique
// client_ref (never browser-minted).
func TestUICSRF(t *testing.T) {
	stub := &stubCore{pingOK: true}
	_, front := testUI(t, stub)
	did, csrf := visit(t, front.URL)

	send := func(d *http.Cookie, tok string, body string) int {
		req, _ := http.NewRequest("POST", front.URL+"/send", strings.NewReader(body))
		if d != nil {
			req.AddCookie(d)
		}
		if tok != "" {
			req.AddCookie(&http.Cookie{Name: "csrf", Value: csrf.Value})
			req.Header.Set("X-CSRF-Token", tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	if code := send(nil, "", `{"body":"x"}`); code != 401 {
		t.Fatalf("no session: %d (want 401)", code)
	}
	if code := send(did, "", `{"body":"x"}`); code != 403 {
		t.Fatalf("no csrf: %d (want 403)", code)
	}
	if code := send(did, "wrong", `{"body":"x"}`); code != 403 {
		t.Fatalf("mismatch csrf: %d (want 403)", code)
	}
	if code := send(did, csrf.Value, `{"body":"hello"}`); code != 200 {
		t.Fatalf("valid send: %d (want 200)", code)
	}
	if code := send(did, csrf.Value, `{"body":"again"}`); code != 200 {
		t.Fatalf("second send: %d (want 200)", code)
	}
	if len(stub.sends) != 2 {
		t.Fatalf("relayed sends: %d (want 2)", len(stub.sends))
	}
	r1, _ := stub.sends[0]["client_ref"].(string)
	r2, _ := stub.sends[1]["client_ref"].(string)
	if r1 == "" || r2 == "" || r1 == r2 || !strings.HasPrefix(r1, "web_") {
		t.Fatalf("client refs: %q %q (want unique web_*)", r1, r2)
	}
	if stub.sends[0]["body"] != "hello" {
		t.Fatalf("relayed body: %+v", stub.sends[0])
	}
}

// TestUIEscaping proves message bodies render HTML-escaped (a
// stored XSS body must not execute).
func TestUIEscaping(t *testing.T) {
	stub := &stubCore{pingOK: true, currentID: "cv_x", conv: map[string]any{
		"conversation": map[string]any{"id": "cv_x", "state": "active_agent", "generation": 0},
		"messages": []any{map[string]any{
			"id": "ms_1", "direction": "in", "body": `<script>alert(1)</script>`,
			"sent_at": "2026-01-01T00:00:00Z", "created_at": "2026-01-01T00:00:00Z",
		}},
		"runs": []any{},
	}}
	_, front := testUI(t, stub)
	resp, err := http.Get(front.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	html := string(raw)
	if strings.Contains(html, "<script>alert(1)</script>") {
		t.Fatalf("raw script tag rendered")
	}
	if !strings.Contains(html, "&lt;script&gt;") {
		t.Fatalf("escaped body missing")
	}
}

// TestUIPage proves the page renders conversation state, messages,
// runs, and the resume cursor for the event stream.
func TestUIPage(t *testing.T) {
	stub := &stubCore{pingOK: true, currentID: "cv_p", conv: map[string]any{
		"conversation": map[string]any{"id": "cv_p", "state": "active_agent", "generation": 1},
		"messages": []any{map[string]any{
			"id": "ms_1", "direction": "in", "body": "hi",
			"sent_at": "2026-01-01T00:00:00Z", "created_at": "2026-01-01T00:00:01Z",
		}, map[string]any{
			"id": "ms_2", "direction": "out", "body": "hello back",
			"proposal_ref": "pr_x",
			"sent_at":      "2026-01-01T00:00:02Z", "created_at": "2026-01-01T00:00:03Z",
		}},
		"runs": []any{map[string]any{
			"id": "rn_1", "status": "succeeded", "reason": "",
			"updated_at": "2026-01-01T00:00:04Z",
		}},
	}}
	_, front := testUI(t, stub)
	resp, err := http.Get(front.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	html := string(raw)
	for _, want := range []string{"cv_p", "hi", "hello back", "(pending proposal)", "rn_1", "succeeded", "API v3 demonstrations"} {
		if !strings.Contains(html, want) {
			t.Fatalf("page missing %q", want)
		}
	}
	if !strings.Contains(html, "m=2026-01-01T00:00:03Z|ms_2;r=2026-01-01T00:00:04Z|rn_1") {
		t.Fatalf("resume cursor missing/wrong")
	}
	// Empty state: no conversation yet → page renders, no rows.
	stub2 := &stubCore{pingOK: true, conv: map[string]any{
		"conversation": map[string]any{"id": "", "state": "", "generation": 0},
		"messages":     []any{}, "runs": []any{},
	}}
	_, front2 := testUI(t, stub2)
	resp2, err := http.Get(front2.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != 200 {
		t.Fatalf("empty page: %d", resp2.StatusCode)
	}
}

// TestUISSERelay proves the relay forwards Core frames untouched
// and forwards the resume cursor (header preferred, ?cursor= else).
func TestUISSERelay(t *testing.T) {
	stub := &stubCore{pingOK: true, frames: []string{
		"id: c1\nevent: message\ndata: {\"id\":\"ms_9\",\"body\":\"streamed\"}",
		"id: c2\nevent: run\ndata: {\"id\":\"rn_9\",\"status\":\"running\"}",
	}}
	_, front := testUI(t, stub)
	did, _ := visit(t, front.URL)

	get := func(lastID, query string) []string {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		url := front.URL + "/events?conv=cv_x" + query
		req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
		req.AddCookie(did)
		if lastID != "" {
			req.Header.Set("Last-Event-ID", lastID)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
			t.Fatalf("content-type: %q", ct)
		}
		var lines []string
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if l := sc.Text(); l != "" {
				lines = append(lines, l)
			}
			if len(lines) == 6 {
				break
			}
		}
		return lines
	}
	lines := get("cursor-abc", "")
	if len(lines) != 6 || !strings.Contains(strings.Join(lines, "\n"), "streamed") {
		t.Fatalf("relayed frames: %q", lines)
	}
	if len(stub.lastIDs) != 1 || stub.lastIDs[0] != "cursor-abc" {
		t.Fatalf("forwarded cursor: %q", stub.lastIDs)
	}
	get("", "&cursor=cursor-q")
	if len(stub.lastIDs) != 2 || stub.lastIDs[1] != "cursor-q" {
		t.Fatalf("query cursor: %q", stub.lastIDs)
	}
	// No session → 401 (never streams).
	req, _ := http.NewRequest("GET", front.URL+"/events?conv=cv_x", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("no-session events: %d (want 401)", resp.StatusCode)
	}
}

// TestUIReady proves readiness reflects Core reachability.
func TestUIReady(t *testing.T) {
	stub := &stubCore{pingOK: true}
	_, front := testUI(t, stub)
	if resp, err := http.Get(front.URL + "/readyz"); err != nil || resp.StatusCode != 200 {
		t.Fatalf("ready: %v", err)
	} else {
		resp.Body.Close()
	}
	stub.pingOK = false
	if resp, err := http.Get(front.URL + "/readyz"); err != nil || resp.StatusCode != 503 {
		t.Fatalf("unready: %v", err)
	} else {
		resp.Body.Close()
	}
}

// TestUIDBFree pins the UI/Edge dependency boundary: production UI
// code must not import database drivers, Core/Agent privates, the
// stores, or Studio modules (HTTP + stdlib only). Test files stay
// exempt (httptest + go tooling live there).
func TestUIDBFree(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps",
		"github.com/PithomLabs/miniapps/distance/ui").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	forbidden := []string{
		"jackc/pgx", "database/sql",
		"miniapps/distance/db", "miniapps/distance/core",
		"miniapps/distance/agent", "miniapp-studio",
	}
	var bad []string
	for _, line := range strings.Split(string(out), "\n") {
		for _, f := range forbidden {
			if strings.Contains(line, f) {
				bad = append(bad, line)
			}
		}
	}
	if len(bad) > 0 {
		t.Fatalf("forbidden UI deps:\n%s", strings.Join(bad, "\n"))
	}
}

// TestUIDemoA proves the Class A relay: session + CSRF enforced,
// Core create + readback both fire with a server-minted unique id,
// and the readback renders in the result.
func TestUIDemoA(t *testing.T) {
	stub := &stubCore{pingOK: true}
	_, front := testUI(t, stub)
	did, csrf := visit(t, front.URL)

	call := func(d *http.Cookie, tok string, body string) (int, map[string]any) {
		req, _ := http.NewRequest("POST", front.URL+"/demo/a", strings.NewReader(body))
		if d != nil {
			req.AddCookie(d)
		}
		if tok != "" {
			req.AddCookie(&http.Cookie{Name: "csrf", Value: csrf.Value})
			req.Header.Set("X-CSRF-Token", tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	if code, _ := call(nil, "", `{"title":"x"}`); code != 401 {
		t.Fatalf("no session: %d (want 401)", code)
	}
	if code, _ := call(did, "wrong", `{"title":"x"}`); code != 403 {
		t.Fatalf("bad csrf: %d (want 403)", code)
	}
	code, out := call(did, csrf.Value, `{"title":"faucet"}`)
	if code != 200 {
		t.Fatalf("demo/a: %d %+v", code, out)
	}
	req, _ := out["request"].(map[string]any)
	if req["title"] != "stub-title" || req["id"] == "" {
		t.Fatalf("result: %+v", out)
	}
	if len(stub.demoCreates) != 1 || len(stub.demoGets) != 1 {
		t.Fatalf("core calls: %d creates %d gets", len(stub.demoCreates), len(stub.demoGets))
	}
	cid, _ := stub.demoCreates[0]["request_id"].(string)
	gid, _ := stub.demoGets[0]["request_id"].(string)
	if cid == "" || cid != gid || !strings.HasPrefix(cid, "req_") {
		t.Fatalf("ids: create=%q get=%q (want shared req_*)", cid, gid)
	}
	if stub.demoCreates[0]["title"] != "faucet" {
		t.Fatalf("title: %+v", stub.demoCreates[0])
	}
	// Core failure → 502 (never a false success).
	stub.demoFail = true
	if code, _ := call(did, csrf.Value, `{"title":"x"}`); code != 502 {
		t.Fatalf("core down: %d (want 502)", code)
	}
}

// TestUIDemoC proves the Class C relay: session + CSRF enforced,
// Core import-start fires once with a server-minted tag, all three
// fixture ids read back, and the count comes from readback truth.
func TestUIDemoC(t *testing.T) {
	stub := &stubCore{pingOK: true}
	_, front := testUI(t, stub)
	did, csrf := visit(t, front.URL)

	call := func(d *http.Cookie, tok string) (int, map[string]any) {
		req, _ := http.NewRequest("POST", front.URL+"/demo/c", strings.NewReader(`{}`))
		if d != nil {
			req.AddCookie(d)
		}
		if tok != "" {
			req.AddCookie(&http.Cookie{Name: "csrf", Value: csrf.Value})
			req.Header.Set("X-CSRF-Token", tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	if code, _ := call(nil, ""); code != 401 {
		t.Fatalf("no session: %d (want 401)", code)
	}
	if code, _ := call(did, "wrong"); code != 403 {
		t.Fatalf("bad csrf: %d (want 403)", code)
	}
	code, out := call(did, csrf.Value)
	if code != 200 {
		t.Fatalf("demo/c: %d %+v", code, out)
	}
	if out["imported"] != float64(3) || out["key"] != "v1:stub-batch" {
		t.Fatalf("result: %+v", out)
	}
	if len(stub.demoStarts) != 1 {
		t.Fatalf("starts: %d (want 1)", len(stub.demoStarts))
	}
	tag, _ := stub.demoStarts[0]["run_tag"].(string)
	if tag == "" || !strings.HasPrefix(tag, "tag_") {
		t.Fatalf("tag: %q (want server-minted tag_*)", tag)
	}
	var gotIDs []string
	for _, g := range stub.demoGets {
		id, _ := g["request_id"].(string)
		gotIDs = append(gotIDs, id)
	}
	for _, want := range []string{"rec-001", "rec-002", "rec-003"} {
		found := false
		for _, id := range gotIDs {
			found = found || id == want
		}
		if !found {
			t.Fatalf("readbacks %q missing %s", gotIDs, want)
		}
	}
	stub.demoFail = true
	if code, _ := call(did, csrf.Value); code != 502 {
		t.Fatalf("core down: %d (want 502)", code)
	}
}

// TestUIDemoD proves the Class D relay: start creates + starts
// (exec ref returned), decide delivers + polls to the applied
// status; session + CSRF enforced; bad decisions 400.
func TestUIDemoD(t *testing.T) {
	stub := &stubCore{pingOK: true}
	_, front := testUI(t, stub)
	did, csrf := visit(t, front.URL)

	call := func(path string, d *http.Cookie, tok, body string) (int, map[string]any) {
		req, _ := http.NewRequest("POST", front.URL+path, strings.NewReader(body))
		if d != nil {
			req.AddCookie(d)
		}
		if tok != "" {
			req.AddCookie(&http.Cookie{Name: "csrf", Value: csrf.Value})
			req.Header.Set("X-CSRF-Token", tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	if code, _ := call("/demo/d-start", nil, "", `{}`); code != 401 {
		t.Fatalf("start no session: %d (want 401)", code)
	}
	if code, _ := call("/demo/d-decide", did, "wrong", `{}`); code != 403 {
		t.Fatalf("decide bad csrf: %d (want 403)", code)
	}
	code, started := call("/demo/d-start", did, csrf.Value, `{"title":"ship it"}`)
	if code != 200 {
		t.Fatalf("start: %d %+v", code, started)
	}
	reqID, _ := started["request_id"].(string)
	ref, _ := started["exec_ref"].(string)
	if reqID == "" || ref == "" || !strings.HasPrefix(ref, "v1:stub-") {
		t.Fatalf("started: %+v", started)
	}
	if len(stub.demoFlowKeys) != 1 {
		t.Fatalf("starts: %d (want 1)", len(stub.demoFlowKeys))
	}
	code, decided := call("/demo/d-decide", did, csrf.Value,
		`{"exec_ref":"`+ref+`","request_id":"`+reqID+`","decision":"approve"}`)
	if code != 200 {
		t.Fatalf("decide: %d %+v", code, decided)
	}
	if decided["decision"] != "approve" || decided["status"] != "approved" {
		t.Fatalf("decided: %+v", decided)
	}
	if len(stub.demoDecides) != 1 {
		t.Fatalf("decides: %d (want 1)", len(stub.demoDecides))
	}
	// Early decide (flow row not started yet) retries into success.
	stub.decideFails = 2
	code, decided = call("/demo/d-decide", did, csrf.Value,
		`{"exec_ref":"`+ref+`","request_id":"`+reqID+`","decision":"reject"}`)
	if code != 200 || decided["status"] != "rejected" {
		t.Fatalf("retry decide: %d %+v", code, decided)
	}
	if len(stub.demoDecides) != 2 {
		t.Fatalf("decides after retry: %d (want 2)", len(stub.demoDecides))
	}
	if code, _ := call("/demo/d-decide", did, csrf.Value,
		`{"exec_ref":"`+ref+`","request_id":"`+reqID+`","decision":"maybe"}`); code != 400 {
		t.Fatalf("bad decision: %d (want 400)", code)
	}
	stub.demoFail = true
	if code, _ := call("/demo/d-start", did, csrf.Value, `{}`); code != 502 {
		t.Fatalf("core down: %d (want 502)", code)
	}
}

// TestUIContractPins ensures every DTO field the page renders
// exists on the wire shape (page/template drift fails here, not
// silently in production).
func TestUIContractPins(t *testing.T) {
	var m CoreMessage
	raw := []byte(`{"id":"a","direction":"in","body":"b","sent_at":"s","status":"st","proposal_ref":"p","created_at":"c"}`)
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.Status == nil || *m.Status != "st" || m.ProposalRef == nil {
		t.Fatalf("message dto: %+v", m)
	}
	var buf bytes.Buffer
	_ = json.NewEncoder(&buf).Encode(CoreAcceptance{ConversationID: "c"})
	if !strings.Contains(buf.String(), "conversation_id") {
		t.Fatalf("acceptance dto: %s", buf.String())
	}
}
