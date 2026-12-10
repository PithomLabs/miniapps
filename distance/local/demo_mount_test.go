package local

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/PithomLabs/miniapps/distance/db/seed"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestMountDemoWorkersOutliveBootCtx proves mounted demo workers run
// for the process lifetime, not the boot ctx: after cancelling the
// construction ctx, a created request's ack Job still executes.
// (Regression: starting workers on a bounded boot ctx silently
// froze all demo execution at expiry, with zero errors.)
//
// The notify double MUST be alive: a refused provider classifies
// the effect OutcomeUnknown, execb parks the job on a 30s Held
// snooze that never burns an attempt (observed: available →
// scheduled(+30s) at attempt 0, forever) — so a dead URL cannot
// distinguish "workers alive" from "workers dead". The stub POST
// below pins real end-to-end execution instead.
func TestMountDemoWorkersOutliveBootCtx(t *testing.T) {
	dsn := testDSNLifecycle(t)
	migrateAll(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := seed.SeedDemo(ctx, pool); err != nil {
		t.Fatalf("demo seed: %v", err)
	}
	stub := newProbeNotify(t)

	buildCtx, buildCancel := context.WithTimeout(context.Background(), 30*time.Second)
	srv := &Server{Role: RoleCore, Pool: pool}
	if err := srv.MountDemo(buildCtx, []byte(testServiceToken), dsn, stub.url); err != nil {
		t.Fatalf("mount: %v", err)
	}
	// Expire the construction ctx: workers must not notice.
	buildCancel()
	time.Sleep(100 * time.Millisecond)

	// Create through the mounted mux (service bearer, like serve).
	id := dispMK(t, "req")
	raw, _ := json.Marshal(map[string]any{"request_id": id, "title": "t"})
	req := httptest.NewRequest("POST", "/v1/demo/request.create", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+testServiceToken)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("create: %d", rec.Code)
	}
	// The ack Effect must POST to the stub: workers alive post-cancel.
	deadline := time.Now().Add(45 * time.Second)
	for stub.countFor(id) == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("ack never executed (workers died with boot ctx?)")
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Logf("ack executed post-cancel (stub POST for %s)", id)
}

// probeNotify is the minimal notify-stub double for mount tests
// (same contract as the notify-stub binary: /send dedups by
// effect id, /status answers sent; counts posts per request).
type probeNotify struct {
	url  string
	mu   sync.Mutex
	seen map[string]int
}

func newProbeNotify(t *testing.T) *probeNotify {
	t.Helper()
	st := &probeNotify{seen: map[string]int{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/send", func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		st.mu.Lock()
		if ef, _ := m["effect"].(string); ef != "" {
			st.seen[ef]++
		}
		// The ack posts the AckRequest input (request_id top
		// level — same shape the demo stubNotify asserts on).
		if rid, _ := m["request_id"].(string); rid != "" {
			st.seen["req:"+rid]++
		}
		st.mu.Unlock()
		_, _ = w.Write([]byte(`{"sent":true}`))
	})
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		_, ok := st.seen[r.URL.Query().Get("effect")]
		st.mu.Unlock()
		if ok {
			_, _ = w.Write([]byte(`{"sent":true}`))
		} else {
			_, _ = w.Write([]byte(`{"sent":false}`))
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	st.url = srv.URL
	return st
}

func (st *probeNotify) countFor(requestID string) int {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.seen["req:"+requestID]
}
