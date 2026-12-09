package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PithomLabs/miniapps/distance/agent/tools"
)

// coreDouble is a scripted Core agent-service: per-path handlers +
// request journal (auth header + body per call, in order).
type coreDouble struct {
	mu   sync.Mutex
	h    map[string]http.HandlerFunc
	recs []recordedCall
}

type recordedCall struct {
	Path string
	Auth string
	Body []byte
}

func newDouble() *coreDouble {
	return &coreDouble{h: map[string]http.HandlerFunc{}}
}

func (d *coreDouble) on(path string, fn http.HandlerFunc) {
	d.h[path] = func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		d.mu.Lock()
		d.recs = append(d.recs, recordedCall{r.URL.Path, r.Header.Get("Authorization"), body})
		d.mu.Unlock()
		fn(w, r)
	}
}

func (d *coreDouble) server(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fn, ok := d.h[r.URL.Path]; ok {
			fn(w, r)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
}

func (d *coreDouble) calls() []recordedCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]recordedCall(nil), d.recs...)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

func testClient(t *testing.T, srv *httptest.Server) *Client {
	t.Helper()
	c, err := New(srv.URL, "bootstrap-test-token", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLoopbackPin(t *testing.T) {
	for _, ok := range []string{
		"http://127.0.0.1:8080", "http://127.0.0.1", "http://localhost:9",
		"http://[::1]:8", "http://LOCALHOST:9",
	} {
		if _, err := New(ok, "b", 0); err != nil {
			t.Fatalf("%s: %v (want accept)", ok, err)
		}
	}
	for _, bad := range []string{
		"http://example.com", "http://10.0.0.1:8", "http://0.0.0.0:8",
		"https://127.0.0.1:8", "unix:///tmp/x", "http://[::]:8", "://bad",
	} {
		if _, err := New(bad, "b", 0); err == nil {
			t.Fatalf("%s: accepted (want refusal)", bad)
		}
	}
	if _, err := New("http://127.0.0.1:8", "", 0); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("empty bootstrap: %v", err)
	}
}

func TestDrainHappy(t *testing.T) {
	d := newDouble()
	d.on("/v1/drain", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{
			"run_id": "rn_1", "tenant": "tn_1", "conversation_id": "cv_1",
			"epoch": 2, "token": "tok-abc", "expires_at": "2030-01-01T00:01:00Z",
			"claimed_by": "test",
			"context": map[string]any{
				"run":          map[string]any{"id": "rn_1", "status": "running", "generation_at_start": 1},
				"conversation": map[string]any{"id": "cv_1", "state": "active_agent", "generation": 1},
				"knowledge":    map[string]any{"digest": "sha256:k", "content": "KB"},
				"policy":       map[string]any{"digest": "sha256:p", "content": "POL"},
				"checkpoint": []any{map[string]any{"turn_seq": 1, "tool_idx": 0,
					"tool_call_id": "tc_1_0", "tool": "book", "input": `{}`, "intent": `{}`,
					"attempt_key": "turn-1"}},
				"tool_results": []any{map[string]any{"tool_call_id": "tc_1_0",
					"tool": "book", "outcome": "ok", "receipt_id": "rc"}},
			},
		})
	})
	srv := d.server(t)
	defer srv.Close()
	res, err := testClient(t, srv).Drain(context.Background(), "tn_1", "test")
	if err != nil {
		t.Fatalf("drain: %v", err)
	}
	if res.RunID != "rn_1" || res.Epoch != 2 || res.Token != "tok-abc" || res.Context.Knowledge.Content != "KB" {
		t.Fatalf("dto: %+v", res)
	}
	// Underscore keys (checkpoint rows, tool_results) must survive
	// the drain decode (regression: the tagless struct dropped them).
	if len(res.Context.Checkpoint) != 1 || res.Context.Checkpoint[0].AttemptKey != "turn-1" {
		t.Fatalf("drain checkpoint: %+v", res.Context.Checkpoint)
	}
	if len(res.Context.ToolResults) != 1 || res.Context.ToolResults[0].Outcome != "ok" {
		t.Fatalf("drain results: %+v", res.Context.ToolResults)
	}
	recs := d.calls()
	if len(recs) != 1 || recs[0].Auth != "Bearer bootstrap-test-token" {
		t.Fatalf("auth: %+v", recs)
	}
	var body map[string]string
	if err := json.Unmarshal(recs[0].Body, &body); err != nil || body["tenant"] != "tn_1" || body["claimed_by"] != "test" {
		t.Fatalf("body: %s %v", recs[0].Body, err)
	}
}

