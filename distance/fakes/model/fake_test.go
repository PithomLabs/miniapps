package model

import (
	"errors"
	"sync"
	"testing"
)

func TestScriptServesInOrderWithUsage(t *testing.T) {
	f := &Fake{ModelID: "fake-test-1", Script: []Turn{
		{Text: "hi", ToolCalls: []ToolCall{{Name: "kb_lookup", Args: map[string]string{"query": "x"}}}, Usage: Usage{TokensIn: 10, TokensOut: 5, ToolCalls: 1}},
		{Text: "done", Usage: Usage{TokensIn: 3, TokensOut: 7}, Stop: StopComplete},
	}}
	t1, err := f.Complete("prompt one")
	if err != nil || t1.Text != "hi" || len(t1.ToolCalls) != 1 {
		t.Fatalf("turn 1: %+v %v", t1, err)
	}
	t2, err := f.Complete("prompt two")
	if err != nil || t2.Stop != StopComplete {
		t.Fatalf("turn 2: %+v %v", t2, err)
	}
	if _, err := f.Complete("prompt three"); !errors.Is(err, ErrScriptExhausted) {
		t.Fatalf("want exhausted, got %v", err)
	}
	u, n, stop := f.Report()
	if n != 2 || stop != StopComplete {
		t.Fatalf("report: n=%d stop=%q", n, stop)
	}
	if u.TokensIn != 13 || u.TokensOut != 12 || u.ToolCalls != 1 {
		t.Fatalf("usage wrong: %+v", u)
	}
}

func TestPromptContentNeverJournaled(t *testing.T) {
	f := &Fake{Script: []Turn{{Text: "x"}}}
	if _, err := f.Complete("SECRET-PROMPT-CONTENT"); err != nil {
		t.Fatal(err)
	}
	for _, j := range f.Journal {
		if j.Text == "SECRET-PROMPT-CONTENT" {
			t.Fatalf("prompt content journaled: %+v", j)
		}
	}
}

func TestConcurrentCompleteIsOrdered(t *testing.T) {
	f := &Fake{}
	for i := 0; i < 50; i++ {
		f.Script = append(f.Script, Turn{Usage: Usage{TokensIn: 1}})
	}
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				if _, err := f.Complete("p"); err != nil {
					t.Errorf("complete: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
	u, n, _ := f.Report()
	if n != 50 || u.TokensIn != 50 {
		t.Fatalf("n=%d tokens=%d", n, u.TokensIn)
	}
}
