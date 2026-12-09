package kerneltest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/journal"
	"github.com/PithomLabs/miniapp-studio/kernel/receipts"
	"github.com/PithomLabs/miniapp-studio/kernel/retry"
)

// CheckJournal pins K5 over any Store: the full lifecycle, every
// illegal transition, fencing under races, UNKNOWN quarantine with
// reconciler resolution, retry-after-no-effect, immutable attempts,
// and version monotonicity.
func CheckJournal(t *testing.T, name string, newStore func() journal.Store) {
	t.Helper()
	ctx := context.Background()
	st := newStore()
	key := func(s string) journal.Key {
		return journal.Key{Tenant: "t-" + name, Namespace: "ns", Key: s}
	}

	// Open is idempotent; ghost lookups report ErrNoEffect.
	eff, err := st.Open(ctx, key("op-1"))
	if err != nil || eff.State != journal.StatePending || eff.Version != 1 {
		t.Fatalf("%s: open = %+v, %v", name, eff, err)
	}
	eff2, err := st.Open(ctx, key("op-1"))
	if err != nil || eff2.State != journal.StatePending || eff2.Version != 1 {
		t.Fatalf("%s: reopen = %+v, %v", name, eff2, err)
	}
	if _, err := st.Lookup(ctx, key("ghost")); !errors.Is(err, journal.ErrNoEffect) {
		t.Fatalf("%s: ghost lookup = %v", name, err)
	}
	// Begin twice: second loses closed (no second attempt).
	a1, err := st.BeginAttempt(ctx, key("op-1"))
	if err != nil || a1.Number != 1 {
		t.Fatalf("%s: begin = %+v, %v", name, a1, err)
	}
	var badTx *journal.ErrBadTransition
	if _, err := st.BeginAttempt(ctx, key("op-1")); !errors.As(err, &badTx) {
		t.Fatalf("%s: double begin = %v", name, err)
	}
	// Decide with a non-terminal outcome is refused, state unchanged.
	if err := st.Decide(ctx, key("op-1"), 1, journal.StatePending, "x"); err == nil {
		t.Fatalf("%s: non-terminal decide accepted", name)
	}
	// L5: reasonless decisions are refused (matches Retry/Resolve —
	// UNKNOWN without a reason is H10's hole), state unchanged.
	for _, ev := range []string{"", "   "} {
		if err := st.Decide(ctx, key("op-1"), 1, journal.StateUnknown, ev); err == nil {
			t.Fatalf("%s: empty-evidence decide accepted", name)
		}
	}
	still, err := st.Lookup(ctx, key("op-1"))
	if err != nil || still.State != journal.StateAttempting {
		t.Fatalf("%s: refused decide moved op: %+v %v", name, still, err)
	}
	// Happy path: CONFIRMED with evidence; version advanced.
	if err := st.Decide(ctx, key("op-1"), 1, journal.StateConfirmed, "provider:ok"); err != nil {
		t.Fatalf("%s: decide: %v", name, err)
	}
	got, err := st.Lookup(ctx, key("op-1"))
	if err != nil || got.State != journal.StateConfirmed || got.Attempts != 1 || got.Version < 3 {
		t.Fatalf("%s: confirmed = %+v, %v", name, got, err)
	}
	atts, err := st.Attempts(ctx, key("op-1"))
	if err != nil || len(atts) != 1 || atts[0].State != journal.StateConfirmed ||
		atts[0].CloseEvidence != "provider:ok" {
		t.Fatalf("%s: attempts = %+v, %v", name, atts, err)
	}
	// Terminal CONFIRMED: everything further refused.
	for op, fn := range map[string]func() error{
		"begin":   func() error { _, err := st.BeginAttempt(ctx, key("op-1")); return err },
		"decide":  func() error { return st.Decide(ctx, key("op-1"), 1, journal.StateFailed, "x") },
		"retry":   func() error { _, err := st.Retry(ctx, key("op-1"), "x"); return err },
		"resolve": func() error { return st.Resolve(ctx, key("op-1"), journal.StateFailed, "x") },
	} {
		if err := fn(); err == nil {
			t.Fatalf("%s: %s on CONFIRMED accepted", name, op)
		}
	}
	// FAILED → Retry (with evidence) → ATTEMPTING → CONFIRMED.
	if _, err := st.Open(ctx, key("op-2")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.BeginAttempt(ctx, key("op-2")); err != nil {
		t.Fatal(err)
	}
	if err := st.Decide(ctx, key("op-2"), 1, journal.StateFailed, "timeout"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Retry(ctx, key("op-2"), ""); err == nil {
		t.Fatalf("%s: evidenceless retry accepted", name)
	}
	// M3 whitespace pin: whitespace-only is evidenceless on BOTH
	// stores (TrimSpace-everywhere — pg used to accept it).
	if _, err := st.Retry(ctx, key("op-2"), "   "); err == nil {
		t.Fatalf("%s: whitespace retry accepted", name)
	}
	a2, err := st.Retry(ctx, key("op-2"), "describe: no charge exists")
	if err != nil || a2.Number != 2 {
		t.Fatalf("%s: retry = %+v, %v", name, a2, err)
	}
	// Stale fencing number refused even though the state is right.
	if err := st.Decide(ctx, key("op-2"), 1, journal.StateConfirmed, "x"); !errors.Is(err, journal.ErrFenced) {
		t.Fatalf("%s: stale decide = %v", name, err)
	}
	if err := st.Decide(ctx, key("op-2"), 2, journal.StateConfirmed, "ok"); err != nil {
		t.Fatalf("%s: decide-2: %v", name, err)
	}
	// UNKNOWN quarantine: frozen until Resolve with evidence.
	if _, err := st.Open(ctx, key("op-3")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.BeginAttempt(ctx, key("op-3")); err != nil {
		t.Fatal(err)
	}
	if err := st.Decide(ctx, key("op-3"), 1, journal.StateUnknown, "timeout-after-send"); err != nil {
		t.Fatal(err)
	}
	for op, fn := range map[string]func() error{
		"begin": func() error { _, err := st.BeginAttempt(ctx, key("op-3")); return err },
		"retry": func() error { _, err := st.Retry(ctx, key("op-3"), "x"); return err },
	} {
		if err := fn(); err == nil {
			t.Fatalf("%s: %s on UNKNOWN accepted (quarantine broken)", name, op)
		}
	}
	if err := st.Resolve(ctx, key("op-3"), journal.StateConfirmed, ""); err == nil {
		t.Fatalf("%s: evidenceless resolve accepted", name)
	}
	if err := st.Resolve(ctx, key("op-3"), journal.StateConfirmed, " \t "); err == nil {
		t.Fatalf("%s: whitespace resolve accepted", name)
	}
	if err := st.Resolve(ctx, key("op-3"), journal.StateUnknown, "x"); err == nil {
		t.Fatalf("%s: resolve-to-UNKNOWN accepted", name)
	}
	if err := st.Resolve(ctx, key("op-3"), journal.StateConfirmed, "describe: charge present"); err != nil {
		t.Fatalf("%s: resolve: %v", name, err)
	}
	got3, _ := st.Lookup(ctx, key("op-3"))
	if got3.State != journal.StateConfirmed {
		t.Fatalf("%s: resolved = %+v", name, got3)
	}
	// Resolve-evidence round-trips identically (quarantine
	// accountability survives); unresolved effects carry none.
	if got3.ResolvedEvidence != "describe: charge present" {
		t.Fatalf("%s: resolved evidence = %q", name, got3.ResolvedEvidence)
	}
	reopened, _ := st.Open(ctx, key("op-3"))
	if reopened.ResolvedEvidence != "describe: charge present" {
		t.Fatalf("%s: reopened evidence = %q", name, reopened.ResolvedEvidence)
	}
	if got.ResolvedEvidence != "" {
		t.Fatalf("%s: unresolved evidence = %q", name, got.ResolvedEvidence)
	}
	// Concurrent BeginAttempt race: exactly one winner, one attempt.
	rk := key("race-begin")
	if _, err := st.Open(ctx, rk); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wins := make([]bool, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := st.BeginAttempt(ctx, rk)
			wins[i] = err == nil
		}(i)
	}
	wg.Wait()
	n := 0
	for _, w := range wins {
		if w {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%s: %d begin winners, want 1", name, n)
	}
	// Concurrent Decide race: exactly one decision lands.
	dk := key("race-decide")
	if _, err := st.Open(ctx, dk); err != nil {
		t.Fatal(err)
	}
	if _, err := st.BeginAttempt(ctx, dk); err != nil {
		t.Fatal(err)
	}
	dwins := make([]bool, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			dwins[i] = st.Decide(ctx, dk, 1, journal.StateConfirmed, "r") == nil
		}(i)
	}
	wg.Wait()
	n = 0
	for _, w := range dwins {
		if w {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%s: %d decide winners, want 1", name, n)
	}
	// M3 alias pin: mutating a returned Attempts slice corrupts
	// nothing (both stores copy out).
	alc, _ := st.Attempts(ctx, key("op-1"))
	alc[0].CloseEvidence = "MUTATED"
	alc2, _ := st.Attempts(ctx, key("op-1"))
	if alc2[0].CloseEvidence != "provider:ok" {
		t.Fatalf("%s: returned Attempts aliases the store: %q", name, alc2[0].CloseEvidence)
	}
	// M3 empty pin: a known op with zero attempts reads back
	// non-nil empty on both stores (never nil-vs-empty branching).
	ek := key("op-empty")
	if _, err := st.Open(ctx, ek); err != nil {
		t.Fatal(err)
	}
	empty, err := st.Attempts(ctx, ek)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("%s: empty attempts = %+v %v (want non-nil empty)", name, empty, err)
	}
}

// CheckRetry pins K7: exact deterministic delay sequences, Runner
// success/retry/exhaustion/deadline/cancel semantics, typed classes,
// Retry-After handling, cap refusal, seeded jitter, and policy
// validation. All time is injected (fake clock + recorder) — no
// wall-clock dependence except the production Sleep smoke check.
func CheckRetry(t *testing.T) {
	t.Helper()
	p := retry.Policy{MaxAttempts: 4, InitialBackoff: 100 * time.Millisecond, Multiplier: 2, MaxBackoff: 250 * time.Millisecond}
	if got := p.Delays(); len(got) != 3 || got[0] != 100*time.Millisecond ||
		got[1] != 200*time.Millisecond || got[2] != 250*time.Millisecond {
		t.Fatalf("delays = %v", got)
	}
	flat := retry.Policy{MaxAttempts: 3, InitialBackoff: 50 * time.Millisecond, Multiplier: 1}
	if got := flat.Delays(); len(got) != 2 || got[0] != 50*time.Millisecond || got[1] != 50*time.Millisecond {
		t.Fatalf("flat delays = %v", got)
	}
	if flat.Delay(1) != 0 {
		t.Fatalf("Delay(1) = %v", flat.Delay(1))
	}
	for _, bad := range []retry.Policy{
		{}, {MaxAttempts: 0}, {MaxAttempts: 2, Multiplier: 0.5},
		{MaxAttempts: 2, Multiplier: 1, InitialBackoff: -1},
		{MaxAttempts: 2, Multiplier: 1, JitterFraction: 0.5},
		{MaxAttempts: 2, Multiplier: 1, JitterFraction: 1.5, Rand: func() float64 { return 0 }},
		{MaxAttempts: 2, Multiplier: 1, JitterFraction: -0.1, Rand: func() float64 { return 0 }},
	} {
		if err := bad.Validate(); err == nil {
			t.Fatalf("policy %+v accepted", bad)
		}
	}
	now := time.Now()
	clock := func() time.Time { return now }
	var slept []time.Duration
	recorder := func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		return nil
	}
	ctx := context.Background()
	terminalOK := func(int) (retry.Class, time.Duration, error) { return retry.Terminal, 0, nil }
	// Success first try: no sleeps.
	n, err := retry.Runner(ctx, p, clock, recorder, terminalOK)
	if err != nil || n != 1 || len(slept) != 0 {
		t.Fatalf("first-try = %d, %v, sleeps %v", n, err, slept)
	}
	// Fail twice, then succeed: two recorded waits, exact prefix.
	calls := 0
	slept = nil
	n, err = retry.Runner(ctx, p, clock, recorder, func(int) (retry.Class, time.Duration, error) {
		calls++
		if calls < 3 {
			return retry.Retryable, 0, fmt.Errorf("flaky")
		}
		return retry.Terminal, 0, nil
	})
	if err != nil || n != 3 || len(slept) != 2 || slept[0] != 100*time.Millisecond || slept[1] != 200*time.Millisecond {
		t.Fatalf("retry-then-win = %d, %v, %v", n, err, slept)
	}
	// Exhaustion on an UNCAPPED policy: MaxAttempts executions, then
	// error. (A capped policy stops early instead — pinned below.)
	uncapped := retry.Policy{MaxAttempts: 4, InitialBackoff: 100 * time.Millisecond, Multiplier: 2}
	slept = nil
	n, err = retry.Runner(ctx, uncapped, clock, recorder, func(int) (retry.Class, time.Duration, error) {
		return retry.Retryable, 0, fmt.Errorf("down")
	})
	if err == nil || n != 4 || len(slept) != 3 {
		t.Fatalf("exhaust = %d, %v, %v", n, err, slept)
	}
	// Retry-without-error is a caller bug: loud failure.
	retryNoErr := func(int) (retry.Class, time.Duration, error) { return retry.Retryable, 0, nil }
	if _, err := retry.Runner(ctx, p, clock, recorder, retryNoErr); err == nil {
		t.Fatal("retry-without-error accepted")
	}
	// Cap refusal: policy wait 400ms before attempt 4 exceeds the
	// 250ms cap — typed stop, no early retry, no over-sleep.
	slept = nil
	n, err = retry.Runner(ctx, p, clock, recorder, func(int) (retry.Class, time.Duration, error) {
		return retry.Retryable, 0, fmt.Errorf("down")
	})
	var capErr *retry.ErrRetryAfterExceedsCap
	if !errors.As(err, &capErr) || n != 3 || len(slept) != 2 {
		t.Fatalf("cap refusal = %d, %v, sleeps %v", n, err, slept)
	}
	if capErr.Delay != 400*time.Millisecond || capErr.Cap != 250*time.Millisecond || capErr.Attempt != 4 {
		t.Fatalf("cap error = %+v", capErr)
	}
	// Retry-After honored: server minimum overrides the shorter
	// policy wait, uncapped policies honor it fully.
	slept = nil
	n, err = retry.Runner(ctx, uncapped, clock, recorder, func(a int) (retry.Class, time.Duration, error) {
		if a == 1 {
			return retry.Retryable, 5 * time.Second, fmt.Errorf("slow down")
		}
		return retry.Terminal, 0, nil
	})
	if err != nil || n != 2 || len(slept) != 1 || slept[0] != 5*time.Second {
		t.Fatalf("retry-after = %d, %v, sleeps %v", n, err, slept)
	}
	// Retry-After above the cap also refuses (never retries early
	// in violation of the server minimum).
	n, err = retry.Runner(ctx, p, clock, recorder, func(a int) (retry.Class, time.Duration, error) {
		if a == 1 {
			return retry.Retryable, time.Hour, fmt.Errorf("slow down")
		}
		return retry.Terminal, 0, nil
	})
	if !errors.As(err, &capErr) || n != 1 {
		t.Fatalf("retry-after-over-cap = %d, %v", n, err)
	}
	// Ambiguous is never retried: typed error after one execution.
	ambigCalls := 0
	n, err = retry.Runner(ctx, uncapped, clock, recorder, func(int) (retry.Class, time.Duration, error) {
		ambigCalls++
		return retry.Ambiguous, 0, fmt.Errorf("timeout after send")
	})
	var ambErr *retry.AmbiguousError
	if !errors.As(err, &ambErr) || n != 1 || ambigCalls != 1 {
		t.Fatalf("ambiguous = %d, %v, calls %d", n, err, ambigCalls)
	}
	// Class→K5 mapping pinned.
	for class, want := range map[retry.Class]struct {
		outcome   string
		retryable bool
	}{
		retry.Retryable: {journal.StateFailed, true},
		retry.Terminal:  {journal.StateFailed, false},
		retry.Ambiguous: {journal.StateUnknown, false},
	} {
		gotOutcome, gotRetry := retry.OutcomeForClass(class)
		if gotOutcome != want.outcome || gotRetry != want.retryable {
			t.Fatalf("class %d -> (%q, %v)", class, gotOutcome, gotRetry)
		}
	}
	// Seeded jitter is deterministic: identical seeds, identical
	// schedules; every wait stays within [base*(1-f), base].
	mkSeeded := func(seed int64) func() float64 {
		s := uint64(seed)
		return func() float64 {
			s = s*6364136223846793005 + 1442695040888963407
			return float64(s>>11) / float64(1<<53)
		}
	}
	jp := retry.Policy{MaxAttempts: 4, InitialBackoff: 100 * time.Millisecond, Multiplier: 2, JitterFraction: 0.5, Rand: mkSeeded(7)}
	seqA := jp.Delays()
	jp.Rand = mkSeeded(7)
	seqB := jp.Delays()
	if len(seqA) != 3 || len(seqB) != 3 {
		t.Fatalf("jitter seqs = %v %v", seqA, seqB)
	}
	for i := range seqA {
		if seqA[i] != seqB[i] {
			t.Fatalf("jitter nondeterministic: %v vs %v", seqA, seqB)
		}
	}
	bases := []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond}
	for i, got := range seqA {
		if got < bases[i]/2 || got >= bases[i] {
			t.Fatalf("jitter wait %v outside [50%%, 100%%) of %v", got, bases[i])
		}
	}
	// Jitter never undercuts the server minimum inside the Runner.
	slept = nil
	jrun := retry.Policy{MaxAttempts: 2, InitialBackoff: 100 * time.Millisecond, Multiplier: 1, JitterFraction: 1, Rand: func() float64 { return 0 }}
	n, err = retry.Runner(ctx, jrun, clock, recorder, func(a int) (retry.Class, time.Duration, error) {
		if a == 1 {
			return retry.Retryable, 3 * time.Second, fmt.Errorf("slow down")
		}
		return retry.Terminal, 0, nil
	})
	if err != nil || n != 2 || len(slept) != 1 || slept[0] != 3*time.Second {
		t.Fatalf("jitter-vs-retry-after = %d, %v, sleeps %v", n, err, slept)
	}
	// Deadline via manual clock: time jumps after attempt 1 runs,
	// so the loop stops with exactly one execution.
	t0 := time.Now()
	ticks := 0
	advancing := func() time.Time {
		ticks++
		if ticks > 2 {
			return t0.Add(time.Hour)
		}
		return t0
	}
	dp := retry.Policy{MaxAttempts: 5, InitialBackoff: time.Millisecond, Multiplier: 1, Deadline: time.Minute}
	flakyErr := func(int) (retry.Class, time.Duration, error) { return retry.Retryable, 0, fmt.Errorf("x") }
	if n, err := retry.Runner(ctx, dp, advancing, recorder, flakyErr); err == nil || n != 1 {
		t.Fatalf("deadline = %d, %v", n, err)
	}
	// Cancel aborts between attempts.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if n, err := retry.Runner(cctx, p, clock, recorder, flakyErr); err == nil || n != 0 {
		t.Fatalf("cancel = %d, %v", n, err)
	}
	// Production Sleep honors tiny real waits and instant cancel.
	if err := retry.Sleep(ctx, time.Millisecond); err != nil {
		t.Fatalf("sleep: %v", err)
	}
	if err := retry.Sleep(cctx, time.Hour); err == nil {
		t.Fatal("sleep ignored cancel")
	}
}