func TestDrainNoWork(t *testing.T) {
	d := newDouble()
	d.on("/v1/drain", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, 404, "not_found", "no eligible run")
	})
	srv := d.server(t)
	defer srv.Close()
	_, err := testClient(t, srv).Drain(context.Background(), "tn_1", "t")
	if !errors.Is(err, ErrNoWork) {
		t.Fatalf("err: %v (want ErrNoWork)", err)
	}
}

func TestContextHappy(t *testing.T) {
	d := newDouble()
	d.on("/v1/t/tn_1/runs/rn_1/context", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{
			"run":          map[string]any{"id": "rn_1", "status": "running", "generation_at_start": 0, "usage": "{}", "stop_reason": ""},
			"conversation": map[string]any{"id": "cv_1", "state": "active_agent", "generation": 0},
			"knowledge":    map[string]any{"digest": "sha256:k", "content": "KB"},
			"policy":       map[string]any{"digest": "sha256:p", "content": "POL"},
			"budgets":      []any{map[string]any{"scope": "run", "cap_minor": 100, "spent_minor": 3, "found": true}},
			"checkpoint": []any{map[string]any{"turn_seq": 1, "tool_idx": 0, "tool_call_id": "tc_1_0",
				"tool": "book", "input": `{"slot":"s"}`, "intent": `{"p":1}`, "attempt_key": "turn-1"}},
			"tool_results": []any{map[string]any{"tool_call_id": "tc_1_0", "tool": "book", "outcome": "ok", "receipt_id": "rc"}},
			"messages": map[string]any{"recent": []any{map[string]any{"id": "m1", "direction": "in",
				"channel": "chat", "thread_ref": "", "body": "hi"}}, "total": 1, "truncated": false},
		})
	})
	srv := d.server(t)
	defer srv.Close()
	cx, err := testClient(t, srv).Context(context.Background(), "tok", "tn_1", "rn_1")
	if err != nil {
		t.Fatalf("context: %v", err)
	}
	if cx.Run.ID != "rn_1" || cx.Conversation.State != "active_agent" || len(cx.Budgets) != 1 {
		t.Fatalf("dto: %+v", cx)
	}
	if len(cx.Checkpoint) != 1 || cx.Checkpoint[0].AttemptKey != "turn-1" || cx.Checkpoint[0].Input != `{"slot":"s"}` {
		t.Fatalf("checkpoint: %+v", cx.Checkpoint)
	}
	if len(cx.ToolResults) != 1 || cx.ToolResults[0].Outcome != "ok" || len(cx.Messages.Recent) != 1 {
		t.Fatalf("results/messages: %+v %+v", cx.ToolResults, cx.Messages)
	}
	if got := d.calls()[0].Auth; got != "Bearer tok" {
		t.Fatalf("auth: %q", got)
	}
}

func TestAvailabilityHappy(t *testing.T) {
	d := newDouble()
	var gotQ string
	d.on("/v1/t/tn_1/runs/rn_1/availability", func(w http.ResponseWriter, r *http.Request) {
		gotQ = r.URL.RawQuery
		writeJSON(w, 200, map[string]any{"resource": "room", "windows": []any{
			map[string]any{"start": "2030-01-01T10:00:00Z", "end": "2030-01-01T11:00:00Z"}}})
	})
	srv := d.server(t)
	defer srv.Close()
	from, _ := time.Parse(time.RFC3339, "2030-01-01T09:00:00Z")
	to, _ := time.Parse(time.RFC3339, "2030-01-01T12:00:00Z")
	windows, err := testClient(t, srv).Availability(context.Background(), "tok", "tn_1", "rn_1", "room", from, to)
	if err != nil || len(windows) != 1 || windows[0].Start != "2030-01-01T10:00:00Z" {
		t.Fatalf("windows: %+v %v", windows, err)
	}
	for _, want := range []string{"resource=room", "from=2030-01-01T09%3A00%3A00Z", "to=2030-01-01T12%3A00%3A00Z"} {
		if !strings.Contains(gotQ, want) {
			t.Fatalf("query %q misses %q", gotQ, want)
		}
	}
}

