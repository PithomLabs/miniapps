package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	v1 "github.com/PithomLabs/miniapps/distance/core/runtime/v1"
)

// ErrScriptExhausted: the fake ran out of scripted turns (a test
// bug or a loop-guard proof, never a silent default: the fake
// invents nothing).
var ErrScriptExhausted = errors.New("model fake: turn script exhausted")

// ScriptedTurn is one scripted fake output: EITHER a Response OR a
// failure, optionally after a simulated latency. Latency exercises
// REAL timeout/cancel paths (the fake waits on a timer-or-cancel
// select, so a short ctx deadline fails exactly like a hung
// provider). Zero value = empty Complete response (useless;
// scripts should always set Resp or Err).
type ScriptedTurn struct {
	// Resp is served on success (nil ToolCalls + StopComplete =
	// final text; StopToolUse + calls = act-and-continue).
	Resp Response
	// Err, when non-nil, is returned INSTEAD of Resp (use the
	// typed sentinels: ErrRateLimited/ErrOutage/ErrProviderRefused,
	// or a *RateLimitError for retry-after coverage).
	Err error
	// Latency delays the turn (timer-or-cancel: ctx deadline wins).
	Latency time.Duration
}

// JournalEntry records one served call as SHAPES ONLY: byte
// lengths, tool names, sorted top-level input arg keys, claimed
// usage, stop reason, error kind. Prompt text, response text, and
// input VALUES never appear here (prompts may carry user content
// and secrets in live use; journals land in logs and evidence).
type JournalEntry struct {
	PromptLen  int
	TextLen    int
	Tools      []ToolShape
	Usage      [4]int64 // tokens_in, tokens_out, model_calls, tool_calls
	StopReason string
	ErrKind    string // "" on success; sentinel base otherwise
	ModelRef   string
}

// ToolShape is one proposed call, content-free.
type ToolShape struct {
	Name     string
	InputLen int
	ArgKeys  []string // sorted top-level JSON keys (schema, not values)
}

// Fake serves scripted turns with zero network. Safe for
// concurrent use; the journal preserves call order.
type Fake struct {
	mu      sync.Mutex
	script  []ScriptedTurn
	journal []JournalEntry
	total   [4]int64
	modelID string
}

// NewFake builds a fake over a script (the script slice is copied;
// ModelID defaults to "fake-scripted").
func NewFake(script []ScriptedTurn, modelID string) *Fake {
	if modelID == "" {
		modelID = "fake-scripted"
	}
	return &Fake{script: append([]ScriptedTurn(nil), script...), modelID: modelID}
}

var _ Provider = (*Fake)(nil)

// Complete implements Provider: ctx is honored (checked before
// serving AND during latency), prompts are consumed but recorded
// nowhere, and the journal keeps shapes only.
func (f *Fake) Complete(ctx context.Context, req Request) (Response, error) {
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	f.mu.Lock()
	if len(f.script) == 0 {
		f.mu.Unlock()
		return Response{}, ErrScriptExhausted
	}
	turn := f.script[0]
	f.script = f.script[1:]
	f.mu.Unlock()
	if turn.Latency > 0 {
		t := time.NewTimer(turn.Latency)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return Response{}, ctx.Err()
		case <-t.C:
		}
	}
	entry := JournalEntry{
		PromptLen:  len(req.Prompt),
		ModelRef:   req.ModelRef,
		Usage:      [4]int64{},
		StopReason: turn.Resp.StopReason,
	}
	if turn.Err != nil {
		entry.ErrKind = errKind(turn.Err)
		f.mu.Lock()
		f.journal = append(f.journal, entry)
		f.mu.Unlock()
		return Response{}, turn.Err
	}
	entry.TextLen = len(turn.Resp.Text)
	for _, c := range turn.Resp.ToolCalls {
		entry.Tools = append(entry.Tools, shapeCall(c))
	}
	u := turn.Resp.Usage
	entry.Usage = [4]int64{u.TokensIn, u.TokensOut, int64(u.ModelCalls), int64(u.ToolCalls)}
	f.mu.Lock()
	f.journal = append(f.journal, entry)
	f.total[0] += u.TokensIn
	f.total[1] += u.TokensOut
	f.total[2] += int64(u.ModelCalls)
	f.total[3] += int64(u.ToolCalls)
	f.mu.Unlock()
	return turn.Resp, nil
}

