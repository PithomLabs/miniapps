package minirun

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
)

// AtomicDecision is one fenced decide + receipt + audit bundle: every
// input the atomic step needs, as data (no store handles cross the
// boundary — the decider owns its stores).
type AtomicDecision struct {
	Op       Key
	Attempt  int
	Outcome  string
	Evidence string
	// FenceGeneration is the holder's K6 generation, re-verified
	// inside the atomic step (mismatch or decided K6 row → fenced,
	// zero writes).
	FenceGeneration int64
	Actor           string
	AuditDetails    map[string]string
	Audit           AuditRef
}

// AtomicEffectDecider performs fenced decide + receipt + audit as ONE
// atomic step (the closure-1 K6↔K5 binding). PG: a single tx (lock
// K6, lock K5 in fixed K6→K5 order for deadlock-freedom, re-verify
// the generation, conditional decide, receipt, audit, commit).
// Memory: one bundle mutex around the same sequence. Attempt-number
// fencing stays as defense in depth beneath both.
type AtomicEffectDecider interface {
	DecideAtomic(ctx context.Context, d AtomicDecision) error
}

// memoryDecider is the memory AtomicEffectDecider: one mutex
// serializes concurrent bundle decisions (the production race shape
// — concurrent DoEffects). Scope, stated plainly: direct store
// mutation racing a bundle decide on memory is excluded by test
// construction (deterministic interleavings) — production (PG)
// serializes fully via row locks. Memory is test-only; the suite
// never races direct mutation against a decide.
type memoryDecider struct {
	stores *Stores
	mu     sync.Mutex
}

// NewMemoryDecider builds the memory bundle decider over one Stores.
// Assemblies that need it (tests wiring Stores literally) call this;
// MemoryStores wires it automatically.
func NewMemoryDecider(s *Stores) AtomicEffectDecider {
	return &memoryDecider{stores: s}
}

func (d *memoryDecider) DecideAtomic(ctx context.Context, dec AtomicDecision) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	kkey := idempotency.Key{Tenant: dec.Op.Tenant, Namespace: dec.Op.Namespace, Key: dec.Op.Key}
	out, err := d.stores.Idempotency.Lookup(ctx, kkey)
	if err != nil {
		return err
	}
	if out.Completed || out.Failed || out.Generation != dec.FenceGeneration {
		return idempotency.ErrFenced
	}
	if err := d.stores.Journal.Decide(ctx, dec.Op, dec.Attempt, dec.Outcome, dec.Evidence); err != nil {
		return err
	}
	digest := EffectDigest(dec.Op, dec.Attempt, dec.Outcome, dec.Evidence)
	if err := d.stores.Receipts.Append(ctx, receiptKeyFor(dec.Op, dec.Attempt),
		receiptFor(dec.Actor, dec.Outcome, dec.Evidence, digest)); err != nil {
		return fmt.Errorf("receipt: %w", err)
	}
	dec.Audit.Digest = digest
	return emitFull(ctx, d.stores, dec.Op.Tenant, dec.Actor, "effect.decided", "ok", dec.AuditDetails, dec.Audit)
}

// receiptKeyFor derives a receipt key (single construction site).
func receiptKeyFor(op Key, attempt int) ReceiptKey {
	return ReceiptKey{Tenant: op.Tenant, Namespace: op.Namespace, Op: op.Key, Attempt: attempt}
}

// receiptFor builds a decided receipt (single construction site).
func receiptFor(actor, outcome, evidence string, digest string) Receipt {
	return Receipt{Outcome: outcome, Actor: actor, Digest: digest,
		Evidence: map[string]string{"evidence": evidence}, At: time.Now().UTC()}
}
