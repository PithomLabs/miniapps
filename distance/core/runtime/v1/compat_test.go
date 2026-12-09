package v1

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Golden vectors pin the v1 wire bytes. Any contract change must bump
// the version (new package), never edit these in place.
var goldenEnvelope = `{"contract":"distance-agent-runtime/v1","tenant":"tn_1","project":"pr_1","conversation_id":"cv_1","run_id":"rn_1","generation":2,"tool_call_id":"tc_1","idempotency_key":"key-1","expires_at":"2026-12-09T12:00:00Z","budget_remaining":{"turns":5,"model_calls":10,"tool_calls":20,"repeat_signature_cap":3,"wall_deadline":"2026-12-09T13:00:00Z","token_cap":50000,"cost_cap_minor":2500,"retry_count":2,"response_bytes":65536},"digests":{"knowledge":"kb-d1","policy":"pol-d1"},"tool":"book","input":{"slot":"2026-12-10T09:00:00Z/PT1H","contact_ref":"ct_1","idempotency_key":"key-1"}}`

var goldenInputs = map[Tool]string{
	ToolKBLookup:          `{"query":"cancel policy","top_k":3}`,
	ToolExtractFields:     `{"transcript_ref":"ms_9","schema_v":"lead/v2"}`,
	ToolCheckAvailability: `{"resource":"room-A","window":"2026-12-10"}`,
	ToolBook:              `{"slot":"2026-12-10T09:00:00Z/PT1H","contact_ref":"ct_1","idempotency_key":"key-1"}`,
	ToolEscalate:          `{"reason":"over budget","destination_hint":"owner"}`,
	ToolRespond:           `{"channel":"slack","thread_ref":"thr-1","body":"On it.","idempotency_key":"key-2"}`,
}

var goldenReceipt = `{"contract":"distance-agent-runtime/v1","receipt_id":"rc_1","run_id":"rn_1","conversation_id":"cv_1","kind":"effect","actor":"core","at":"2026-12-09T12:00:01Z","digests":{"run":"run-d1","policy":"pol-d1","knowledge":"kb-d1"},"detail":{"outcome":"booked"},"mode":"live"}`

var goldenReport = `{"contract":"distance-agent-runtime/v1","run_id":"rn_1","usage":{"tokens_in":120,"tokens_out":45,"model_calls":2,"tool_calls":3},"outcome":"completed","proposal_refs":["ef_1"],"stop_reason":"turn_complete"}`

func fixedNow() time.Time { return time.Date(2026, 12, 9, 11, 0, 0, 0, time.UTC) }

func TestGoldenEnvelopeRoundTrip(t *testing.T) {
	e, err := DecodeEnvelope([]byte(goldenEnvelope))
	if err != nil {
		t.Fatal(err)
	}
	wall := time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC)
	if err := e.ValidateAt(fixedNow(), wall); err != nil {
		t.Fatal(err)
	}
	in, err := e.DecodeInput()
	if err != nil {
		t.Fatal(err)
	}
	book, ok := in.(BookInput)
	if !ok || book.ContactRef != "ct_1" {
		t.Fatalf("input: %#v", in)
	}
	class, err := e.Tool.Class()
	if err != nil || class != ClassEffectProposal {
		t.Fatalf("class: %v %v", class, err)
	}
}

func TestGoldenInputsAllTools(t *testing.T) {
	if len(goldenInputs) != 6 {
		t.Fatalf("tools: %d, want exactly 6 (no shell/FS/HTTP/SQL/MCP surface)", len(goldenInputs))
	}
	wantClass := map[Tool]AuthorityClass{
		ToolKBLookup: ClassRead, ToolExtractFields: ClassPureCompute,
		ToolCheckAvailability: ClassBoundedRead, ToolBook: ClassEffectProposal,
		ToolEscalate: ClassEffectProposal, ToolRespond: ClassEffectProposal,
	}
	for tool, raw := range goldenInputs {
		e := &Envelope{Tool: tool, Input: json.RawMessage(raw)}
		in, err := e.DecodeInput()
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		if in == nil {
			t.Fatalf("%s: nil input", tool)
		}
		class, err := tool.Class()
		if err != nil || class != wantClass[tool] {
			t.Fatalf("%s: class %v %v", tool, class, err)
		}
	}
	// Proposals never execute inline: the contract has no execution
	// surface at all (no URL, command, query, or handler field).
	for tool, raw := range goldenInputs {
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		for _, banned := range []string{"url", "command", "handler", "sql", "shell", "path", "endpoint", "exec", "script"} {
			if _, ok := m[banned]; ok {
				t.Fatalf("%s: execution-shaped field %q", tool, banned)
			}
		}
	}
}