func TestOpenTurnHappy(t *testing.T) {
	d := newDouble()
	d.on("/v1/t/tn_1/runs/rn_1/turns", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"turn_seq": 3, "assignments": []any{
			map[string]any{"tool_call_id": "tc_3_0", "tool_idx": 0}}})
	})
	srv := d.server(t)
	defer srv.Close()
	turn, err := testClient(t, srv).OpenTurn(context.Background(), "tok", "tn_1", "rn_1",
		"turn-3", map[string]any{"p": 1}, "m", []TurnCall{{Tool: "book", Input: map[string]any{"slot": "s"}}})
	if err != nil || turn.Seq != 3 || len(turn.Assignments) != 1 || turn.Assignments[0].ToolCallID != "tc_3_0" {
		t.Fatalf("turn: %+v %v", turn, err)
	}
	var body map[string]any
	if err := json.Unmarshal(d.calls()[0].Body, &body); err != nil ||
		body["attempt_key"] != "turn-3" || body["model_ref"] != "m" {
		t.Fatalf("body: %s", d.calls()[0].Body)
	}
}

func TestCallbacksHappy(t *testing.T) {
	d := newDouble()
	d.on("/v1/t/tn_1/runs/rn_1/tool-results", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"applied": true, "outcome": "ok", "receipt_id": "rc"})
	})
	d.on("/v1/t/tn_1/runs/rn_1/events", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"applied": false})
	})
	d.on("/v1/t/tn_1/runs/rn_1/progress", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"expires_at": "2030-01-01T00:02:00Z"})
	})
	d.on("/v1/t/tn_1/runs/rn_1/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"expires_at": "2030-01-01T00:03:00Z"})
	})
	srv := d.server(t)
	defer srv.Close()
	c := testClient(t, srv)
	ctx := context.Background()
	ack, err := c.ReportToolResult(ctx, "tok", "tn_1", "rn_1", "tc_1_0", "ok", "rc")
	if err != nil || !ack.Applied || ack.Outcome != "ok" {
		t.Fatalf("tool-result: %+v %v", ack, err)
	}
	applied, err := c.ReportEvent(ctx, "tok", "tn_1", "rn_1", "e1", "note", map[string]any{"m": 1})
	if err != nil || applied {
		t.Fatalf("event: %v %v (want applied=false)", applied, err)
	}
	ren, err := c.ReportProgress(ctx, "tok", "tn_1", "rn_1", UsageReport{ModelCalls: 1})
	if err != nil || ren.ExpiresAt != "2030-01-01T00:02:00Z" {
		t.Fatalf("progress: %+v %v", ren, err)
	}
	ren, err = c.Heartbeat(ctx, "tok", "tn_1", "rn_1")
	if err != nil || ren.ExpiresAt != "2030-01-01T00:03:00Z" {
		t.Fatalf("heartbeat: %+v %v", ren, err)
	}
}

func TestProposeHappy(t *testing.T) {
	d := newDouble()
	d.on("/v1/t/tn_1/runs/rn_1/proposals", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"effect_id": "ef", "receipt_id": "rc", "status": "pending"})
	})
	srv := d.server(t)
	defer srv.Close()
	env := json.RawMessage(`{"contract":"distance-agent-runtime/v1"}`)
	raw, err := testClient(t, srv).Propose(context.Background(), "tok", "tn_1", "rn_1", "tc_1_0", env)
	if err != nil {
		t.Fatalf("propose: %v", err)
	}
	var rc map[string]any
	if err := json.Unmarshal(raw, &rc); err != nil || rc["effect_id"] != "ef" {
		t.Fatalf("receipt: %s", raw)
	}
	var body map[string]any
	if err := json.Unmarshal(d.calls()[0].Body, &body); err != nil || body["tool_call_id"] != "tc_1_0" {
		t.Fatalf("body: %s", d.calls()[0].Body)
	}
}

