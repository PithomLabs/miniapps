package knowledge

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// Typed load refusals (the turn loop keys on these; message detail
// names the failing comparison, the sentinel is the contract).
var (
	// ErrMissing: a required field is absent (ref, digest, or
	// content). Empty content is never valid knowledge.
	ErrMissing = errors.New("knowledge: missing ref, digest, or content")
	// ErrUnapprovedRef: the served ref is not one of the run's
	// pinned refs. The loader serves pins only — arbitrary refs,
	// paths, and URLs all land here (there is no fetch path).
	ErrUnapprovedRef = errors.New("knowledge: ref not in run pins")
	// ErrDigestMismatch: content is not proven against its pin —
	// served digest drifts from the pin, served bytes hash to
	// something else, or the digest is malformed. Detail says which.
	ErrDigestMismatch = errors.New("knowledge: content not proven against pin")
)

// Pin is one run-pinned artifact (from the run snapshot: the pin is
// truth, never the served bundle's self-description).
type Pin struct {
	Ref    string // blob ref, e.g. corpus:v1:<hex>
	Digest string // sha256:<64 lowercase hex>
}

// Pins is the run's full pin set (policy + knowledge + version).
type Pins struct {
	Policy    Pin
	Knowledge Pin
	Version   string
}

// Served is one Core-served bundle (inside a context response).
type Served struct {
	Ref     string
	Digest  string
	Content []byte
}

// Provenance records a verified retrieval (threaded into prompts
// and receipts by the turn loop so every knowledge use is
// attributable to a pin, never to ambient text).
type Provenance struct {
	Source   string // always "core-context": the only supply path
	Ref      string // served ref (proven equal to a pin)
	Digest   string // pinned digest the bytes were verified against
	Verified bool   // always true (a Loaded value proves verification)
}

// Loaded is verified knowledge, ready for prompt use.
type Loaded struct {
	Ref        string
	Digest     string
	Content    []byte
	Provenance Provenance
}

// Load verifies one served bundle against the run pins and returns
// it with provenance. Checks in order: presence, ref approval,
// digest form, pin agreement, content hash. The FIRST failure wins
// (fail-closed); a Loaded value proves every check passed.
func Load(s Served, pins Pins) (Loaded, error) {
	if s.Ref == "" || s.Digest == "" || len(s.Content) == 0 {
		return Loaded{}, fmt.Errorf("%w: ref=%q digest-set=%v bytes=%d",
			ErrMissing, s.Ref, s.Digest != "", len(s.Content))
	}
	pinned, ok := matchPin(s.Ref, pins)
	if !ok {
		return Loaded{}, fmt.Errorf("%w: %q", ErrUnapprovedRef, s.Ref)
	}
	want, err := parseDigest(pinned.Digest)
	if err != nil {
		return Loaded{}, fmt.Errorf("%w: pinned %v", ErrDigestMismatch, err)
	}
	got, err := parseDigest(s.Digest)
	if err != nil {
		return Loaded{}, fmt.Errorf("%w: served %v", ErrDigestMismatch, err)
	}
	if subtle.ConstantTimeCompare(want, got) != 1 {
		return Loaded{}, fmt.Errorf("%w: served digest drifts from pin %q",
			ErrDigestMismatch, s.Ref)
	}
	sum := sha256.Sum256(s.Content)
	if subtle.ConstantTimeCompare(want, sum[:]) != 1 {
		return Loaded{}, fmt.Errorf("%w: bytes do not hash to %q",
			ErrDigestMismatch, s.Ref)
	}
	return Loaded{
		Ref:     s.Ref,
		Digest:  pinned.Digest,
		Content: s.Content,
		Provenance: Provenance{
			Source:   "core-context",
			Ref:      s.Ref,
			Digest:   pinned.Digest,
			Verified: true,
		},
	}, nil
}

// matchPin resolves a served ref to its pin (exact match only;
// refs are opaque — never parsed as paths or URLs).
func matchPin(ref string, pins Pins) (Pin, bool) {
	switch ref {
	case pins.Policy.Ref:
		if ref != "" {
			return pins.Policy, true
		}
	case pins.Knowledge.Ref:
		if ref != "" {
			return pins.Knowledge, true
		}
	}
	return Pin{}, false
}

// parseDigest validates `sha256:<64 lowercase hex>` into raw bytes.
func parseDigest(d string) ([]byte, error) {
	hexpart, ok := strings.CutPrefix(d, "sha256:")
	if !ok {
		return nil, errors.New("want sha256: prefix")
	}
	if strings.ToLower(hexpart) != hexpart {
		return nil, errors.New("want lowercase hex")
	}
	raw, err := hex.DecodeString(hexpart)
	if err != nil || len(raw) != sha256.Size {
		return nil, errors.New("want 64 hex chars")
	}
	return raw, nil
}
