package uiapi

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PithomLabs/miniapps/distance/core/auth"
	distancedb "github.com/PithomLabs/miniapps/distance/db"
	"github.com/PithomLabs/miniapps/distance/db/machine"
	"github.com/PithomLabs/miniapps/distance/db/store"

	riverqueue "github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
)

var testServiceToken = []byte("test-ui-service-credential-32bytes!")

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("DISTANCE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("DISTANCE_TEST_DATABASE_URL unset (DB leg runs under test-db.sh)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if _, err := distancedb.Migrate(ctx, dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

var uiSeq int64

func mk(t *testing.T, prefix string) string {
	t.Helper()
	uiSeq++
	return fmt.Sprintf("%s_%s_%d", prefix, strings.ReplaceAll(t.Name(), "/", "_"), uiSeq)
}

func testServer(t *testing.T, pool *pgxpool.Pool) (*Server, string, string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := riverqueue.NewClient(riverpgxv5.New(pool), &riverqueue.Config{})
	if err != nil {
		t.Fatal(err)
	}
	s := store.New(pool)
	tn, pr, ct := mk(t, "tn"), mk(t, "pr"), mk(t, "ct")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(ctx, tn, pr, "p"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateContact(ctx, tn, ct, "c"); err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{
		Pool: pool, River: client, Auth: auth.CoreTenantAuth{Store: s},
		Machine: machine.New(pool), ServiceToken: testServiceToken,
		Tenant: tn, Project: pr, Contact: ct,
	})
	if err != nil {
		t.Fatal(err)
	}
	return srv, tn, pr, ct
}

func doReq(t *testing.T, h http.Handler, method, url, bearer string, body any) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = strings.NewReader(string(raw))
	}
	req := httptest.NewRequest(method, url, rd)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	resp := rec.Result()
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// TestUIAuth proves the service bearer gates every route (uniform
// 401, no oracle between missing and wrong).
func TestUIAuth(t *testing.T) {
	pool := testPool(t)
	srv, _, _, _ := testServer(t, pool)
	h := srv.Routes()
	bearer := string(testServiceToken)
	for _, tc := range []struct {
		method, url, tok string
		body             any
		want             int
	}{
		{"GET", "/v1/ui/conversation", "", nil, 401},
		{"GET", "/v1/ui/conversation", "wrong-credential-32bytes-long!!", nil, 401},
		{"GET", "/v1/ui/conversation", bearer, nil, 200},
		{"POST", "/v1/ui/messages", "", map[string]any{"body": "x", "client_ref": "auth-nocred-ref"}, 401},
		{"POST", "/v1/ui/messages", bearer, map[string]any{"body": "x", "client_ref": "auth-ok-ref"}, 200},
		{"GET", "/v1/ui/conversations/xx", "", nil, 401},
		{"GET", "/v1/ui/conversations/xx", bearer, nil, 404},
	} {
		if code, _ := doReq(t, h, tc.method, tc.url, tc.tok, tc.body); code != tc.want {
			t.Fatalf("%s %s hastok=%v: %d (want %d)", tc.method, tc.url, tc.tok != "", code, tc.want)
		}
	}
}

// TestUIPostMessage proves durable web intake: first post creates
// the conversation + message + dispatched run; same client_ref
// resubmits converge; validation fails closed (strict decode
// refuses tenant smuggling; oversize/empty bodies refuse).
func TestUIPostMessage(t *testing.T) {
	pool := testPool(t)
	srv, tn, _, _ := testServer(t, pool)
	h := srv.Routes()
	bearer := string(testServiceToken)

	code, out := doReq(t, h, "POST", "/v1/ui/messages", bearer,
		map[string]any{"body": "hello agent", "client_ref": "ref-1"})
	if code != 200 {
		t.Fatalf("post: %d %+v", code, out)
	}
	cv, _ := out["conversation_id"].(string)
	if cv == "" || out["message_id"] == "" || out["run_id"] == "" ||
		out["is_new"] != true || out["dispatched"] != true {
		t.Fatalf("acceptance shape: %+v", out)
	}
	// Durable truth: conv + message + run rows exist.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s := store.New(pool)
	if _, err := s.GetConversation(ctx, tn, cv); err != nil {
		t.Fatalf("conv row: %v", err)
	}
	msgs, err := s.ListMessages(ctx, tn, cv)
	if err != nil || len(msgs) != 1 || msgs[0].Body != "hello agent" || msgs[0].Direction != store.MsgIn {
		t.Fatalf("messages: %+v %v", msgs, err)
	}
	runs, err := s.ListAgentRunsByConversation(ctx, tn, cv)
	if err != nil || len(runs) != 1 || runs[0].Status != store.RunPending {
		t.Fatalf("runs: %+v %v", runs, err)
	}
	// Resubmit converges (no new rows).
	code, out2 := doReq(t, h, "POST", "/v1/ui/messages", bearer,
		map[string]any{"body": "hello agent", "client_ref": "ref-1"})
	if code != 200 || out2["is_new"] != false || out2["conversation_id"] != cv {
		t.Fatalf("resubmit: %d %+v", code, out2)
	}
	if msgs, _ := s.ListMessages(ctx, tn, cv); len(msgs) != 1 {
		t.Fatalf("resubmit duplicated: %d", len(msgs))
	}
	// Follow-up on the same conversation dispatches a second run.
	code, out3 := doReq(t, h, "POST", "/v1/ui/messages", bearer,
		map[string]any{"conversation_id": cv, "body": "second", "client_ref": "ref-2"})
	if code != 200 || out3["conversation_id"] != cv || out3["dispatched"] != true {
		t.Fatalf("follow-up: %d %+v", code, out3)
	}
	// Validation failures.
	for name, body := range map[string]any{
		"empty":    map[string]any{"body": "", "client_ref": "r"},
		"oversize": map[string]any{"body": strings.Repeat("x", 9000), "client_ref": "r"},
		"no-ref":   map[string]any{"body": "x"},
		"smuggle":  map[string]any{"body": "x", "client_ref": "r", "tenant": "other"},
		"bad-conv": map[string]any{"conversation_id": "cv_missing", "body": "x", "client_ref": "r"},
	} {
		code, _ := doReq(t, h, "POST", "/v1/ui/messages", bearer, body)
		want := 400
		if name == "bad-conv" {
			want = 410
		}
		if code != want {
			t.Fatalf("%s: %d (want %d)", name, code, want)
		}
	}
}

// TestUICurrent proves the current-conversation read: empty before
// any message, then the open conversation (newest-first, same
// order intake routes by).
func TestUICurrent(t *testing.T) {
	pool := testPool(t)
	srv, _, _, _ := testServer(t, pool)
	h := srv.Routes()
	bearer := string(testServiceToken)
	if code, out := doReq(t, h, "GET", "/v1/ui/conversation", bearer, nil); code != 200 || out["conversation_id"] != "" {
		t.Fatalf("empty current: %d %+v", code, out)
	}
	_, posted := doReq(t, h, "POST", "/v1/ui/messages", bearer,
		map[string]any{"body": "hi", "client_ref": "current-r1"})
	code, out := doReq(t, h, "GET", "/v1/ui/conversation", bearer, nil)
	if code != 200 || out["conversation_id"] != posted["conversation_id"] || out["state"] == "" {
		t.Fatalf("current: %d %+v (posted %+v)", code, out, posted)
	}
}

// TestUIGetConversation proves the full read: messages oldest-
// first plus run summaries; cross-tenant ids 404 uniformly.
func TestUIGetConversation(t *testing.T) {
	pool := testPool(t)
	srv, _, _, _ := testServer(t, pool)
	h := srv.Routes()
	bearer := string(testServiceToken)
	_, posted := doReq(t, h, "POST", "/v1/ui/messages", bearer,
		map[string]any{"body": "read me", "client_ref": "getconv-r1"})
	cv := posted["conversation_id"].(string)
	code, out := doReq(t, h, "GET", "/v1/ui/conversations/"+cv, bearer, nil)
	if code != 200 {
		t.Fatalf("get: %d %+v", code, out)
	}
	msgs, _ := out["messages"].([]any)
	runs, _ := out["runs"].([]any)
	if len(msgs) != 1 || len(runs) != 1 {
		t.Fatalf("shapes: %+v", out)
	}
	m := msgs[0].(map[string]any)
	if m["direction"] != "in" || m["body"] != "read me" || m["created_at"] == "" {
		t.Fatalf("message dto: %+v", m)
	}
	// Cross-tenant / missing ids 404 (no oracle).
	if code, _ := doReq(t, h, "GET", "/v1/ui/conversations/cv_other_tenant", bearer, nil); code != 404 {
		t.Fatalf("foreign id: %d (want 404)", code)
	}
}

// sseFrame is one parsed SSE event (test helper).
type sseFrame struct {
	id, typ string
	data    map[string]any
}

// readSSEFrames reads frames until n data events arrive or the ctx
// dies (test helper; comments ignored).
func readSSEFrames(t *testing.T, body io.Reader, n int) []sseFrame {
	t.Helper()
	var out []sseFrame
	var cur sseFrame
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 64<<10), 64<<10)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, ":"):
			continue
		case strings.HasPrefix(line, "id: "):
			cur.id = strings.TrimPrefix(line, "id: ")
		case strings.HasPrefix(line, "event: "):
			cur.typ = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			var m map[string]any
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &m); err != nil {
				t.Fatalf("frame data: %v", err)
			}
			cur.data = m
		case line == "":
			if cur.typ != "" {
				out = append(out, cur)
				cur = sseFrame{}
				if len(out) == n {
					return out
				}
			}
		}
	}
	t.Fatalf("stream ended after %d/%d frames: %v", len(out), n, sc.Err())
	return nil
}

