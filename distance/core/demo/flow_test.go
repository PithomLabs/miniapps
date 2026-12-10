package demo

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// flowStatus reads one workflow's durable status ("" when the row
// does not exist yet — creation races the first poll).
func flowStatus(t *testing.T, pool *pgxpool.Pool, key string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var st string
	if err := pool.QueryRow(ctx, `SELECT status FROM durable_workflows
		WHERE tenant_id = 'tn_demo01' AND id = $1`, key).Scan(&st); err != nil {
		return ""
	}
	return st
}

// waitFlowStatus polls until the workflow reaches want (or fails).
func waitFlowStatus(t *testing.T, pool *pgxpool.Pool, key, want string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		if st := flowStatus(t, pool, key); st == want {
			return
		} else if st == "failed" || st == "canceled" {
			t.Fatalf("flow %s", st)
		}
		if time.Now().After(deadline) {
			t.Fatalf("flow stuck (want %s)", want)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// requestStatus reads one request's status + updated_at.
func requestStatus(t *testing.T, pool *pgxpool.Pool, id string) (string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var status, updated string
	if err := pool.QueryRow(ctx, `SELECT status, updated_at::text FROM service_requests
		WHERE id = $1 AND tenant_id = 'tn_demo01'`, id).Scan(&status, &updated); err != nil {
		t.Fatalf("request status: %v", err)
	}
	return status, updated
}

// startApproval creates a request and starts its approval flow,
// returning (requestID, key, execRef).
func startApproval(t *testing.T, url, id string) (string, string) {
	t.Helper()
	if code, _ := postJSON(t, url+"/v1/demo/request.create",
		map[string]any{"request_id": id, "title": "needs approval"}); code != 200 {
		t.Fatalf("create: %d", code)
	}
	code, out := postJSON(t, url+"/v1/demo/request.approval-start",
		map[string]any{"request_id": id})
	if code != 200 {
		t.Fatalf("approval-start: %d %+v", code, out)
	}
	key, _ := out["key"].(string)
	ref, _ := out["exec_ref"].(string)
	if key == "" || ref == "" {
		t.Fatalf("started shape: %+v", out)
	}
	return key, ref
}

// TestDemoApprovalApprove proves Class D approval: the flow starts,
// parks durably waiting, consumes one approve decision, persists
// approved status, and completes.
func TestDemoApprovalApprove(t *testing.T) {
	pool, dsn := testPool(t)
	h, ts, _ := testHost(t, pool, dsn)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := h.StartWorkers(ctx); err != nil {
		t.Fatal(err)
	}
	id := mkID(t, "req")
	key, ref := startApproval(t, ts.URL, id)
	if key != "approval:"+id {
		t.Fatalf("key: %q", key)
	}
	waitFlowStatus(t, pool, key, "waiting")
	if code, _ := postJSON(t, ts.URL+"/v1/demo/request.approval-decide",
		map[string]any{"exec_ref": ref, "decision": "approve"}); code != 200 {
		t.Fatalf("decide: %d", code)
	}
	waitFlowStatus(t, pool, key, "completed")
	if status, _ := requestStatus(t, pool, id); status != "approved" {
		t.Fatalf("status: %q (want approved)", status)
	}
}

// TestDemoApprovalReject proves the rejection path persists
// rejected status and completes (no approval recorded).
func TestDemoApprovalReject(t *testing.T) {
	pool, dsn := testPool(t)
	h, ts, _ := testHost(t, pool, dsn)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := h.StartWorkers(ctx); err != nil {
		t.Fatal(err)
	}
	id := mkID(t, "req")
	key, ref := startApproval(t, ts.URL, id)
	waitFlowStatus(t, pool, key, "waiting")
	if code, _ := postJSON(t, ts.URL+"/v1/demo/request.approval-decide",
		map[string]any{"exec_ref": ref, "decision": "reject"}); code != 200 {
		t.Fatalf("decide: %d", code)
	}
	waitFlowStatus(t, pool, key, "completed")
	if status, _ := requestStatus(t, pool, id); status != "rejected" {
		t.Fatalf("status: %q (want rejected)", status)
	}
}

// TestDemoApprovalDuplicateConverges proves duplicate decisions
// cause no double transition: a second approve after completion
// changes nothing (updated_at pin proves no second apply).
func TestDemoApprovalDuplicateConverges(t *testing.T) {
	pool, dsn := testPool(t)
	h, ts, _ := testHost(t, pool, dsn)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := h.StartWorkers(ctx); err != nil {
		t.Fatal(err)
	}
	id := mkID(t, "req")
	key, ref := startApproval(t, ts.URL, id)
	waitFlowStatus(t, pool, key, "waiting")
	if code, _ := postJSON(t, ts.URL+"/v1/demo/request.approval-decide",
		map[string]any{"exec_ref": ref, "decision": "approve"}); code != 200 {
		t.Fatalf("decide 1: %d", code)
	}
	waitFlowStatus(t, pool, key, "completed")
	_, updated1 := requestStatus(t, pool, id)
	// Duplicate delivery (same ref + decision): converges or
	// refuses — either way, no second apply.
	code, _ := postJSON(t, ts.URL+"/v1/demo/request.approval-decide",
		map[string]any{"exec_ref": ref, "decision": "approve"})
	if code != 200 {
		t.Logf("duplicate decide refused (%d) — safe convergence", code)
	}
	time.Sleep(3 * time.Second)
	status, updated2 := requestStatus(t, pool, id)
	if status != "approved" || updated1 != updated2 {
		t.Fatalf("duplicate re-applied: %s %s → %s", status, updated1, updated2)
	}
	if st := flowStatus(t, pool, key); st != "completed" {
		t.Fatalf("flow: %s (want completed)", st)
	}
}

// TestDemoApprovalInvalidRefuses proves stale/forged decisions fail
// closed: bogus exec refs and bad decision values never touch the
// flow or the request row.
func TestDemoApprovalInvalidRefuses(t *testing.T) {
	pool, dsn := testPool(t)
	h, ts, _ := testHost(t, pool, dsn)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := h.StartWorkers(ctx); err != nil {
		t.Fatal(err)
	}
	id := mkID(t, "req")
	key, ref := startApproval(t, ts.URL, id)
	waitFlowStatus(t, pool, key, "waiting")
	for name, body := range map[string]any{
		"bogus-ref":    map[string]any{"exec_ref": "v1:" + strings.Repeat("0", 64), "decision": "approve"},
		"bad-decision": map[string]any{"exec_ref": ref, "decision": "maybe"},
		"empty-ref":    map[string]any{"exec_ref": "", "decision": "approve"},
	} {
		if code, _ := postJSON(t, ts.URL+"/v1/demo/request.approval-decide", body); code == 200 {
			t.Fatalf("%s: succeeded (want refuse)", name)
		}
	}
	if status, _ := requestStatus(t, pool, id); status != "new" {
		t.Fatalf("row touched: %q (want new)", status)
	}
	if st := flowStatus(t, pool, key); st != "waiting" {
		t.Fatalf("flow: %s (want still waiting)", st)
	}
	// The flow still decides cleanly afterward (refusals poison nothing).
	if code, _ := postJSON(t, ts.URL+"/v1/demo/request.approval-decide",
		map[string]any{"exec_ref": ref, "decision": "approve"}); code != 200 {
		t.Fatalf("decide after refusals: %d", code)
	}
	waitFlowStatus(t, pool, key, "completed")
}
