package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "github.com/PithomLabs/miniapps/distance/core/runtime/v1"
)

func TestFakeHappyPath(t *testing.T) {
	f := NewFake([]ScriptedTurn{{
		Resp: Response{
			Text: "booking room",
			ToolCalls: []ToolCall{{
				Name:       v1.ToolBook,
				Input:      json.RawMessage(`{"slot":"room@2030-01-01T10:00:00Z"}`),
				ProviderID: "call_unstable_1",
			}},
			Usage:      v1.Usage{TokensIn: 10, TokensOut: 5, ModelCalls: 1, ToolCalls: 1},
			StopReason: StopToolUse,
		},
	}}, "fake-test")
	resp, err := f.Complete(context.Background(), Request{Prompt: "book", ModelRef: "m", Tools: []v1.Tool{v1.ToolBook}})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if resp.Text != "booking room" || len(resp.ToolCalls) != 1 || resp.StopReason != StopToolUse {
		t.Fatalf("resp: %+v", resp)
	}
	if resp.ToolCalls[0].Name != v1.ToolBook || resp.Usage.TokensIn != 10 {
		t.Fatalf("resp detail: %+v", resp)
	}
	if got := f.Remaining(); got != 0 {
		t.Fatalf("remaining: %d", got)
	}
	if tot := f.Totals(); tot != [4]int64{10, 5, 1, 1} {
		t.Fatalf("totals: %v", tot)
	}
	jr := f.Journal()
	if len(jr) != 1 || jr[0].PromptLen != 4 || jr[0].TextLen != len("booking room") {
		t.Fatalf("journal: %+v", jr)
	}
	if len(jr[0].Tools) != 1 || jr[0].Tools[0].Name != "book" || len(jr[0].Tools[0].ArgKeys) != 1 || jr[0].Tools[0].ArgKeys[0] != "slot" {
		t.Fatalf("tool shape: %+v", jr[0].Tools)
	}
	if jr[0].ModelRef != "m" || jr[0].StopReason != StopToolUse || jr[0].ErrKind != "" {
		t.Fatalf("journal meta: %+v", jr[0])
	}
}

func TestFakeExhausted(t *testing.T) {
	f := NewFake(nil, "")
	if _, err := f.Complete(context.Background(), Request{Prompt: "hi"}); !errors.Is(err, ErrScriptExhausted) {
		t.Fatalf("err: %v (want ErrScriptExhausted)", err)
	}
	// Exhaustion invents nothing and journals nothing.
	if len(f.Journal()) != 0 {
		t.Fatalf("journal: %+v", f.Journal())
	}
}

func TestFakeFailureScripts(t *testing.T) {
	rl := &RateLimitError{RetryAfter: 250 * time.Millisecond}
	wrapped := fmt.Errorf("provider 503: %w", ErrOutage)
	f := NewFake([]ScriptedTurn{{Err: rl}, {Err: wrapped}, {Err: ErrProviderRefused}}, "")
	ctx := context.Background()
	if _, err := f.Complete(ctx, Request{}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("rl: %v", err)
	} else {
		var as *RateLimitError
		if !errors.As(err, &as) || as.RetryAfter != 250*time.Millisecond {
			t.Fatalf("retry-after lost: %v", err)
		}
	}
	if _, err := f.Complete(ctx, Request{}); !errors.Is(err, ErrOutage) {
		t.Fatalf("outage: %v", err)
	}
	if _, err := f.Complete(ctx, Request{}); !errors.Is(err, ErrProviderRefused) {
		t.Fatalf("refused: %v", err)
	}
	jr := f.Journal()
	if len(jr) != 3 || jr[0].ErrKind != "rate_limited" || jr[1].ErrKind != "outage" || jr[2].ErrKind != "provider_refused" {
		t.Fatalf("err kinds: %+v", jr)
	}
	// Failures consume script and journal, but accrue no usage.
	if tot := f.Totals(); tot != [4]int64{} {
		t.Fatalf("totals: %v", tot)
	}
}