// CheckReceipts pins K8 over any Store: append/list round-trip in
// attempt order, strict write-once (even identical replays fail),
// malformed inputs refused, empty list for unknown ops.
func CheckReceipts(t *testing.T, name string, newStore func() receipts.Store) {
	t.Helper()
	ctx := context.Background()
	st := newStore()
	base := time.Now().UTC().Truncate(time.Microsecond)
	mk := func(n int) (receipts.Key, receipts.Receipt) {
		return receipts.Key{Tenant: "t-" + name, Namespace: "ns", Op: "op-1", Attempt: n},
			receipts.Receipt{Outcome: "CONFIRMED",
				Evidence: map[string]string{"ref": fmt.Sprintf("ch-%d", n)}, At: base.Add(time.Duration(n) * time.Second)}
	}
	k1, r1 := mk(1)
	if err := st.Append(ctx, k1, r1); err != nil {
		t.Fatalf("%s: append: %v", name, err)
	}
	k2, r2 := mk(2)
	if err := st.Append(ctx, k2, r2); err != nil {
		t.Fatalf("%s: append2: %v", name, err)
	}
	got, err := st.List(ctx, "t-"+name, "ns", "op-1")
	if err != nil || len(got) != 2 {
		t.Fatalf("%s: list = %d, %v", name, len(got), err)
	}
	if got[0].Evidence["ref"] != "ch-1" || got[1].Evidence["ref"] != "ch-2" || !got[0].At.Equal(r1.At) {
		t.Fatalf("%s: list = %+v", name, got)
	}
	// Legacy-shaped rows surface empty M5 fields (absence of legacy
	// drift); typed rows round-trip; malformed digests refuse.
	if got[0].Actor != "" || got[0].Digest != "" {
		t.Fatalf("%s: legacy receipt carries new fields: %+v", name, got[0])
	}
	k3 := receipts.Key{Tenant: "t-" + name, Namespace: "ns", Op: "op-1", Attempt: 3}
	r3 := receipts.Receipt{Outcome: "CONFIRMED", Evidence: map[string]string{"ref": "ch-3"},
		At: base, Actor: "op", Digest: strings.Repeat("cd", 32)}
	if err := st.Append(ctx, k3, r3); err != nil {
		t.Fatalf("%s: typed append: %v", name, err)
	}
	got3, err := st.List(ctx, "t-"+name, "ns", "op-1")
	if err != nil || len(got3) != 3 || got3[2].Actor != "op" || got3[2].Digest != r3.Digest {
		t.Fatalf("%s: typed list = %+v %v", name, got3, err)
	}
	k4 := receipts.Key{Tenant: "t-" + name, Namespace: "ns", Op: "op-1", Attempt: 4}
	r4 := receipts.Receipt{Outcome: "CONFIRMED", At: base, Digest: "nope"}
	if err := st.Append(ctx, k4, r4); err == nil {
		t.Fatalf("%s: malformed digest accepted", name)
	}
	if err := st.Append(ctx, k1, r1); !errors.Is(err, receipts.ErrDuplicateReceipt) {
		t.Fatalf("%s: identical re-append = %v", name, err)
	}
	altered := r1
	altered.Outcome = "FAILED"
	if err := st.Append(ctx, k1, altered); !errors.Is(err, receipts.ErrDuplicateReceipt) {
		t.Fatalf("%s: divergent rewrite = %v", name, err)
	}
	badKey := receipts.Key{Tenant: "t", Namespace: "n", Op: "o", Attempt: 0}
	if err := st.Append(ctx, badKey, r1); err == nil {
		t.Fatalf("%s: attempt-0 accepted", name)
	}
	if err := st.Append(ctx, k1, receipts.Receipt{}); err == nil {
		t.Fatalf("%s: empty receipt accepted", name)
	}
	empty, err := st.List(ctx, "t-"+name, "ns", "ghost")
	if err != nil || len(empty) != 0 {
		t.Fatalf("%s: ghost list = %d, %v", name, len(empty), err)
	}
	// M3 empty pin: zero receipts read back non-nil empty (never
	// nil-vs-empty branching).
	if empty == nil {
		t.Fatalf("%s: ghost list is nil", name)
	}
	// M3 alias pin: mutating a returned Evidence map corrupts
	// nothing (List copies out).
	got3[0].Evidence["ref"] = "MUTATED"
	again, err := st.List(ctx, "t-"+name, "ns", "op-1")
	if err != nil || again[0].Evidence["ref"] != "ch-1" {
		t.Fatalf("%s: returned Evidence aliases the store: %+v %v", name, again, err)
	}
}
