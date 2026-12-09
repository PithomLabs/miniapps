package adapters

import "time"

// StateConfirmed is the provider-side terminal state the booking
// executor treats as converged. It must match the provider's own
// vocabulary; TestCalendarSeamVocabulary pins it against the P2
// calendar fake so drift fails loudly instead of double-booking.
const StateConfirmed = "confirmed"

// CalSlot is the seam-visible subset of a provider slot: identity
// plus lifecycle state. Provider-specific fields (holder, key,
// timestamps) never cross into Core.
type CalSlot struct {
	Resource string
	Start    time.Time
	State    string
}

// Calendar is the Core-owned booking-provider seam. Production Core
// code depends only on this interface — never on the P2 fixture
// tree (R-0/R-3: fixtures are test-only; role-guard enforces it).
// P4 ships fake-only providers behind this seam; live adapters
// implement the same interface in a later phase.
type Calendar interface {
	Hold(resource string, start time.Time, contactRef, key string) (CalSlot, error)
	Confirm(resource string, start time.Time, contactRef, key string) (CalSlot, error)
	Cancel(resource string, start time.Time, key string) error
	// Inspect reports the slot held under key WITHOUT mutating
	// provider state (read-only observation for ambiguity
	// recovery). Foreign or unknown keys error; callers treat any
	// error as unobserved (UNKNOWN), never as proof the provider
	// did not apply.
	Inspect(resource string, start time.Time, key string) (CalSlot, error)
}