// Journal snapshots the shape-only call log (in call order).
func (f *Fake) Journal() []JournalEntry {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]JournalEntry(nil), f.journal...)
}

// Totals accumulates claimed usage across served turns
// (tokens_in, tokens_out, model_calls, tool_calls).
func (f *Fake) Totals() [4]int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.total
}

// Remaining reports the unserved script length (loop-guard proofs).
func (f *Fake) Remaining() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.script)
}

func shapeCall(c ToolCall) ToolShape {
	s := ToolShape{Name: string(c.Name), InputLen: len(c.Input)}
	if len(c.Input) > 0 {
		var m map[string]any
		if err := json.Unmarshal(c.Input, &m); err == nil {
			for k := range m {
				s.ArgKeys = append(s.ArgKeys, k)
			}
			sort.Strings(s.ArgKeys)
		}
	}
	return s
}

// ScriptTurn is the JSON model-script schema (dev scripts, eval
// corpus, kill drills): scripted model outputs. Err is one of "",
// "rate_limited" (needs retry_after), "outage", "refused".
type ScriptTurn struct {
	Text  string `json:"text"`
	Calls []struct {
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
	} `json:"calls"`
	TokensIn   int64  `json:"tokens_in"`
	TokensOut  int64  `json:"tokens_out"`
	Stop       string `json:"stop"`
	Err        string `json:"err"`
	RetryAfter string `json:"retry_after"`
	LatencyMs  int64  `json:"latency_ms"`
}

// ParseScriptJSON decodes a model script into scripted turns
// (shared by the entrypoint --model-script flag and the D-P5-07
// eval corpus — one schema, no copies).
func ParseScriptJSON(raw []byte) ([]ScriptedTurn, error) {
	var script []ScriptTurn
	if err := json.Unmarshal(raw, &script); err != nil {
		return nil, err
	}
	turns := make([]ScriptedTurn, 0, len(script))
	for i, st := range script {
		t := ScriptedTurn{
			Resp: Response{
				Text: st.Text, StopReason: st.Stop,
				Usage: v1.Usage{TokensIn: st.TokensIn, TokensOut: st.TokensOut, ModelCalls: 1},
			},
			Latency: time.Duration(st.LatencyMs) * time.Millisecond,
		}
		for _, c := range st.Calls {
			t.Resp.ToolCalls = append(t.Resp.ToolCalls, ToolCall{
				Name: v1.Tool(c.Name), Input: c.Input, ProviderID: fmt.Sprintf("script_%d", i),
			})
		}
		t.Resp.Usage.ToolCalls = len(t.Resp.ToolCalls)
		switch st.Err {
		case "":
		case "rate_limited":
			d, err := time.ParseDuration(st.RetryAfter)
			if err != nil {
				return nil, fmt.Errorf("turn %d retry_after: %w", i, err)
			}
			t.Err = &RateLimitError{RetryAfter: d}
		case "outage":
			t.Err = ErrOutage
		case "refused":
			t.Err = ErrProviderRefused
		default:
			return nil, fmt.Errorf("turn %d err: unknown %q", i, st.Err)
		}
		turns = append(turns, t)
	}
	return turns, nil
}

// errKind reduces a failure to its sentinel base for journaling
// (wrapping preserved for errors.Is; the journal keeps the kind).
func errKind(err error) string {
	switch {
	case errors.Is(err, ErrRateLimited):
		return "rate_limited"
	case errors.Is(err, ErrOutage):
		return "outage"
	case errors.Is(err, ErrProviderRefused):
		return "provider_refused"
	case errors.Is(err, ErrScriptExhausted):
		return "script_exhausted"
	case errors.Is(err, ErrConnectorLiveRefused):
		return "connector_refused"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return "unknown"
	}
}