func TestFakeTimeoutAndCancel(t *testing.T) {
	f := NewFake([]ScriptedTurn{{Resp: Response{Text: "slow"}, Latency: 5 * time.Second}}, "")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := f.Complete(ctx, Request{Prompt: "x"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err: %v (want DeadlineExceeded)", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("timeout took %v (fake waited out the latency)", elapsed)
	}
	// A timed-out turn consumed its script entry (the provider was
	// asked; the answer never arrived).
	if got := f.Remaining(); got != 0 {
		t.Fatalf("remaining: %d", got)
	}

	f2 := NewFake([]ScriptedTurn{{Resp: Response{Text: "slow"}, Latency: 5 * time.Second}}, "")
	ctx2, cancel2 := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel2()
	}()
	if _, err := f2.Complete(ctx2, Request{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err: %v (want Canceled)", err)
	}

	// Pre-canceled ctx fails WITHOUT consuming script.
	f3 := NewFake([]ScriptedTurn{{Resp: Response{Text: "hi"}}}, "")
	ctx3, cancel3 := context.WithCancel(context.Background())
	cancel3()
	if _, err := f3.Complete(ctx3, Request{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err: %v", err)
	}
	if got := f3.Remaining(); got != 1 {
		t.Fatalf("pre-canceled consumed script: %d left", got)
	}
}

func TestFakeLatencySuccess(t *testing.T) {
	f := NewFake([]ScriptedTurn{{Resp: Response{Text: "ok", StopReason: StopComplete}, Latency: 10 * time.Millisecond}}, "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := f.Complete(ctx, Request{})
	if err != nil || resp.Text != "ok" {
		t.Fatalf("resp: %+v %v", resp, err)
	}
}

// TestJournalHoldsNoContent is the anti-secret core: prompts,
// response text, and input VALUES (canaries) must never appear in
// the journal, while shapes (lengths, names, arg keys) do.
func TestJournalHoldsNoContent(t *testing.T) {
	const promptCanary = "CANARY-PROMPT-alice-secret-hobby"
	const textCanary = "CANARY-TEXT-bob-secret-plan"
	const valueCanary = "CANARY-VALUE-carol-secret-contact"
	f := NewFake([]ScriptedTurn{{
		Resp: Response{
			Text: textCanary,
			ToolCalls: []ToolCall{{
				Name:  v1.ToolBook,
				Input: json.RawMessage(`{"slot":"` + valueCanary + `@2030-01-01T10:00:00Z","contact_ref":"ct"}`),
			}},
			StopReason: StopToolUse,
		},
	}}, "")
	if _, err := f.Complete(context.Background(), Request{Prompt: promptCanary}); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(f.Journal())
	if err != nil {
		t.Fatal(err)
	}
	for name, canary := range map[string]string{
		"prompt": promptCanary, "text": textCanary, "value": valueCanary,
	} {
		if strings.Contains(string(raw), canary) {
			t.Fatalf("journal leaks %s canary: %s", name, raw)
		}
	}
	// ...but shapes survived: lengths, tool name, arg KEYS (schema).
	var jr []JournalEntry
	if err := json.Unmarshal(raw, &jr); err != nil {
		t.Fatal(err)
	}
	if jr[0].PromptLen != len(promptCanary) || jr[0].TextLen != len(textCanary) {
		t.Fatalf("lengths lost: %+v", jr[0])
	}
	if len(jr[0].Tools) != 1 || len(jr[0].Tools[0].ArgKeys) != 2 {
		t.Fatalf("arg keys lost: %+v", jr[0].Tools)
	}
}

func TestConnectorRefuses(t *testing.T) {
	c := NewConnector("fly-connector-live", "m", Verification{})
	_, err := c.Complete(context.Background(), Request{Prompt: "hi"})
	if !errors.Is(err, ErrConnectorLiveRefused) {
		t.Fatalf("err: %v (want ErrConnectorLiveRefused)", err)
	}
	var ref *ConnectorRefusal
	if !errors.As(err, &ref) || len(ref.Missing) != 5 || ref.Transport {
		t.Fatalf("refusal: %+v", ref)
	}
	// Even a fully marked record has no transport in P5: still a
	// typed refusal, instantly (no dial is attempted — there is no
	// dial path).
	full := NewConnector("fly-connector-live", "m",
		Verification{Identity: true, Type: true, Permissions: true, Scope: true, ToolCalling: true})
	start := time.Now()
	_, err = full.Complete(context.Background(), Request{Prompt: "hi"})
	if !errors.Is(err, ErrConnectorLiveRefused) {
		t.Fatalf("verified err: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("refusal took %v (must return before any I/O)", elapsed)
	}
}

// TestConnectorHasNoCredentialField pins the stub structurally
// keyless: exactly the three metadata fields, nothing to smuggle a
// token into.
func TestConnectorHasNoCredentialField(t *testing.T) {
	rt := reflect.TypeOf(Connector{})
	var names []string
	for i := range rt.NumField() {
		names = append(names, rt.Field(i).Name)
	}
	want := []string{"Endpoint", "ModelRef", "Verified"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("connector fields: %v (want %v)", names, want)
	}
}

// TestConnectorImportsNoNet pins the no-dial invariant at the
// source: the stub file must not import any net package (a real
// transport is a future dependency-policy decision, not an edit).
func TestConnectorImportsNoNet(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("connector.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{`"net"`, `"net/http"`, `"net/url"`, "http.", "url.URL"} {
		if strings.Contains(string(raw), banned) {
			t.Fatalf("connector.go contains %q (stub must not dial)", banned)
		}
	}
}

func TestParseScriptJSON(t *testing.T) {
	raw := []byte(`[
 {"text":"hi","stop":"complete","tokens_in":3,"tokens_out":1},
 {"text":"b","stop":"tool_use","calls":[{"name":"book","input":{"slot":"s"}}],"err":"rate_limited","retry_after":"250ms","latency_ms":5}
]`)
	turns, err := ParseScriptJSON(raw)
	if err != nil || len(turns) != 2 {
		t.Fatalf("parse: %+v %v", turns, err)
	}
	if turns[0].Resp.Text != "hi" || turns[0].Resp.Usage.TokensIn != 3 {
		t.Fatalf("turn0: %+v", turns[0])
	}
	if len(turns[1].Resp.ToolCalls) != 1 || turns[1].Latency != 5*time.Millisecond {
		t.Fatalf("turn1: %+v", turns[1])
	}
	var rl *RateLimitError
	if !errors.As(turns[1].Err, &rl) || rl.RetryAfter != 250*time.Millisecond {
		t.Fatalf("rate: %v", turns[1].Err)
	}
	for name, bad := range map[string]string{
		"garbage":   `{oops`,
		"not array": `{"text":"x"}`,
		"bad wait":  `[{"err":"rate_limited","retry_after":"soon"}]`,
		"bad err":   `[{"err":"meltdown"}]`,
	} {
		if _, err := ParseScriptJSON([]byte(bad)); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
}

func TestFakeConcurrent(t *testing.T) {
	const n = 16
	script := make([]ScriptedTurn, n)
	for i := range script {
		script[i] = ScriptedTurn{Resp: Response{
			Text: "t", StopReason: StopComplete,
			Usage: v1.Usage{TokensIn: 1, TokensOut: 1, ModelCalls: 1},
		}}
	}
	f := NewFake(script, "")
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = f.Complete(context.Background(), Request{Prompt: "p"})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	if got := len(f.Journal()); got != n {
		t.Fatalf("journal: %d (want %d)", got, n)
	}
	if tot := f.Totals(); tot != [4]int64{n, n, n, 0} {
		t.Fatalf("totals: %v", tot)
	}
}
