package turn

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	riverqueue "github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	v1 "github.com/PithomLabs/miniapps/distance/core/runtime/v1"

	"github.com/PithomLabs/miniapps/distance/agent/client"
	"github.com/PithomLabs/miniapps/distance/agent/model"
	"github.com/PithomLabs/miniapps/distance/agent/tools"
	"github.com/PithomLabs/miniapps/distance/core/agentapi"
	"github.com/PithomLabs/miniapps/distance/core/digests"
	"github.com/PithomLabs/miniapps/distance/db"
	"github.com/PithomLabs/miniapps/distance/db/store"
)

// Live end-to-end proof (D-P5-08): the REAL loop against the REAL
// Core API over loopback HTTP on disposable PG18 (skips hermetic).
// This is the only test executing agent-built envelopes against
// Core's gates — it pins the shared EffectKey derivation,
// proposal convergence, outcome recording, usage persistence, and
// terminal finish across the process boundary. Guard-clean: agent
// TEST files are explicitly exempt from the DB-free import rule
// (role-guard check 5); production agent code stays clean.

var (
	livePoolOnce sync.Once
	liveDB       *pgxpool.Pool
	livePoolErr  error
)

func livePool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("DISTANCE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("DISTANCE_TEST_DATABASE_URL unset (live leg runs under test-db.sh)")
	}
	livePoolOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := db.Migrate(ctx, dsn); err != nil {
			livePoolErr = err
			return
		}
		liveDB, livePoolErr = pgxpool.New(ctx, dsn)
	})
	if livePoolErr != nil {
		t.Fatalf("pool: %v", livePoolErr)
	}
	return liveDB
}

var liveSeq atomic.Int64

func liveID(t *testing.T, prefix string) string {
	t.Helper()
	n := liveSeq.Add(1)
	name := strings.ReplaceAll(t.Name(), "/", "_")
	return fmt.Sprintf("%s_live_%s_%d", prefix, name, n)
}

func liveCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Minute)
}