// TestUIEvents proves the SSE projection: existing rows stream,
// Last-Event-ID resumes exactly after the cursor, and a garbage
// cursor restarts from the beginning (self-healing, tested).
func TestUIEvents(t *testing.T) {
	pool := testPool(t)
	srv, _, _, _ := testServer(t, pool)
	ts := httptest.NewServer(srv.Routes())
	defer ts.Close()
	bearer := string(testServiceToken)

	post := func(body, ref string) map[string]any {
		raw, _ := json.Marshal(map[string]any{"body": body, "client_ref": ref})
		req, _ := http.NewRequest("POST", ts.URL+"/v1/ui/messages", strings.NewReader(string(raw)))
		req.Header.Set("Authorization", "Bearer "+bearer)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return out
	}
	posted := post("first", "events-r1")
	cv := posted["conversation_id"].(string)

	get := func(lastID string) (*http.Response, context.CancelFunc) {
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/v1/ui/conversations/"+cv+"/events", nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		if lastID != "" {
			req.Header.Set("Last-Event-ID", lastID)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		return resp, cancel
	}
	// Full history streams (1 message + 1 run).
	resp, cancel := get("")
	defer cancel()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content-type: %q", ct)
	}
	frames := readSSEFrames(t, resp.Body, 2)
	cancel()
	resp.Body.Close()
	var sawMsg, sawRun bool
	for _, f := range frames {
		switch f.typ {
		case "message":
			sawMsg = true
			if f.data["body"] != "first" {
				t.Fatalf("msg frame: %+v", f.data)
			}
		case "run":
			sawRun = true
			if f.data["status"] != "pending" {
				t.Fatalf("run frame: %+v", f.data)
			}
		}
	}
	if !sawMsg || !sawRun {
		t.Fatalf("frames: %+v", frames)
	}
	last := frames[len(frames)-1].id
	// Resume after the cursor: post a follow-up, expect exactly
	// the new message + new run (2 frames), nothing replayed.
	post("second", "events-r2")
	resp2, cancel2 := get(last)
	defer cancel2()
	frames2 := readSSEFrames(t, resp2.Body, 2)
	cancel2()
	resp2.Body.Close()
	if len(frames2) != 2 {
		t.Fatalf("resume frames: %d (want 2)", len(frames2))
	}
	if frames2[0].typ != "message" || frames2[0].data["body"] != "second" {
		t.Fatalf("resume msg: %+v", frames2[0])
	}
	// Garbage cursor restarts from the beginning (2+2 = 4 rows).
	resp3, cancel3 := get("%%%garbage%%%")
	defer cancel3()
	frames3 := readSSEFrames(t, resp3.Body, 4)
	cancel3()
	resp3.Body.Close()
	if len(frames3) != 4 {
		t.Fatalf("garbage-cursor frames: %d (want 4)", len(frames3))
	}
}