func TestGoldenReceiptAndReport(t *testing.T) {
	r, err := DecodeReceipt([]byte(goldenReceipt))
	if err != nil {
		t.Fatal(err)
	}
	if r.Kind != ReceiptEffect || r.Mode != ReceiptLive {
		t.Fatalf("receipt: %+v", r)
	}
	rep, err := DecodeRunReport([]byte(goldenReport))
	if err != nil {
		t.Fatal(err)
	}
	if rep.Usage.ToolCalls != 3 || len(rep.ProposalRefs) != 1 {
		t.Fatalf("report: %+v", rep)
	}
}

func TestUnknownFieldsRefused(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		fn   func([]byte) error
	}{
		{"envelope-top", `{"contract":"distance-agent-runtime/v1","bogus":1}`, func(b []byte) error { _, err := DecodeEnvelope(b); return err }},
		{"envelope-nested", strings.Replace(goldenEnvelope, `"tool":"book"`, `"tool":"book","bogus":1`, 1), func(b []byte) error { _, err := DecodeEnvelope(b); return err }},
		{"envelope-digests", strings.Replace(goldenEnvelope, `"policy":"pol-d1"`, `"policy":"pol-d1","bogus":"x"`, 1), func(b []byte) error { _, err := DecodeEnvelope(b); return err }},
		{"input", `{"query":"q","top_k":3,"bogus":true}`, func(b []byte) error {
			e := &Envelope{Tool: ToolKBLookup, Input: b}
			_, err := e.DecodeInput()
			return err
		}},
		{"receipt", strings.Replace(goldenReceipt, `"mode":"live"`, `"mode":"live","bogus":0`, 1), func(b []byte) error { _, err := DecodeReceipt(b); return err }},
		{"report", strings.Replace(goldenReport, `"stop_reason"`, `"bogus":0,"stop_reason"`, 1), func(b []byte) error { _, err := DecodeRunReport(b); return err }},
		{"outcome", `{"status":"ok","bogus":1}`, func(b []byte) error { _, err := DecodeOutcome(b); return err }},
		{"trailing", goldenReceipt + " {}", func(b []byte) error { _, err := DecodeReceipt(b); return err }},
	}
	for _, c := range cases {
		if err := c.fn([]byte(c.raw)); err == nil {
			t.Errorf("%s: accepted", c.name)
		}
	}
}

func TestVersionPinRefusesStale(t *testing.T) {
	for _, stale := range []string{"distance-agent-runtime/v0", "distance-agent-runtime/v2", "v1", ""} {
		raw := strings.Replace(goldenEnvelope, `"contract":"distance-agent-runtime/v1"`, `"contract":"`+stale+`"`, 1)
		e, err := DecodeEnvelope([]byte(raw))
		if err != nil {
			continue // strict layer already refused (empty is fine too)
		}
		wall := time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC)
		if err := e.ValidateAt(fixedNow(), wall); err == nil {
			t.Errorf("contract %q accepted", stale)
		}
		rawR := strings.Replace(goldenReceipt, `"contract":"distance-agent-runtime/v1"`, `"contract":"`+stale+`"`, 1)
		if r, err := DecodeReceipt([]byte(rawR)); err == nil {
			if err := r.Validate(); err == nil {
				t.Errorf("receipt contract %q accepted", stale)
			}
		}
	}
}

func TestEnvelopeExpiryRules(t *testing.T) {
	now := fixedNow()
	wall := time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC)
	base, err := DecodeEnvelope([]byte(goldenEnvelope))
	if err != nil {
		t.Fatal(err)
	}
	// Past expiry refused.
	past := *base
	past.ExpiresAt = now.Add(-time.Minute)
	if err := past.ValidateAt(now, wall); err == nil {
		t.Error("past expiry accepted")
	}
	// Expiry beyond the run wall refused.
	far := *base
	far.ExpiresAt = wall.Add(time.Hour)
	if err := far.ValidateAt(now, wall); err == nil {
		t.Error("over-wall expiry accepted")
	}
	// Missing run deadline refused (unbounded runs do not exist).
	if err := base.ValidateAt(now, time.Time{}); err == nil {
		t.Error("missing wall deadline accepted")
	}
	// Missing IDs refused.
	for _, mut := range []func(*Envelope){func(e *Envelope) { e.Tenant = "" }, func(e *Envelope) { e.RunID = "" }, func(e *Envelope) { e.IdempotencyKey = "" }, func(e *Envelope) { e.Generation = -1 }} {
		c := *base
		mut(&c)
		if err := c.ValidateAt(now, wall); err == nil {
			t.Error("missing ID accepted")
		}
	}
	// Unknown tool refused.
	c := *base
	c.Tool = "shell"
	if err := c.ValidateAt(now, wall); err == nil {
		t.Error("unknown tool accepted")
	}
}

