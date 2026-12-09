package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	"github.com/PithomLabs/miniapp-studio/t1/approvals"
	"github.com/PithomLabs/miniapp-studio/t1/durable"
	"github.com/PithomLabs/miniapp-studio/t1/evalkit"
	"github.com/PithomLabs/miniapp-studio/t1/evidence"
	"github.com/PithomLabs/miniapp-studio/t1/httpbound"
	"github.com/PithomLabs/miniapp-studio/t1/observe"
	"github.com/PithomLabs/miniapp-studio/t1/webauth"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/approval"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/contacts"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/lead"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/pricing"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/usecase"
)

type allowAll struct{}

func (allowAll) Allows(context.Context, authz.Permission) (bool, error) { return true, nil }

type stubSender struct{ calls int }

func (s *stubSender) Issue(_ context.Context, _, _, _, _ string) (string, error) {
	s.calls++
	return "msg-1", nil
}

func (s *stubSender) Query(_ context.Context, _ string) (approval.DeliveryState, string, error) {
	return approval.DeliveryUnknown, "", nil
}

func loadCard(t *testing.T) pricing.RateCard {
	t.Helper()
	raw, err := os.ReadFile("testdata/ratecard.sample.json")
	if err != nil {
		t.Fatal(err)
	}
	var card pricing.RateCard
	if err := json.Unmarshal(raw, &card); err != nil {
		t.Fatal(err)
	}
	return card
}

type rig struct {
	h    http.Handler
	mail *stubSender
}