// seedLiveRun creates a running, digest-pinned run ready to drain.
func seedLiveRun(t *testing.T, s *store.Store, p *pgxpool.Pool) (tn, ct, cv, rn string) {
	t.Helper()
	ctx, cancel := liveCtx()
	defer cancel()
	tn, pr, ct := liveID(t, "tn"), liveID(t, "pr"), liveID(t, "ct")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(ctx, tn, pr, "p"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateContact(ctx, tn, ct, "c"); err != nil {
		t.Fatal(err)
	}
	cv = liveID(t, "cv")
	if _, err := s.CreateConversation(ctx, tn, cv, pr, ct); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Exec(ctx, `UPDATE conversations SET state = 'active_agent'
		WHERE id = $1 AND tenant_id = $2`, cv, tn); err != nil {
		t.Fatal(err)
	}
	rn = liveID(t, "rn")
	if _, err := s.CreateAgentRun(ctx, tn, rn, cv, 0, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAgentRun(ctx, tn, rn, store.RunRunning, nil, ""); err != nil {
		t.Fatal(err)
	}
	tx, err := p.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ts := s.WithTx(tx)
	if _, err := ts.LockConversation(ctx, tn, cv); err != nil {
		t.Fatal(err)
	}
	pol, kb, polRef, kbRef, ver, err := digests.DefaultPins()
	if err != nil {
		t.Fatal(err)
	}
	if err := ts.PinDefaultsAndSnapshot(ctx, tn, cv, rn, store.DigestPins{
		Policy: pol, Knowledge: kb, PolicyRef: polRef, KnowledgeRef: kbRef,
		PolicyID: liveID(t, "pb"), KnowledgeID: liveID(t, "kp"), Version: ver,
	}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return tn, ct, cv, rn
}

func TestLoopLiveEndToEnd(t *testing.T) {
	p := livePool(t)
	s := store.New(p)
	tn, ct, _, rn := seedLiveRun(t, s, p)

	riverClient, err := riverqueue.NewClient(riverpgxv5.New(p), &riverqueue.Config{})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := agentapi.New(agentapi.Config{
		Pool: p, River: riverClient,
		BootstrapToken: []byte("live-test-bootstrap-credential-32!"),
		Avail:          agentapi.NewFakeAvailability(nil),
		ClaimTTL:       time.Minute, MsgCap: 100, MaxBody: 1 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	httpSrv := httptest.NewServer(srv.Routes())
	defer httpSrv.Close()

	cli, err := client.New(httpSrv.URL, "live-test-bootstrap-credential-32!", 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Truncate(time.Second).Add(2 * time.Hour)
	slot := "live-room@" + start.Format(time.RFC3339)
	f := model.NewFake([]model.ScriptedTurn{
		{Resp: model.Response{Text: "booking live", StopReason: model.StopToolUse,
			ToolCalls: []model.ToolCall{{Name: v1.ToolBook,
				Input: jsonRaw(t, map[string]any{"slot": slot, "contact_ref": ct, "idempotency_key": "ik-live"})}},
			Usage: v1.Usage{TokensIn: 40, TokensOut: 12, ModelCalls: 1, ToolCalls: 1}}},
		{Resp: model.Response{Text: "done", StopReason: model.StopComplete,
			Usage: v1.Usage{TokensIn: 8, TokensOut: 3, ModelCalls: 1}}},
	}, "live-test")
	loop, err := New(Config{
		Client: cli, Model: f, Tenant: tn, ClaimedBy: "live-test", ModelRef: "live-test",
		Limits: Limits{MaxTurns: 5, MaxToolCalls: 10, MaxTokens: 1 << 20,
			MaxWallTime: time.Minute, ModelTimeout: 20 * time.Second,
			MaxRetries: 2, RetryBaseDelay: 10 * time.Millisecond},
		HeartbeatInterval: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	rep, err := loop.Run(context.Background())
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if rep.Outcome != OutcomeDone || !rep.Finished || rep.RunID != rn {
		t.Fatalf("report: %+v", rep)
	}
	if rep.Turns != 1 || rep.ToolCalls != 1 || rep.TokensIn != 48 || rep.TokensOut != 15 {
		t.Fatalf("counts: %+v", rep)
	}

	// Core-side truth: the agent-built envelope passed every Core
	// gate (fencing, cross-checks, validation) and durably landed.
	ctx, cancel := liveCtx()
	defer cancel()
	key := tools.EffectKey(rn, "tc_1_0")
	ef, err := s.GetEffectByKey(ctx, tn, key)
	if err != nil {
		t.Fatalf("effect %q missing (agent/Core key-derivation drift?): %v", key, err)
	}
	if ef.Status != store.EffectPending || ef.SubjectType != "booking" || ef.SubjectID == "" {
		t.Fatalf("effect: %+v", ef)
	}
	bk, err := s.GetBooking(ctx, tn, ef.SubjectID)
	if err != nil || bk.Resource != "live-room" || !bk.SlotStart.Equal(start) {
		t.Fatalf("booking: %+v %v", bk, err)
	}
	var jobs int64
	if err := p.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE strpos(args::text, $1) > 0`,
		ef.ID).Scan(&jobs); err != nil || jobs != 1 {
		t.Fatalf("jobs: %d %v", jobs, err)
	}
	trs, err := s.ListRunToolCalls(ctx, tn, rn)
	if err != nil || len(trs) != 1 || trs[0].Outcome != "ok" {
		t.Fatalf("outcomes: %+v %v", trs, err)
	}
	got, err := s.GetAgentRun(ctx, tn, rn)
	if err != nil || got.Status != store.RunSucceeded {
		t.Fatalf("run not finished: %+v %v", got, err)
	}
	if len(rep.Receipts) != 1 {
		t.Fatalf("receipts: %+v", rep.Receipts)
	}
	if _, err := s.GetReceipt(ctx, tn, rep.Receipts[0]); err != nil {
		t.Fatalf("receipt %q missing: %v", rep.Receipts[0], err)
	}
}

func jsonRaw(t *testing.T, v any) (raw []byte) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
