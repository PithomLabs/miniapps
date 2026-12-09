package calendar

import (
	"errors"
	"sync"
	"time"
)

// Slot states mirror the A-12 bookings.status vocabulary.
const (
	StateFree      = "free"
	StateHeld      = "held"
	StateConfirmed = "confirmed"
	StateExpired   = "expired"
	StateCancelled = "cancelled"
)

var (
	ErrSlotBusy     = errors.New("calendar fake: slot not free")
	ErrUnknownHold  = errors.New("calendar fake: unknown hold")
	ErrIdempotent   = errors.New("calendar fake: idempotency key replayed with different args")
	ErrHoldMismatch = errors.New("calendar fake: hold does not match confirm args")
)

// Slot is one bookable window on a resource.
type Slot struct {
	Resource string
	Start    time.Time
	End      time.Time
	State    string
	Holder   string // contact ref that holds/confirmed it
	Key      string // idempotency key that created the hold
	HeldAt   time.Time
}

// Fake is a deterministic in-memory availability store. Zero network.
// Safe for concurrent use.
type Fake struct {
	mu    sync.Mutex
	slots map[string]*Slot // key: resource + "|" + start.UTC()
	// Now supplies hold timestamps (nil = time.Now().UTC; tests pin it).
	Now func() time.Time
}

func (f *Fake) now() time.Time {
	if f.Now != nil {
		return f.Now().UTC()
	}
	return time.Now().UTC()
}

// keyOf renders the slot identity (UTC-normalized; no wall-clock reads).
func keyOf(resource string, start time.Time) string {
	return resource + "|" + start.UTC().Format(time.RFC3339)
}

// Seed marks windows free (idempotent; existing states untouched).
func (f *Fake) Seed(resource string, starts []time.Time, length time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.slots == nil {
		f.slots = map[string]*Slot{}
	}
	for _, s := range starts {
		k := keyOf(resource, s)
		if _, ok := f.slots[k]; !ok {
			f.slots[k] = &Slot{Resource: resource, Start: s, End: s.Add(length), State: StateFree}
		}
	}
}

// Check reports free windows overlapping [from, to) on a resource.
func (f *Fake) Check(resource string, from, to time.Time) []Slot {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Slot
	for _, s := range f.slots {
		if s.Resource != resource || s.State != StateFree {
			continue
		}
		if s.Start.Before(to) && from.Before(s.End) {
			out = append(out, *s)
		}
	}
	return out
}

// Hold books a free window: same key returns the existing hold
// (idempotent converge); same key with different args refuses.
func (f *Fake) Hold(resource string, start time.Time, contactRef, key string) (Slot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := keyOf(resource, start)
	if s, ok := f.slots[k]; ok && s.Key == key && key != "" {
		if s.Holder != contactRef {
			return Slot{}, ErrIdempotent
		}
		return *s, nil
	}
	s, ok := f.slots[k]
	if !ok || s.State != StateFree {
		return Slot{}, ErrSlotBusy
	}
	s.State = StateHeld
	s.Holder = contactRef
	s.Key = key
	s.HeldAt = f.now()
	return *s, nil
}

// Confirm converts a matching hold; mismatches refuse without mutation.
func (f *Fake) Confirm(resource string, start time.Time, contactRef, key string) (Slot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.slots[keyOf(resource, start)]
	if !ok || s.State != StateHeld || s.Holder != contactRef || s.Key != key {
		return Slot{}, ErrHoldMismatch
	}
	s.State = StateConfirmed
	return *s, nil
}

// Inspect reports the slot held under key WITHOUT mutating anything.
// Unknown slots, foreign keys, and empty keys refuse with
// ErrUnknownHold. Added for ambiguity recovery: after a failed
// Confirm, the executor observes (never mutates, never
// blind-cancels) to decide between converge-done and UNKNOWN.
func (f *Fake) Inspect(resource string, start time.Time, key string) (Slot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if key == "" {
		return Slot{}, ErrUnknownHold
	}
	s, ok := f.slots[keyOf(resource, start)]
	if !ok || s.Key != key {
		return Slot{}, ErrUnknownHold
	}
	return *s, nil
}

// Cancel releases a hold, confirmation, or expired hold back to free
// (unknown holds fail). Expired stays observable until explicitly
// released, mirroring the reconcile-then-release cycle.
func (f *Fake) Cancel(resource string, start time.Time, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.slots[keyOf(resource, start)]
	if !ok || s.Key != key ||
		(s.State != StateHeld && s.State != StateConfirmed && s.State != StateExpired) {
		return ErrUnknownHold
	}
	s.State = StateFree
	s.Holder = ""
	s.Key = ""
	s.HeldAt = time.Time{}
	return nil
}

// ExpireSweep marks holds held longer than maxAge expired (as of now)
// and returns their count. Both clock values are caller-supplied for
// determinism; production sweeps pass wall time.
func (f *Fake) ExpireSweep(now time.Time, maxAge time.Duration) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, s := range f.slots {
		if s.State == StateHeld && now.Sub(s.HeldAt) > maxAge {
			s.State = StateExpired
			n++
		}
	}
	return n
}
