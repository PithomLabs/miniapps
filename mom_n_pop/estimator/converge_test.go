package main

// Adapter-convergence conformance: UI, CLI, webhook, River worker,
// and durable wake all perform domain work through the same
// canonical usecase operations over shared stores. Each leg drives
// a DIFFERENT adapter and asserts the identical outcome shape.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	"github.com/PithomLabs/miniapp-studio/t1/approvals"
	"github.com/PithomLabs/miniapp-studio/t1/durable"
	"github.com/PithomLabs/miniapp-studio/t1/evalkit"
	"github.com/PithomLabs/miniapp-studio/t1/evidence"
	"github.com/PithomLabs/miniapp-studio/t1/httpbound"
	"github.com/PithomLabs/miniapp-studio/t1/identity"
	"github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapp-studio/t1/webauth"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/approval"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/contacts"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/lead"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/pricing"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/server"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/usecase"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/worker"
	riverqueue "github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

type convergeRig struct {
	ops     *usecase.Ops
	runs    *minirun.Stores
	flow    *approval.Flow
	mail    *stubSender
	h       http.Handler
	advance func(time.Duration)
	ctx     context.Context
}

func newConvergeRig(t *testing.T) convergeRig {
	t.Helper()
	raw, err := os.ReadFile("testdata/ratecard.sample.json")
	if err != nil {
		t.Fatal(err)
	}
	var card pricing.RateCard
	if err := json.Unmarshal(raw, &card); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	clock := func() time.Time { return now }
	runs := minirun.MemoryStores()
	runs.Authz = allowAll{}
	runs.Idempotency = idempotency.NewMemoryWithClock(clock)
	mail := &stubSender{}
	ev := evidence.NewMemory()
	flow, err := approval.NewFlow(approval.Config{
		Store:     durable.NewMemoryStore(),
		Approvals: approvals.NewMemory(evalkit.SystemClock{}),
		Runs:      runs,
		Sender:    mail,
		Evidence:  ev,
		Card:      card,
		Clock:     clock,
		ClaimTTL:  time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	ops, err := usecase.New(usecase.Deps{
		Leads:     lead.NewMemoryStore(),
		Estimates: usecase.NewMemoryEstimates(),
		Inbox:     usecase.NewMemoryInbox(),
		Runs:      runs,
		Sink:      contacts.NewMemorySink(),
		Evidence:  ev,
		Flow:      flow,
		Sender:    mail,
		Card:      card,
	})
	if err != nil {
		t.Fatal(err)
	}
	hb, err := server.New(server.Config{
		Ops: ops, Sessions: webauth.NewMemory(),
		OperatorToken: "op", WebhookToken: "wh",
		HTTP: httpbound.Config{ReadTimeout: time.Second,
			WriteTimeout: time.Second, MaxBodyBytes: 1 << 20},
	})
	if err != nil {
		t.Fatal(err)
	}
	withMemorySeam(t, ops)
	ctx := identity.WithIdentity(context.Background(),
		identity.Identity{Tenant: "acme", Principal: "op-1"})
	return convergeRig{ops: ops, runs: runs, flow: flow, mail: mail, h: hb.Handler(),
		advance: func(d time.Duration) { now = now.Add(d) }, ctx: ctx}
}

func (r convergeRig) loginCookie(t *testing.T) *http.Cookie {
	t.Helper()
	return r.loginCookieAs(t, "op-1")
}

func (r convergeRig) loginCookieAs(t *testing.T, principal string) *http.Cookie {
	t.Helper()
	form := url.Values{"tenant": {"acme"}, "principal": {principal}, "token": {"op"}}
	req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("login code = %d", rec.Code)
	}
	return rec.Result().Cookies()[0]
}

func (r convergeRig) post(t *testing.T, c *http.Cookie, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(c)
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	return rec
}

func TestConvergeLeadAdapters(t *testing.T) {
	r := newConvergeRig(t)
	c := r.loginCookie(t)
	// Adapter 1: usecase direct.
	if _, err := r.ops.CreateLead(r.ctx, lead.Lead{Name: "Dir"}); err != nil {
		t.Fatal(err)
	}
	// Adapter 2: UI form.
	if rec := r.post(t, c, "/leads", url.Values{"name": {"Ui"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("ui code = %d", rec.Code)
	}
	// Adapter 3: webhook.
	req := httptest.NewRequest("POST", "/webhook/lead", strings.NewReader(`{"Name":"Hook"}`))
	req.Header.Set("Authorization", "Bearer wh")
	req.Header.Set("X-Tenant", "acme")
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("webhook code = %d", rec.Code)
	}
	// Identical outcomes: same store, same shapes.
	list, err := r.ops.ListLeads(r.ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, l := range list {
		names = append(names, l.Name)
		if l.Tenant != "acme" || l.ID == "" {
			t.Fatalf("lead = %+v", l)
		}
	}
	if len(names) != 3 {
		t.Fatalf("names = %v", names)
	}
}

func TestConvergeEstimateAdapters(t *testing.T) {
	r := newConvergeRig(t)
	c := r.loginCookie(t)
	// Adapter 1: CLI.
	req := writeReq(t, `{"address":"1 Main","type":"residential_commercial","sqft":1000}`)
	if code := run([]string{"price", "--request", req, "--key", "ck-cli"}); code != exitOK {
		t.Fatalf("cli code = %d", code)
	}
	// Adapter 2: UI form (same request shape).
	ui := r.post(t, c, "/estimates", url.Values{
		"key": {"ck-ui"}, "address": {"1 Main"},
		"type": {"residential_commercial"}, "sqft": {"1000"},
	})
	if ui.Code != http.StatusSeeOther {
		b, _ := io.ReadAll(ui.Result().Body)
		t.Fatalf("ui code = %d: %s", ui.Code, b)
	}
	rows, err := r.ops.ListEstimates(r.ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	totals := map[string]int64{}
	for _, row := range rows {
		totals[row.Key] = row.Total
	}
	// Identical requests through different adapters price identically.
	if totals["ck-cli"] == 0 || totals["ck-cli"] != totals["ck-ui"] {
		t.Fatalf("totals = %v", totals)
	}
}

func TestConvergeFollowupAdapters(t *testing.T) {
	r := newConvergeRig(t)
	c := r.loginCookie(t)
	created, err := r.ops.CreateLead(r.ctx, lead.Lead{Name: "Ana", Phone: "555-1"})
	if err != nil {
		t.Fatal(err)
	}
	// Adapter 1: UI followup form.
	ui := r.post(t, c, "/leads/"+url.PathEscape(created.ID)+"/followup",
		url.Values{"channel": {"sms"}, "to": {"555-1"}})
	if ui.Code != http.StatusSeeOther {
		t.Fatalf("ui code = %d", ui.Code)
	}
	// Adapter 2: River worker chain (middleware + worker).
	mw, err := river.NewFencingMiddleware(river.FencingConfig{
		Auth:   worker.NewTenantAuth([]string{"acme"}),
		Claims: idempotency.NewMemory(), LeaseTTL: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(map[string]string{"tenant_id": "acme"})
	row := &rivertype.JobRow{ID: 11, Kind: "followup-send", EncodedArgs: encoded}
	job := &riverqueue.Job[worker.FollowupArgs]{Args: worker.FollowupArgs{
		LeadID: "l2", LeadName: "Bo", Channel: "email", To: "b@x.io",
	}}
	w := &worker.FollowupWorker{Ops: r.ops}
	if err := mw.Work(context.Background(), row, func(fenced context.Context) error {
		return w.Work(fenced, job)
	}); err != nil {
		t.Fatal(err)
	}
	if r.mail.calls != 2 {
		t.Fatalf("sender calls = %d, want 2 (one per adapter)", r.mail.calls)
	}
	// Identical outcome shape: both journal-confirmed.
	for _, k := range []minirun.Key{
		{Tenant: "acme", Namespace: "followup", Key: created.ID + "/sms"},
		{Tenant: "acme", Namespace: "followup", Key: "l2/email"},
	} {
		eff, err := r.runs.Journal.Lookup(r.ctx, k)
		if err != nil {
			t.Fatal(err)
		}
		if eff.State != minirun.StateConfirmed {
			t.Fatalf("key %v state = %q", k, eff.State)
		}
	}
}

func TestConvergeApprovalAdapters(t *testing.T) {
	r := newConvergeRig(t)
	c := r.loginCookie(t)
	// Estimate via CLI, approval via UI, completion via durable wake.
	req := writeReq(t, `{"address":"2 Main","type":"apartment","bedrooms":2}`)
	if code := run([]string{"price", "--request", req, "--key", "ck-appr"}); code != exitOK {
		t.Fatalf("cli code = %d", code)
	}
	appr := r.post(t, c, "/estimates/ck-appr/approval", url.Values{
		"to": {"Ana <555-1>"}, "summary": {"Clean apartment"},
		"address": {"2 Main"}, "type": {"apartment"}, "bedrooms": {"2"},
	})
	if appr.Code != http.StatusSeeOther {
		b, _ := io.ReadAll(appr.Result().Body)
		t.Fatalf("approval code = %d: %s", appr.Code, b)
	}
	inbox, err := r.ops.ListInbox(r.ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(inbox) != 1 || inbox[0].State != "pending" {
		t.Fatalf("inbox = %+v", inbox)
	}
	// Separation of duties: requester op-1 cannot decide; op-2 does.
	self := r.post(t, c, "/approvals/"+inbox[0].ApprovalID+"/decide",
		url.Values{"verdict": {"approve"}, "note": {"self"}})
	if self.Code == http.StatusSeeOther {
		t.Fatal("self-approval accepted")
	}
	d := r.loginCookieAs(t, "op-2")
	dec := r.post(t, d, "/approvals/"+inbox[0].ApprovalID+"/decide",
		url.Values{"verdict": {"approve"}, "note": {"ok"}})
	if dec.Code != http.StatusSeeOther {
		t.Fatalf("decide code = %d", dec.Code)
	}
	// Durable adapter: the wake turn (river resume in production).
	r.advance(2 * time.Minute)
	wfID := "appr-" + inbox[0].ApprovalID
	mom := identity.WithIdentity(context.Background(),
		identity.Identity{Tenant: "acme", Principal: "op-2"})
	// B1 resend contract: same verdict repeats succeed (heal),
	// conflicting verdicts stay refused.
	if err := r.ops.DecideEstimate(mom, inbox[0].ApprovalID, true, "dupe-check"); err != nil {
		t.Fatalf("same-verdict resend: %v", err)
	}
	if err := r.ops.DecideEstimate(mom, inbox[0].ApprovalID, false, "flip"); err == nil ||
		!strings.Contains(err.Error(), "conflicting") {
		t.Fatalf("conflicting decide = %v, want conflict refusal", err)
	}
	// Wake via the flow's own Resume (the river ResumeWorker calls
	// this exact method in production).
	if err := r.flow.Resume(r.ctx, "acme", wfID); err != nil {
		t.Fatal(err)
	}
	if r.mail.calls != 1 {
		t.Fatalf("sender calls = %d, want exactly 1", r.mail.calls)
	}
	// Receipts converge: proposal + issued verdict visible through
	// the canonical op (shared evidence store).
	recs, err := r.ops.ListReceipts(r.ctx, "wf:"+wfID, 10)
	if err != nil {
		t.Fatal(err)
	}
	var decisions []string
	for _, rc := range recs {
		decisions = append(decisions, rc.Decision)
	}
	if len(decisions) != 2 || decisions[0] != "proposed" || decisions[1] != "issued" {
		t.Fatalf("decisions = %v", decisions)
	}
}