func newRig(t *testing.T) rig {
	t.Helper()
	card := loadCard(t)
	runs := minirun.MemoryStores()
	runs.Authz = allowAll{}
	runs.Idempotency = idempotency.NewMemoryWithClock(time.Now().UTC)
	mail := &stubSender{}
	ev := evidence.NewMemory()
	flow, err := approval.NewFlow(approval.Config{
		Store:     durable.NewMemoryStore(),
		Approvals: approvals.NewMemory(evalkit.SystemClock{}),
		Runs:      runs,
		Sender:    mail,
		Evidence:  ev,
		Card:      card,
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
	hb, err := New(Config{
		Ops: ops, Sessions: webauth.NewMemory(),
		OperatorToken: "op-secret", WebhookToken: "wh-secret",
		HTTP: httpbound.Config{ReadTimeout: time.Second,
			WriteTimeout: time.Second, MaxBodyBytes: 1 << 20},
	})
	if err != nil {
		t.Fatal(err)
	}
	return rig{h: hb.Handler(), mail: mail}
}

// login performs the login form flow and returns the session cookie.
func (r rig) login(t *testing.T) *http.Cookie {
	t.Helper()
	return r.loginAs(t, "op-1")
}

func (r rig) loginAs(t *testing.T, principal string) *http.Cookie {
	t.Helper()
	form := url.Values{"tenant": {"acme"}, "principal": {principal}, "token": {"op-secret"}}
	req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("login code = %d", rec.Code)
	}
	for _, c := range rec.Result().Cookies() {
		return c
	}
	t.Fatal("no session cookie")
	return nil
}

func get(t *testing.T, r rig, c *http.Cookie, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	if c != nil {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	return rec
}

func postForm(t *testing.T, r rig, c *http.Cookie, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if c != nil {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	return rec
}

func body(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	b, err := io.ReadAll(rec.Result().Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestNewRejectsEmptyTokens(t *testing.T) {
	r := newRig(t)
	_ = r
	if _, err := New(Config{}); err == nil {
		t.Fatal("expected error for empty config")
	}
}

func TestAuthGateAndLogin(t *testing.T) {
	r := newRig(t)
	if rec := get(t, r, nil, "/leads"); rec.Code != http.StatusSeeOther {
		t.Fatalf("anon code = %d, want redirect to login", rec.Code)
	}
	bad := postForm(t, r, nil, "/login",
		url.Values{"tenant": {"acme"}, "principal": {"op-1"}, "token": {"wrong"}})
	if bad.Code != http.StatusUnauthorized {
		t.Fatalf("bad login code = %d", bad.Code)
	}
	c := r.login(t)
	if rec := get(t, r, c, "/leads"); rec.Code != http.StatusOK {
		t.Fatalf("authed code = %d", rec.Code)
	} else if !strings.Contains(body(t, rec), "Leads") {
		t.Fatal("leads screen missing")
	}
}

func TestLeadCreateDetailFollowup(t *testing.T) {
	r := newRig(t)
	c := r.login(t)
	created := postForm(t, r, c, "/leads", url.Values{
		"name": {"Ana"}, "phone": {"555-1"},
	})
	if created.Code != http.StatusSeeOther {
		t.Fatalf("create code = %d", created.Code)
	}
	loc := created.Header().Get("Location")
	if !strings.HasPrefix(loc, "/leads/acme%2Flead-") {
		t.Fatalf("location = %q", loc)
	}
	detail := get(t, r, c, loc)
	if detail.Code != http.StatusOK || !strings.Contains(body(t, detail), "Ana") {
		t.Fatalf("detail code = %d", detail.Code)
	}
	fu := postForm(t, r, c, loc+"/followup", url.Values{
		"channel": {"sms"}, "to": {"555-1"},
	})
	if fu.Code != http.StatusSeeOther {
		t.Fatalf("followup code = %d", fu.Code)
	}
	if r.mail.calls != 1 {
		t.Fatalf("sender called %d times", r.mail.calls)
	}
}

func TestEstimateSubmitDetailApprovalFlow(t *testing.T) {
	r := newRig(t)
	c := r.login(t)
	sub := postForm(t, r, c, "/estimates", url.Values{
		"key": {"k1"}, "address": {"12 Main"},
		"type": {"residential_commercial"}, "sqft": {"2500"},
	})
	if sub.Code != http.StatusSeeOther {
		t.Fatalf("submit code = %d: %s", sub.Code, body(t, sub))
	}
	list := get(t, r, c, "/estimates")
	if !strings.Contains(body(t, list), "EST-TEST-0001") {
		t.Fatal("estimate missing from list")
	}
	detail := get(t, r, c, "/estimates/k1")
	if detail.Code != http.StatusOK || !strings.Contains(body(t, detail), "EST-TEST-0001") {
		t.Fatalf("detail code = %d", detail.Code)
	}
	appr := postForm(t, r, c, "/estimates/k1/approval", url.Values{
		"to": {"Ana <555-1>"}, "summary": {"Clean 2500 sqft"},
		"address": {"12 Main"}, "type": {"residential_commercial"}, "sqft": {"2500"},
	})
	if appr.Code != http.StatusSeeOther {
		t.Fatalf("approval code = %d: %s", appr.Code, body(t, appr))
	}
	inbox := get(t, r, c, "/approvals")
	page := body(t, inbox)
	if !strings.Contains(page, "pending") || !strings.Contains(page, "k1") {
		t.Fatal("inbox missing pending request")
	}
	// Extract the approval ID from the decide form action.
	idx := strings.Index(page, `/approvals/`)
	if idx < 0 {
		t.Fatal("no decide form")
	}
	rest := page[idx+len(`/approvals/`):]
	apprID := rest[:strings.Index(rest, `/decide`)]
	// Separation of duties: the requester (op-1) cannot decide;
	// a second operator (op-2) approves.
	self := postForm(t, r, c, "/approvals/"+apprID+"/decide", url.Values{
		"verdict": {"approve"}, "note": {"self"},
	})
	if self.Code == http.StatusSeeOther {
		t.Fatal("self-approval accepted")
	}
	d := r.loginAs(t, "op-2")
	dec := postForm(t, r, d, "/approvals/"+apprID+"/decide", url.Values{
		"verdict": {"approve"}, "note": {"ok"},
	})
	if dec.Code != http.StatusSeeOther {
		t.Fatalf("decide code = %d: %s", dec.Code, body(t, dec))
	}
	inbox2 := get(t, r, d, "/approvals")
	if !strings.Contains(body(t, inbox2), "approved") {
		t.Fatal("inbox missing approved verdict")
	}
}

func TestImportAndReceipts(t *testing.T) {
	r := newRig(t)
	c := r.login(t)
	imp := postForm(t, r, c, "/imports", url.Values{
		"batch":   {"b1"},
		"payload": {`[{"ID":"c1","Name":"A"},{"ID":"c2","Name":"B"}]`},
	})
	if imp.Code != http.StatusSeeOther {
		t.Fatalf("import code = %d: %s", imp.Code, body(t, imp))
	}
	list := get(t, r, c, "/imports")
	if !strings.Contains(body(t, list), "c1") {
		t.Fatal("imported contacts missing")
	}
	// A lead read leaves an audit receipt.
	_ = postForm(t, r, c, "/leads", url.Values{"name": {"Zed"}})
	rec := get(t, r, c, "/receipts")
	if rec.Code != http.StatusOK {
		t.Fatalf("receipts code = %d", rec.Code)
	}
}

func TestDoublePostConverges(t *testing.T) {
	// Crash/retry equivalence at the HTTP boundary: a retried
	// followup POST (client never saw the first 303) still yields
	// one logical send — the canonical op journals one outcome
	// per op and replays it to redeliveries.
	r := newRig(t)
	c := r.login(t)
	created := postForm(t, r, c, "/leads", url.Values{"name": {"Ana"}, "phone": {"555-1"}})
	loc := created.Header().Get("Location")
	for i := 0; i < 2; i++ {
		rec := postForm(t, r, c, loc+"/followup", url.Values{"channel": {"sms"}, "to": {"555-1"}})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("post %d code = %d", i, rec.Code)
		}
	}
	if r.mail.calls != 1 {
		t.Fatalf("sender called %d times, want exactly 1", r.mail.calls)
	}
}

func TestUISecretHygiene(t *testing.T) {
	// UI error paths never echo credentials: bad login, bad
	// webhook token, and op failures carry no secret material.
	r := newRig(t)
	// Wrong-token login must not reflect the presented token.
	bad2 := postForm(t, r, nil, "/login",
		url.Values{"tenant": {"acme"}, "principal": {"op-1"}, "token": {"CANARY-TOKEN-9f8"}})
	if strings.Contains(body(t, bad2), "CANARY-TOKEN-9f8") {
		t.Fatal("login error echoes the presented token")
	}
	// Webhook 401s are generic (no token oracle, no echo).
	req := httptest.NewRequest("POST", "/webhook/lead", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer CANARY-WH-aaa")
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("code = %d", rec.Code)
	}
	if strings.Contains(body(t, rec), "CANARY-WH-aaa") {
		t.Fatal("webhook error echoes the token")
	}
	// Authed op failures carry domain detail, never the DSN (the
	// rig has no DSN; assert the shape stays domain-scoped).
	c := r.login(t)
	missing := get(t, r, c, "/estimates/no-such-key")
	if missing.Code != http.StatusNotFound {
		t.Fatalf("code = %d", missing.Code)
	}
	if strings.Contains(body(t, missing), "postgres") {
		t.Fatal("detail error leaks store internals")
	}
}

func TestWebhookLead(t *testing.T) {
	r := newRig(t)
	call := func(token, tenant, payload string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/webhook/lead", strings.NewReader(payload))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if tenant != "" {
			req.Header.Set("X-Tenant", tenant)
		}
		rec := httptest.NewRecorder()
		r.h.ServeHTTP(rec, req)
		return rec
	}
	if rec := call("wrong", "acme", `{"Name":"W"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token code = %d", rec.Code)
	}
	if rec := call("wh-secret", "", `{"Name":"W"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing tenant code = %d", rec.Code)
	}
	rec := call("wh-secret", "acme", `{"Name":"Webby","Phone":"555-9"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("webhook code = %d: %s", rec.Code, body(t, rec))
	}
	// The webhook-created lead is visible on the Leads screen.
	c := r.login(t)
	list := get(t, r, c, "/leads")
	if !strings.Contains(body(t, list), "Webby") {
		t.Fatal("webhook lead missing from UI")
	}
}

func TestObserveEmitsSanitizedRequest(t *testing.T) {
	var buf testBuffer
	shutdown, err := observe.Setup(context.Background(), observe.Config{Service: "test", Stdout: &buf})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })
	r := newRig(t)
	c := r.loginAs(t, "op-9")
	// A lead detail URL carries an ID; telemetry must show the
	// PATTERN, never the ID, and no token anywhere.
	rec := get(t, r, c, "/leads/acme%2Flead-1")
	_ = rec
	_ = shutdown(context.Background())
	out := buf.String()
	if !strings.Contains(out, "GET /leads/{id}") && !strings.Contains(out, "leads") {
		t.Fatalf("no request span/log emitted:\n%s", out)
	}
	if strings.Contains(out, "acme%2Flead-1") || strings.Contains(out, "acme/lead-1") {
		t.Fatalf("lead ID leaked into telemetry:\n%s", out)
	}
	if strings.Contains(out, "op-secret") || strings.Contains(out, "op-9") {
		t.Fatalf("credential/principal leaked into telemetry:\n%s", out)
	}
}

type testBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *testBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *testBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
