package agentapi

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
)

// AvailabilitySource is the Core-owned tenant/resource-scoped
// availability read seam. Reads ONLY — no hold, no mutation, no
// provider side effects of any kind. Implementations serve from
// provider-backed inventory (live) or the deterministic fixture
// (local/dev/tests).
type AvailabilitySource interface {
	// Check returns free windows overlapping [from, to) for one
	// tenant/resource pair. Pure observation.
	Check(ctx context.Context, tenant, resource string, from, to time.Time) ([]Window, error)
}

// Window is one free interval (UTC, half-open).
type Window struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// FakeAvailability is the deterministic local fixture: seeded
// windows plus a read journal. It has no write methods by
// construction — the no-mutation property is structural, and the
// journal proves every read stayed in scope.
type FakeAvailability struct {
	mu      sync.Mutex
	windows map[string][]Window // resource -> free windows
	reads   []AvailabilityRead
}

// AvailabilityRead journals one fixture read for scope proofs.
type AvailabilityRead struct {
	Tenant   string
	Resource string
	From     time.Time
	To       time.Time
}

// NewFakeAvailability seeds the fixture (nil-safe; keys are exact
// resource names).
func NewFakeAvailability(seed map[string][]Window) *FakeAvailability {
	cp := map[string][]Window{}
	for k, v := range seed {
		cp[k] = append([]Window(nil), v...)
	}
	return &FakeAvailability{windows: cp}
}

var _ AvailabilitySource = (*FakeAvailability)(nil)

// Check implements AvailabilitySource (pure read + journal).
func (f *FakeAvailability) Check(_ context.Context, tenant, resource string, from, to time.Time) ([]Window, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = append(f.reads, AvailabilityRead{Tenant: tenant, Resource: resource, From: from, To: to})
	var out []Window
	for _, w := range f.windows[resource] {
		if w.End.After(from) && w.Start.Before(to) {
			out = append(out, w)
		}
	}
	return out, nil
}

// Journal snapshots the read log (tests assert scope + read-only-ness).
func (f *FakeAvailability) Journal() []AvailabilityRead {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]AvailabilityRead(nil), f.reads...)
}

// handleAvailability serves scoped availability reads to a claimed
// agent (fresh verification; read-only). Window query params are
// RFC3339; garbage fails closed.
func (s *Server) handleAvailability(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, ErrCodeValidation, "method")
		return
	}
	epoch, rand, err := bearerToken(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, ErrCodeAuth, "claim credential required")
		return
	}
	tenant, runID := r.PathValue("tenant"), r.PathValue("id")
	if tenant == "" || runID == "" {
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "tenant and run required")
		return
	}
	if _, err := verifyFresh(r.Context(), s.store, tenant, runID, epoch, rand); err != nil {
		writeError(w, http.StatusForbidden, ErrCodeFenced, "fenced")
		return
	}
	q := r.URL.Query()
	resource := q.Get("resource")
	from, err1 := time.Parse(time.RFC3339, q.Get("from"))
	to, err2 := time.Parse(time.RFC3339, q.Get("to"))
	if resource == "" || err1 != nil || err2 != nil || !to.After(from) {
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "resource + RFC3339 from/to required")
		return
	}
	windows, err := s.avail.Check(r.Context(), tenant, resource, from, to)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			writeError(w, http.StatusGatewayTimeout, ErrCodeInternal, "unavailable")
			return
		}
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"resource": resource, "windows": windows})
}