func TestFinishHappy(t *testing.T) {
	d := newDouble()
	d.on("/v1/t/tn_1/runs/rn_1/finish", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"applied": true, "status": "succeeded", "stop_reason": ""})
	})
	srv := d.server(t)
	defer srv.Close()
	res, err := testClient(t, srv).Finish(context.Background(), "tok", "tn_1", "rn_1", "done", "")
	if err != nil || !res.Applied || res.Status != "succeeded" {
		t.Fatalf("finish: %+v %v", res, err)
	}
	var body map[string]string
	if err := json.Unmarshal(d.calls()[0].Body, &body); err != nil || body["outcome"] != "done" {
		t.Fatalf("body: %s", d.calls()[0].Body)
	}
}

func TestFinishMalformed(t *testing.T) {
	d := newDouble()
	d.on("/v1/t/tn_1/runs/rn_1/finish", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"applied": true})
	})
	srv := d.server(t)
	defer srv.Close()
	if _, err := testClient(t, srv).Finish(context.Background(), "tok", "tn_1", "rn_1", "done", ""); !errors.Is(err, ErrMalformedResponse) {
		t.Fatalf("short receipt: %v", err)
	}
}

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		status int
		want   error
	}{
		{401, ErrUnauthorized}, {403, ErrFenced}, {404, ErrNotFound},
		{409, ErrConflict}, {400, ErrBadRequest}, {500, ErrUnavailable}, {503, ErrUnavailable},
	}
	for _, tc := range cases {
		d := newDouble()
		d.on("/v1/t/tn_1/runs/rn_1/heartbeat", func(w http.ResponseWriter, r *http.Request) {
			writeErr(w, tc.status, "x", "detail-here")
		})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			d.h[r.URL.Path](w, r)
		}))
		_, err := testClient(t, srv).Heartbeat(context.Background(), "tok", "tn_1", "rn_1")
		srv.Close()
		if !errors.Is(err, tc.want) {
			t.Fatalf("%d: %v (want %v)", tc.status, err, tc.want)
		}
		if !strings.Contains(err.Error(), "detail-here") {
			t.Fatalf("%d: detail lost: %v", tc.status, err)
		}
	}
	// Garbage bodies still map by status (detail empty, never a crash).
	d := newDouble()
	d.on("/v1/t/tn_1/runs/rn_1/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		_, _ = w.Write([]byte("not json"))
	})
	srv := d.server(t)
	defer srv.Close()
	if _, err := testClient(t, srv).Heartbeat(context.Background(), "tok", "tn_1", "rn_1"); !errors.Is(err, ErrFenced) {
		t.Fatalf("garbage 403: %v", err)
	}
}

func TestMalformedResponses(t *testing.T) {
	d := newDouble()
	d.on("/v1/t/tn_1/runs/rn_1/context", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"run": map[string]any{}}) // missing ids
	})
	d.on("/v1/t/tn_1/runs/rn_1/turns", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{oops")) // garbage JSON
	})
	srv := d.server(t)
	defer srv.Close()
	c := testClient(t, srv)
	ctx := context.Background()
	if _, err := c.Context(ctx, "tok", "tn_1", "rn_1"); !errors.Is(err, ErrMalformedResponse) {
		t.Fatalf("short context: %v", err)
	}
	if _, err := c.OpenTurn(ctx, "tok", "tn_1", "rn_1", "k", map[string]any{}, "m", nil); !errors.Is(err, ErrMalformedResponse) {
		t.Fatalf("garbage turn: %v", err)
	}
}

