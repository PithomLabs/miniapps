package reconcile

import (
	"context"
	"fmt"
	"sync"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
)

// FakeProvider is the deterministic test double: scripted transcripts
// per operation key plus a call journal. Zero network, safe for
// concurrent use. Each scripted entry declares the provider's
// key-support posture for that key.
type FakeProvider struct {
	mu sync.Mutex
	// Caps declares key support for all queries.
	Caps idempotency.IdempotencyKeys
	// Scripts maps operation key -> queued transcripts (FIFO).
	Scripts map[string][]Transcript
	// Journal records queried keys in order.
	Journal []string
}

// Name implements Provider.
func (f *FakeProvider) Name() string { return "fake" }

// Capabilities implements Provider.
func (f *FakeProvider) Capabilities() idempotency.IdempotencyKeys {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Caps
}

// Query implements Provider: pops the next scripted transcript for
// the key, or errors when no script remains (tests must script every
// query they trigger — silent defaults would hide missing coverage).
func (f *FakeProvider) Query(_ context.Context, q Query) (Transcript, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Journal = append(f.Journal, q.Key)
	script := f.Scripts[q.Key]
	if len(script) == 0 {
		return Transcript{}, fmt.Errorf("reconcile test: no scripted transcript for key %q", q.Key)
	}
	out := script[0]
	f.Scripts[q.Key] = script[1:]
	return out, nil
}

// JournalSnapshot copies the journal under lock.
func (f *FakeProvider) JournalSnapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.Journal...)
}
