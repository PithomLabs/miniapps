package model

import (
	"errors"
	"sync"
)

// Stop reasons mirror the A-11 run-report vocabulary (subset the
// fake can produce; exhaustion/loop outcomes are scripted, never
// model-generated).
const (
	StopComplete        = "complete"
	StopBudgetExhausted = "budget_exhausted"
	StopLoopGuard       = "loop_guard"
	StopExpired         = "expired"
)

// Usage accounts one turn's consumption (A-11 run report shape).
type Usage struct {
	TokensIn  int
	TokensOut int
	ToolCalls int
}

// Turn is one scripted model output: text plus tool calls plus the
// usage it claims. Tool calls carry names + JSON-marshalable args
// (kept opaque here; schema validation is the caller's job).
type Turn struct {
	Text      string
	ToolCalls []ToolCall
	Usage     Usage
	Stop      string // "" = continue; else a Stop* reason
}

// ToolCall is one proposed tool invocation.
type ToolCall struct {
	Name string
	Args map[string]string
}

var ErrScriptExhausted = errors.New("model fake: turn script exhausted")

// Fake serves scripted turns and accumulates usage. Zero network.
// Safe for concurrent use; the journal preserves call order.
type Fake struct {
	mu sync.Mutex
	// Script feeds Complete in order.
	Script []Turn
	// Journal records every served turn (in order).
	Journal []Turn
	// Total accumulates Usage across served turns.
	Total Usage
	// ModelID identifies the fake in reports.
	ModelID string
}

// Complete serves the next scripted turn for the given prompt. The
// prompt is recorded nowhere (prompts may carry secrets in live
// use; the fake journals shapes, never content).
func (f *Fake) Complete(prompt string) (Turn, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = prompt
	if len(f.Script) == 0 {
		return Turn{}, ErrScriptExhausted
	}
	t := f.Script[0]
	f.Script = f.Script[1:]
	f.Journal = append(f.Journal, t)
	// Total trusts the script's Usage verbatim (claimed metering, like
	// a provider bill); callers cross-check against Journal contents.
	f.Total.TokensIn += t.Usage.TokensIn
	f.Total.TokensOut += t.Usage.TokensOut
	f.Total.ToolCalls += t.Usage.ToolCalls
	return t, nil
}

// Report returns the A-11-style run report over served turns.
func (f *Fake) Report() (usage Usage, turns int, stop string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if n := len(f.Journal); n > 0 {
		stop = f.Journal[n-1].Stop
	}
	return f.Total, len(f.Journal), stop
}
