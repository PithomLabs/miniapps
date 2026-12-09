package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "github.com/PithomLabs/miniapps/distance/core/runtime/v1"

	"github.com/PithomLabs/miniapps/distance/agent/knowledge"
)

func testDigest(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func testBindings() Bindings {
	return Bindings{
		Tenant: "tn_t", Project: "pr_t", RunID: "rn_t", ConversationID: "cv_t",
		Generation: 0, PolicyDigest: testDigest([]byte("pol")), KnowledgeDigest: testDigest([]byte("kb")),
		ClaimExpiresAt: time.Now().UTC().Add(time.Hour),
	}
}

const testKBText = "Booking policy: confirm every hold.\n\nRooms are bookable daily.\n\nRefunds need owner approval daily."

func testKB(t *testing.T) *knowledge.Loaded {
	t.Helper()
	content := []byte(testKBText)
	d := testDigest(content)
	loaded, err := knowledge.Load(
		knowledge.Served{Ref: "corpus:v1:kb", Digest: d, Content: content},
		knowledge.Pins{Knowledge: knowledge.Pin{Ref: "corpus:v1:kb", Digest: d}, Version: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	return &loaded
}

// fakeReader scripts one Check outcome and records scopes.
type fakeReader struct {
	mu      sync.Mutex
	windows []Window
	err     error
	calls   [][3]string // resource/from/to per call
	block   bool        // honor ctx only (timeout tests)
}

func (f *fakeReader) Check(ctx context.Context, resource string, from, to time.Time) ([]Window, error) {
	if f.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, [3]string{resource, from.UTC().Format(time.RFC3339), to.UTC().Format(time.RFC3339)})
	return f.windows, f.err
}

// fakeWriter scripts one Submit outcome and records submissions.
type fakeWriter struct {
	mu    sync.Mutex
	out   []byte
	err   error
	calls []submitCall
}

type submitCall struct {
	ToolCallID string
	Envelope   []byte
}

func (f *fakeWriter) Submit(_ context.Context, tc string, env []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, submitCall{tc, append([]byte(nil), env...)})
	return f.out, f.err
}

func testRunner(t *testing.T) (*Runner, *fakeReader, *fakeWriter) {
	t.Helper()
	rd, wr := &fakeReader{}, &fakeWriter{}
	r, err := New(Config{
		Bindings: testBindings(), KB: testKB(t),
		Transcripts: map[string]string{"tr1": "please book room@2030-02-03T10:00:00Z contact_ref: ct_9"},
		Reader:      rd, Writer: wr,
	})
	if err != nil {
		t.Fatal(err)
	}
	return r, rd, wr
}

func exec(t *testing.T, r *Runner, tool v1.Tool, input any) (Result, error) {
	t.Helper()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return r.Exec(context.Background(), Call{ToolCallID: "tc_1_0", Tool: tool, Input: raw, TurnsLeft: 7})
}

func TestRunnerBindingsValidation(t *testing.T) {
	good := testBindings()
	for name, mut := range map[string]func(*Bindings){
		"tenant":    func(b *Bindings) { b.Tenant = "" },
		"run":       func(b *Bindings) { b.RunID = "" },
		"conv":      func(b *Bindings) { b.ConversationID = "" },
		"policy":    func(b *Bindings) { b.PolicyDigest = "" },
		"knowledge": func(b *Bindings) { b.KnowledgeDigest = "" },
	} {
		b := good
		mut(&b)
		if _, err := New(Config{Bindings: b}); !errors.Is(err, ErrBadInput) {
			t.Fatalf("%s: %v (want ErrBadInput)", name, err)
		}
	}
}

func TestKBHappy(t *testing.T) {
	r, _, _ := testRunner(t)
	res, err := exec(t, r, v1.ToolKBLookup, map[string]any{"query": "daily bookable", "top_k": 2})
	if err != nil {
		t.Fatalf("kb: %v", err)
	}
	out, ok := res.Output.(KBOutput)
	if !ok || len(out.Passages) != 2 {
		t.Fatalf("output: %+v", res.Output)
	}
	// "Rooms are bookable daily." scores 2 (daily+bookable);
	// "Refunds ... daily." scores 1: rank + deterministic order.
	if out.Passages[0].Score != 2 || out.Passages[1].Score != 1 {
		t.Fatalf("ranking: %+v", out.Passages)
	}
	if out.Provenance["digest"] != r.kb.Digest || out.Provenance["ref"] != r.kb.Ref {
		t.Fatalf("provenance: %+v", out.Provenance)
	}
	if res.Receipt != nil {
		t.Fatal("read returned a receipt")
	}
}

func TestKBEmptyAndRefusals(t *testing.T) {
	r, _, _ := testRunner(t)
	res, err := exec(t, r, v1.ToolKBLookup, map[string]any{"query": "zzz-no-match", "top_k": 3})
	if err != nil {
		t.Fatalf("empty: %v", err)
	}
	if out := res.Output.(KBOutput); len(out.Passages) != 0 {
		t.Fatalf("empty: %+v", out.Passages)
	}
	for name, in := range map[string]any{
		"no query":  map[string]any{"top_k": 2},
		"top_k 0":   map[string]any{"query": "x", "top_k": 0},
		"top_k 6":   map[string]any{"query": "x", "top_k": 6},
		"unknown":   map[string]any{"query": "x", "top_k": 1, "mode": "fuzzy"},
		"malformed": "not-json",
	} {
		raw, _ := json.Marshal(in)
		if in == "not-json" {
			raw = []byte("{oops")
		}
		_, err := r.Exec(context.Background(), Call{ToolCallID: "tc_1_0", Tool: v1.ToolKBLookup, Input: raw})
		if !errors.Is(err, ErrBadInput) {
			t.Fatalf("%s: %v (want ErrBadInput)", name, err)
		}
	}
	// No KB loaded refuses (lookup without verified content).
	bare, err := New(Config{Bindings: testBindings()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec(t, bare, v1.ToolKBLookup, map[string]any{"query": "x", "top_k": 1}); !errors.Is(err, ErrRefused) {
		t.Fatalf("no-kb: %v (want ErrRefused)", err)
	}
}

func TestExtractHappy(t *testing.T) {
	r, _, _ := testRunner(t)
	// Greedy-leftmost resource match is deterministic: "meeting
	// room@TS" extracts the full two-word resource (advisory —
	// Core revalidates at proposal time).
	r.scripts["tr1"] = "meeting room@2030-02-03T10:00:00Z contact_ref: ct_9"
	res, err := exec(t, r, v1.ToolExtractFields, map[string]any{"transcript_ref": "tr1", "schema_v": "booking-v1"})
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	out := res.Output.(ExtractOutput)
	if out.Fields["slot"] != "meeting room@2030-02-03T10:00:00Z" || out.Fields["contact_ref"] != "ct_9" {
		t.Fatalf("fields: %+v", out.Fields)
	}
	// No-match transcript: valid empty field set (found-only keys).
	r2, _ := New(Config{Bindings: testBindings(), Transcripts: map[string]string{"tr9": "hello there"}})
	res, err = r2.Exec(context.Background(), Call{ToolCallID: "tc_1_0", Tool: v1.ToolExtractFields,
		Input: json.RawMessage(`{"transcript_ref":"tr9","schema_v":"booking-v1"}`)})
	if err != nil {
		t.Fatalf("no-match: %v", err)
	}
	if len(res.Output.(ExtractOutput).Fields) != 0 {
		t.Fatalf("no-match: %+v", res.Output)
	}
}

func TestExtractRefusals(t *testing.T) {
	r, _, _ := testRunner(t)
	if _, err := exec(t, r, v1.ToolExtractFields, map[string]any{"transcript_ref": "tr1", "schema_v": "mind-read-v9"}); !errors.Is(err, ErrUnknownSchema) {
		t.Fatalf("schema: %v", err)
	}
	if _, err := exec(t, r, v1.ToolExtractFields, map[string]any{"transcript_ref": "tr-void", "schema_v": "booking-v1"}); !errors.Is(err, ErrUnknownTranscript) {
		t.Fatalf("transcript: %v", err)
	}
	for name, raw := range map[string]string{
		"no ref":    `{"schema_v":"booking-v1"}`,
		"no schema": `{"transcript_ref":"tr1"}`,
		"unknown":   `{"transcript_ref":"tr1","schema_v":"booking-v1","extra":1}`,
		"garbage":   `[1,2`,
	} {
		_, err := r.Exec(context.Background(), Call{ToolCallID: "tc_1_0", Tool: v1.ToolExtractFields, Input: json.RawMessage(raw)})
		if !errors.Is(err, ErrBadInput) {
			t.Fatalf("%s: %v (want ErrBadInput)", name, err)
		}
	}
}

func TestCheckHappy(t *testing.T) {
	r, rd, _ := testRunner(t)
	from := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	to := from.Add(2 * time.Hour)
	rd.windows = []Window{{Start: from.Add(30 * time.Minute), End: from.Add(90 * time.Minute)}}
	res, err := exec(t, r, v1.ToolCheckAvailability,
		map[string]any{"resource": "room", "window": from.Format(time.RFC3339) + "/" + to.Format(time.RFC3339)})
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	out := res.Output.(CheckOutput)
	if len(out.Windows) != 1 || out.Resource != "room" || out.From != from.Format(time.RFC3339) {
		t.Fatalf("output: %+v", out)
	}
	if len(rd.calls) != 1 || rd.calls[0][0] != "room" {
		t.Fatalf("scope: %+v", rd.calls)
	}
}

func TestCheckRefusals(t *testing.T) {
	r, rd, _ := testRunner(t)
	goodWin := "2030-01-01T10:00:00Z/2030-01-01T12:00:00Z"
	for name, in := range map[string]any{
		"no resource": map[string]any{"window": goodWin},
		"no window":   map[string]any{"resource": "room"},
		"no slash":    map[string]any{"resource": "room", "window": "tomorrow"},
		"bad from":    map[string]any{"resource": "room", "window": "soon/2030-01-01T12:00:00Z"},
		"bad to":      map[string]any{"resource": "room", "window": "2030-01-01T10:00:00Z/later"},
		"to<=from":    map[string]any{"resource": "room", "window": "2030-01-01T12:00:00Z/2030-01-01T10:00:00Z"},
		"unknown":     map[string]any{"resource": "room", "window": goodWin, "limit": 3},
	} {
		if _, err := exec(t, r, v1.ToolCheckAvailability, in); !errors.Is(err, ErrBadInput) {
			t.Fatalf("%s: %v (want ErrBadInput)", name, err)
		}
	}
	if len(rd.calls) != 0 {
		t.Fatalf("refused calls reached the seam: %+v", rd.calls)
	}
	// Seam errors pass through typed (fenced/refused/unavailable).
	for name, err := range map[string]error{
		"fenced": ErrFenced, "refused": ErrRefused, "down": ErrUnavailable,
	} {
		rd.err = err
		_, got := exec(t, r, v1.ToolCheckAvailability, map[string]any{"resource": "room", "window": goodWin})
		if !errors.Is(got, err) {
			t.Fatalf("%s: %v", name, got)
		}
	}
	rd.err = nil
	// Nil reader is unavailable, never a panic.
	bare, _ := New(Config{Bindings: testBindings()})
	if _, err := exec(t, bare, v1.ToolCheckAvailability, map[string]any{"resource": "room", "window": goodWin}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("nil reader: %v", err)
	}
}

func TestCheckTimeout(t *testing.T) {
	rd := &fakeReader{block: true}
	r, _ := New(Config{Bindings: testBindings(), Reader: rd})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := r.Exec(ctx, Call{ToolCallID: "tc_1_0", Tool: v1.ToolCheckAvailability,
		Input: json.RawMessage(`{"resource":"room","window":"2030-01-01T10:00:00Z/2030-01-01T12:00:00Z"}`)})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err: %v (want DeadlineExceeded)", err)
	}
}

func TestProposeBook(t *testing.T) {
	r, _, wr := testRunner(t)
	wr.out = []byte(`{"effect_id":"ef_1","receipt_id":"rc_1","status":"pending"}`)
	in := map[string]any{"slot": "room@2030-02-03T10:00:00Z", "contact_ref": "ct_9", "idempotency_key": "ik-1"}
	res, err := exec(t, r, v1.ToolBook, in)
	if err != nil {
		t.Fatalf("book: %v", err)
	}
	if res.Receipt == nil || res.Receipt.EffectID != "ef_1" || res.Receipt.ReceiptID != "rc_1" {
		t.Fatalf("receipt: %+v", res.Receipt)
	}
	if res.Output != nil {
		t.Fatal("proposal returned output (receipts only)")
	}
	// The submitted envelope is a well-formed v1 proposal carrying
	// run bindings, digests, key, and claim-bounded expiry.
	if len(wr.calls) != 1 || wr.calls[0].ToolCallID != "tc_1_0" {
		t.Fatalf("submissions: %+v", wr.calls)
	}
	env, err := v1.DecodeEnvelope(wr.calls[0].Envelope)
	if err != nil {
		t.Fatalf("envelope: %v", err)
	}
	b := testBindings()
	if env.Contract != v1.ContractID || env.Tenant != b.Tenant || env.RunID != b.RunID ||
		env.ConversationID != b.ConversationID || env.ToolCallID != "tc_1_0" || env.Tool != v1.ToolBook {
		t.Fatalf("env bindings: %+v", env)
	}
	if env.IdempotencyKey != "p5:rn_t:tc_1_0" || EffectKey("rn_t", "tc_1_0") != env.IdempotencyKey {
		t.Fatalf("key: %q", env.IdempotencyKey)
	}
	if env.Digests.Knowledge != b.KnowledgeDigest || env.Digests.Policy != b.PolicyDigest {
		t.Fatalf("digests: %+v", env.Digests)
	}
	// Envelope is self-consistent + claim-bounded (compared
	// against the clock, not a second bindings copy: testBindings
	// mints a fresh now per call).
	now := time.Now().UTC()
	if !env.ExpiresAt.After(now) || env.ExpiresAt.After(now.Add(70*time.Minute)) {
		t.Fatalf("expiry out of claim bounds: %v", env.ExpiresAt)
	}
	if env.Budget.Turns != 7 || !env.Budget.WallDeadline.Equal(env.ExpiresAt) {
		t.Fatalf("budget: %+v", env.Budget)
	}
	// Journal records receipt IDs + informing KB digest; input
	// VALUES (slot/contact canaries would live here) never appear.
	raw, _ := json.Marshal(r.Journal())
	if strings.Contains(string(raw), "2030-02-03") || strings.Contains(string(raw), "ct_9") {
		t.Fatalf("journal leaks input values: %s", raw)
	}
	jr := r.Journal()
	if len(jr) != 1 || jr[0].EffectID != "ef_1" || jr[0].ReceiptID != "rc_1" || jr[0].KBDigest == "" {
		t.Fatalf("journal: %+v", jr)
	}
}

func TestProposeReceipts(t *testing.T) {
	r, _, wr := testRunner(t)
	wr.out = []byte(`{"receipt_id":"rc_e","state":"needs_owner"}`)
	res, err := exec(t, r, v1.ToolEscalate, map[string]any{"reason": "human needed"})
	if err != nil || res.Receipt.ReceiptID != "rc_e" || res.Receipt.State != "needs_owner" {
		t.Fatalf("escalate: %+v %v", res.Receipt, err)
	}
	wr.out = []byte(`{"message_id":"ms_1","proposal_ref":"pr_1","receipt_id":"rc_r"}`)
	res, err = exec(t, r, v1.ToolRespond, map[string]any{"channel": "chat", "body": "hi", "idempotency_key": "ik-2"})
	if err != nil || res.Receipt.MessageID != "ms_1" || res.Receipt.ProposalRef != "pr_1" {
		t.Fatalf("respond: %+v %v", res.Receipt, err)
	}
	// Missing required receipt fields + garbage refuse (fail
	// closed, never assumed success).
	for name, out := range map[string]string{
		"missing effect": `{"receipt_id":"rc"}`,
		"missing rc":     `{"effect_id":"ef"}`,
		"garbage":        `{oops`,
		"empty":          ``,
	} {
		wr.out = []byte(out)
		_, err := exec(t, r, v1.ToolBook, map[string]any{"slot": "s", "contact_ref": "c", "idempotency_key": "k"})
		if !errors.Is(err, ErrMalformedReceipt) {
			t.Fatalf("%s: %v (want ErrMalformedReceipt)", name, err)
		}
	}
}

func TestProposeRefusals(t *testing.T) {
	r, _, wr := testRunner(t)
	// Seam errors pass through (fenced MUST reach the turn loop).
	for name, err := range map[string]error{
		"fenced": ErrFenced, "refused": ErrRefused, "down": ErrUnavailable,
	} {
		wr.err = err
		_, got := exec(t, r, v1.ToolBook, map[string]any{"slot": "s", "contact_ref": "c", "idempotency_key": "k"})
		if !errors.Is(got, err) {
			t.Fatalf("%s: %v", name, got)
		}
	}
	wr.err = nil
	// Claim expiring: refused LOCALLY, writer never touched.
	b := testBindings()
	b.ClaimExpiresAt = time.Now().UTC().Add(2 * time.Second)
	dying, _ := New(Config{Bindings: b, Writer: wr})
	n := len(wr.calls)
	_, err := exec(t, dying, v1.ToolBook, map[string]any{"slot": "s", "contact_ref": "c", "idempotency_key": "k"})
	if !errors.Is(err, ErrClaimExpiring) {
		t.Fatalf("expiring: %v", err)
	}
	if len(wr.calls) != n {
		t.Fatal("expiring claim still sent")
	}
	// Bad proposal inputs refuse before any send.
	bad := map[v1.Tool][]string{
		v1.ToolBook:     {`{"contact_ref":"c","idempotency_key":"k"}`, `{"slot":"s","contact_ref":"c","idempotency_key":"k","x":1}`},
		v1.ToolEscalate: {`{"destination_hint":"h"}`, `{"reason":"r","x":1}`},
		v1.ToolRespond:  {`{"channel":"c","body":"b"}`, `{"channel":"c","body":"b","idempotency_key":"k","x":1}`},
	}
	for tool, raws := range bad {
		for _, raw := range raws {
			_, err := r.Exec(context.Background(), Call{ToolCallID: "tc_1_0", Tool: tool, Input: json.RawMessage(raw)})
			if !errors.Is(err, ErrBadInput) {
				t.Fatalf("%s %s: %v (want ErrBadInput)", tool, raw, err)
			}
		}
	}
	// Negative budget + nil writer.
	_, err = r.Exec(context.Background(), Call{ToolCallID: "tc_1_0", Tool: v1.ToolBook,
		Input: json.RawMessage(`{"slot":"s","contact_ref":"c","idempotency_key":"k"}`), TurnsLeft: -1})
	if !errors.Is(err, ErrBadInput) {
		t.Fatalf("turns: %v", err)
	}
	bare, _ := New(Config{Bindings: testBindings()})
	if _, err := exec(t, bare, v1.ToolBook, map[string]any{"slot": "s", "contact_ref": "c", "idempotency_key": "k"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("nil writer: %v", err)
	}
}

func TestNoEffectAgentSide(t *testing.T) {
	r, rd, wr := testRunner(t)
	wr.out = []byte(`{"effect_id":"ef_9","receipt_id":"rc_9","status":"pending"}`)
	_, err := exec(t, r, v1.ToolBook, map[string]any{"slot": "s", "contact_ref": "c", "idempotency_key": "k"})
	if err != nil {
		t.Fatal(err)
	}
	// A proposal touches EXACTLY the write seam once (reader
	// untouched, no local mutations beyond the in-memory journal).
	if len(wr.calls) != 1 {
		t.Fatalf("submissions: %d", len(wr.calls))
	}
	if len(rd.calls) != 0 {
		t.Fatalf("reader touched: %+v", rd.calls)
	}
	if got := r.Journal()[0].InputLen; got == 0 {
		t.Fatal("journal lost the input shape")
	}
}

func TestExecGuards(t *testing.T) {
	r, _, _ := testRunner(t)
	// Unknown + undeclared tools refuse (no dynamic loading).
	for _, tool := range []v1.Tool{"nuke", "", "Book", "book "} {
		_, err := r.Exec(context.Background(), Call{ToolCallID: "tc_1_0", Tool: tool, Input: json.RawMessage(`{}`)})
		if !errors.Is(err, ErrUnknownTool) {
			t.Fatalf("%q: %v (want ErrUnknownTool)", tool, err)
		}
	}
	// Missing checkpoint identity refuses (tools never mint IDs).
	_, err := r.Exec(context.Background(), Call{Tool: v1.ToolKBLookup, Input: json.RawMessage(`{"query":"x","top_k":1}`)})
	if !errors.Is(err, ErrBadInput) {
		t.Fatalf("no tc: %v", err)
	}
	// Pre-canceled ctx fails before anything runs (the journal
	// gains no entry for a call that never ran).
	n := len(r.Journal())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = r.Exec(ctx, Call{ToolCallID: "tc_1_0", Tool: v1.ToolKBLookup, Input: json.RawMessage(`{"query":"x","top_k":1}`)})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
	if len(r.Journal()) != n {
		t.Fatalf("canceled call journaled: %+v", r.Journal())
	}
}

// TestV1Alignment pins the agent's v1-mirror schemas against the
// REAL v1.DecodeInput in both directions (valid accepted by both,
// every invalid shape rejected by both) — without touching v1.
func TestV1Alignment(t *testing.T) {
	r, _, _ := testRunner(t)
	valid := map[v1.Tool]string{
		v1.ToolKBLookup:          `{"query":"q","top_k":5}`,
		v1.ToolExtractFields:     `{"transcript_ref":"tr1","schema_v":"booking-v1"}`,
		v1.ToolCheckAvailability: `{"resource":"room","window":"2030-01-01T10:00:00Z/2030-01-01T12:00:00Z"}`,
		v1.ToolBook:              `{"slot":"s","contact_ref":"c","idempotency_key":"k"}`,
		v1.ToolEscalate:          `{"reason":"r"}`,
		v1.ToolRespond:           `{"channel":"c","body":"b","idempotency_key":"k"}`,
	}
	invalid := map[v1.Tool][]string{
		v1.ToolKBLookup: {
			`{"top_k":1}`, `{"query":"q","top_k":0}`, `{"query":"q","top_k":6}`,
			`{"query":"q","top_k":1,"x":1}`, `[]`,
		},
		v1.ToolExtractFields: {
			`{"schema_v":"booking-v1"}`, `{"transcript_ref":"t"}`,
			`{"transcript_ref":"t","schema_v":"s","x":1}`,
		},
		v1.ToolCheckAvailability: {
			`{"window":"w"}`, `{"resource":"r"}`,
			`{"resource":"r","window":"w","x":1}`,
		},
		v1.ToolBook: {
			`{"contact_ref":"c","idempotency_key":"k"}`,
			`{"slot":"s","contact_ref":"c"}`,
			`{"slot":"s","contact_ref":"c","idempotency_key":"k","x":1}`,
		},
		v1.ToolEscalate: {
			`{}`, `{"destination_hint":"h"}`, `{"reason":"r","x":1}`,
		},
		v1.ToolRespond: {
			`{"body":"b","idempotency_key":"k"}`,
			`{"channel":"c","body":"b"}`,
			`{"channel":"c","body":"b","idempotency_key":"k","x":1}`,
		},
	}
	agentAccepts := func(tool v1.Tool, raw string) bool {
		var err error
		in := json.RawMessage(raw)
		switch tool {
		case v1.ToolKBLookup:
			_, err = r.kbLookup(in)
		case v1.ToolExtractFields:
			_, err = r.extractFields(in)
		case v1.ToolCheckAvailability:
			// Full production path (fake seam succeeds): valid
			// inputs carry a parseable window; invalid ones die
			// on keys before the window rule is even reached.
			_, err = r.checkAvailability(context.Background(), in)
		default:
			err = checkProposalInput(tool, in)
		}
		return err == nil
	}
	v1Accepts := func(tool v1.Tool, raw string) bool {
		_, err := (&v1.Envelope{Tool: tool, Input: json.RawMessage(raw)}).DecodeInput()
		return err == nil
	}
	for tool, raw := range valid {
		if !agentAccepts(tool, raw) {
			t.Fatalf("%s: agent rejects valid %s", tool, raw)
		}
		if !v1Accepts(tool, raw) {
			t.Fatalf("%s: v1 rejects valid %s", tool, raw)
		}
	}
	for tool, raws := range invalid {
		for _, raw := range raws {
			a, v := agentAccepts(tool, raw), v1Accepts(tool, raw)
			if a != v {
				t.Fatalf("%s %s: agent=%v v1=%v (mirror drift)", tool, raw, a, v)
			}
			if a {
				t.Fatalf("%s %s: both accept invalid input", tool, raw)
			}
		}
	}
}

// TestNoBannedCapabilities pins the card's prohibitions at the
// source: no shell, filesystem, arbitrary HTTP, SQL, MCP, or
// dynamic loading anywhere in production code.
func TestNoBannedCapabilities(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	banned := []string{`"os"`, `"os/exec"`, `"path/filepath"`, `"net/http"`, `"net/url"`,
		`"database/sql"`, `"plugin"`, `"syscall"`, `"mcp`, `exec.`, `sql.`, `http.`}
	found := false
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		found = true
		raw, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range banned {
			if strings.Contains(string(raw), b) {
				t.Fatalf("%s contains %q (banned capability)", e.Name(), b)
			}
		}
	}
	if !found {
		t.Fatal("no production files scanned")
	}
}