func TestTimeoutAndCancel(t *testing.T) {
	d := newDouble()
	d.on("/v1/t/tn_1/runs/rn_1/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond) // claimed by srv.Close; client gives up at 30ms
	})
	srv := d.server(t)
	defer srv.Close()
	c, err := New(srv.URL, "b", 30*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Heartbeat(context.Background(), "tok", "tn_1", "rn_1"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("timeout: %v (want ErrUnavailable)", err)
	}
	// Canceled ctx passes through verbatim (final, not retryable).
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Heartbeat(ctx, "tok", "tn_1", "rn_1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
}

func TestSeamMapping(t *testing.T) {
	d := newDouble()
	status := 200
	d.on("/v1/t/tn_1/runs/rn_1/availability", func(w http.ResponseWriter, r *http.Request) {
		if status != 200 {
			writeErr(w, status, "x", "d")
			return
		}
		writeJSON(w, 200, map[string]any{"windows": []any{
			map[string]any{"start": "2030-01-01T10:00:00Z", "end": "2030-01-01T11:00:00Z"}}})
	})
	d.on("/v1/t/tn_1/runs/rn_1/proposals", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, 409, "conflict", "d")
	})
	srv := d.server(t)
	defer srv.Close()
	s := &CoreSeams{Client: testClient(t, srv), Tenant: "tn_1", RunID: "rn_1", Token: "tok"}
	ctx := context.Background()
	from, _ := time.Parse(time.RFC3339, "2030-01-01T09:00:00Z")
	to, _ := time.Parse(time.RFC3339, "2030-01-01T12:00:00Z")
	windows, err := s.Check(ctx, "room", from, to)
	if err != nil || len(windows) != 1 || windows[0].Start.Hour() != 10 {
		t.Fatalf("check: %+v %v", windows, err)
	}
	for st, want := range map[int]error{403: tools.ErrFenced, 401: tools.ErrFenced, 400: tools.ErrRefused, 500: tools.ErrUnavailable} {
		status = st
		if _, err := s.Check(ctx, "room", from, to); !errors.Is(err, want) {
			t.Fatalf("%d: %v (want %v)", st, err, want)
		}
	}
	status = 200
	if _, err := s.Submit(ctx, "tc_1_0", []byte(`{}`)); !errors.Is(err, tools.ErrRefused) {
		t.Fatalf("submit 409: %v", err)
	}
	// Unparseable window times refuse (terminal for the call).
	d2 := newDouble()
	d2.on("/v1/t/tn_1/runs/rn_1/availability", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"windows": []any{map[string]any{"start": "soon", "end": "later"}}})
	})
	srv2 := d2.server(t)
	defer srv2.Close()
	s2 := &CoreSeams{Client: testClient(t, srv2), Tenant: "tn_1", RunID: "rn_1", Token: "tok"}
	if _, err := s2.Check(ctx, "room", from, to); !errors.Is(err, tools.ErrRefused) {
		t.Fatalf("bad window: %v", err)
	}
}

func TestBeat(t *testing.T) {
	ctx := context.Background()
	n := 0
	err := Beat(ctx, 5*time.Millisecond, func(context.Context) error {
		n++
		if n == 3 {
			return errors.New("fenced-stop")
		}
		return nil
	})
	if err == nil || err.Error() != "fenced-stop" || n != 3 {
		t.Fatalf("beat: n=%d err=%v", n, err)
	}
	// Immediate failure returns without ticking.
	n = 0
	if err := Beat(ctx, time.Hour, func(context.Context) error { n++; return errors.New("x") }); err == nil || n != 1 {
		t.Fatalf("immediate: n=%d err=%v", n, err)
	}
	// Ctx end stops the beat.
	cctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	if err := Beat(cctx, 5*time.Millisecond, func(context.Context) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}

// TestNoDatabaseRefs pins the client DB-free: no DSN/database/pool
// vocabulary and no database driver imports in production code.
func TestNoDatabaseRefs(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		// Package prose may NAME the prohibition; code may not
		// reference it (the entrypoint's go-list deps test is the
		// structural backstop for the whole binary).
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") || e.Name() == "doc.go" {
			continue
		}
		raw, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		for _, banned := range []string{"DSN", "DATABASE_URL", "pgx", "river", "/store", "sql.", "pool."} {
			if strings.Contains(string(raw), banned) {
				t.Fatalf("%s contains %q (client must be DB-free)", e.Name(), banned)
			}
		}
	}
}