func TestInputBounds(t *testing.T) {
	kb := func(top int) error {
		e := &Envelope{Tool: ToolKBLookup, Input: json.RawMessage(
			`{"query":"q","top_k":` + string(rune('0'+top)) + `}`)}
		_, err := e.DecodeInput()
		return err
	}
	if err := kb(0); err == nil {
		t.Error("top_k=0 accepted")
	}
	if err := kb(6); err == nil {
		t.Error("top_k=6 accepted")
	}
	if err := kb(5); err != nil {
		t.Errorf("top_k=5: %v", err)
	}
	// Empty query refused; empty reason refused; empty body refused.
	for tool, raw := range map[Tool]string{
		ToolKBLookup: `{"query":"","top_k":3}`,
		ToolEscalate: `{"reason":""}`,
		ToolRespond:  `{"channel":"slack","body":"","idempotency_key":"k"}`,
		ToolBook:     `{"slot":"s","contact_ref":"c","idempotency_key":""}`,
	} {
		e := &Envelope{Tool: tool, Input: json.RawMessage(raw)}
		if _, err := e.DecodeInput(); err == nil {
			t.Errorf("%s: empty required field accepted", tool)
		}
	}
	// Optional fields may be empty.
	e := &Envelope{Tool: ToolEscalate, Input: json.RawMessage(`{"reason":"r","destination_hint":""}`)}
	if _, err := e.DecodeInput(); err != nil {
		t.Errorf("empty hint: %v", err)
	}
	e = &Envelope{Tool: ToolRespond, Input: json.RawMessage(`{"channel":"c","thread_ref":"","body":"b","idempotency_key":"k"}`)}
	if _, err := e.DecodeInput(); err != nil {
		t.Errorf("empty thread: %v", err)
	}
}

func TestOutcomeInvariants(t *testing.T) {
	if err := Ok("rc").Validate(); err != nil {
		t.Errorf("ok: %v", err)
	}
	if err := Refused("", "rc").Validate(); err == nil {
		t.Error("refused without code accepted")
	}
	if err := Refused(CodePolicy, "rc").Validate(); err != nil {
		t.Errorf("refused: %v", err)
	}
	// Unknown REQUIRES a reconcile reference (constructor cannot
	// express it, Validate refuses it).
	if err := Unknown("", "rc").Validate(); err == nil {
		t.Error("unknown without reconcile_ref accepted")
	}
	if err := Unknown("rec:1", "rc").Validate(); err != nil {
		t.Errorf("unknown: %v", err)
	}
	bogus := Outcome{Status: "bogus"}
	if err := bogus.Validate(); err == nil {
		t.Error("bogus status accepted")
	}
	raw, _ := json.Marshal(Unknown("rec:1", "rc"))
	o, err := DecodeOutcome(raw)
	if err != nil || o.ReconcileRef != "rec:1" {
		t.Fatalf("decode: %+v %v", o, err)
	}
}

func TestBudgetsValidate(t *testing.T) {
	wall := time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC)
	good := Budgets{Turns: 1, WallDeadline: wall}
	if err := good.Validate(); err != nil {
		t.Errorf("good: %v", err)
	}
	bad := good
	bad.Turns = -1
	if err := bad.Validate(); err == nil {
		t.Error("negative turns accepted")
	}
	zero := good
	zero.WallDeadline = time.Time{}
	if err := zero.Validate(); err == nil {
		t.Error("missing wall deadline accepted")
	}
}

func TestNoCredentialShapedFields(t *testing.T) {
	// The contract must never carry credentials: walk every golden
	// document's keys and refuse the banned set (exact key match —
	// "idempotency_key" is fine, "api_key" is not).
	banned := map[string]bool{"token": true, "secret": true, "password": true,
		"passwd": true, "credentials": true, "dsn": true, "api_key": true,
		"apikey": true, "private_key": true, "bearer": true, "authorization": true}
	docs := []string{goldenEnvelope, goldenReceipt, goldenReport, `{"status":"unknown","reconcile_ref":"r","receipt_id":"x"}`}
	for _, raw := range goldenInputs {
		docs = append(docs, raw)
	}
	var walk func(v any, path string)
	walk = func(v any, path string) {
		switch n := v.(type) {
		case map[string]any:
			for k, val := range n {
				if banned[strings.ToLower(k)] {
					t.Errorf("credential-shaped key %q at %s", k, path)
				}
				walk(val, path+"."+k)
			}
		case []any:
			for i, val := range n {
				_ = i
				walk(val, path)
			}
		}
	}
	for _, d := range docs {
		var v any
		if err := json.Unmarshal([]byte(d), &v); err != nil {
			t.Fatal(err)
		}
		walk(v, "$")
	}
}
