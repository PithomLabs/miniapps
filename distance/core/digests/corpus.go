package digests

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/PithomLabs/miniapps/distance/db/seed/knowledge"
)

// Corpus bytes come from the single-sourced seed corpus
// (distance/db/seed/knowledge, D-P5-04) — this package owns
// resolution (addressing, verification, defaults), never a copy of
// the content. FS paths are v1-relative ("v1/kb-v1.md", …).

// MaxBlobBytes bounds served content (fail-closed on oversize).
const MaxBlobBytes = 1 << 20

var (
	// ErrUnknownDigest covers digests with no manifest entry.
	ErrUnknownDigest = errors.New("digests: unknown digest")
	// ErrCorruptBlob covers bytes that do not match their digest.
	ErrCorruptBlob = errors.New("digests: blob mismatch")
	// ErrBadRef covers malformed blob references (never a path).
	ErrBadRef = errors.New("digests: malformed blob ref")
)

// Entry is one manifest record: kind + file + pinned digest.
type Entry struct {
	Kind   string `json:"kind"`
	File   string `json:"file"`
	Bytes  int    `json:"bytes"`
	Digest string `json:"digest"`
}

// Manifest is the versioned corpus index (single source of truth for
// default digests; a test pins it against the embedded bytes).
type Manifest struct {
	Version string  `json:"version"`
	Entries []Entry `json:"entries"`
}

func loadManifest() (Manifest, error) {
	var m Manifest
	raw, err := knowledge.FS.ReadFile("v1/manifest.json")
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, err
	}
	return m, nil
}

// Defaults returns the v1 knowledge + policy digests (intake pinning,
// run snapshots). Fails closed if the manifest is unreadable.
func Defaults() (policy, knowledge string, err error) {
	m, err := loadManifest()
	if err != nil {
		return "", "", err
	}
	for _, e := range m.Entries {
		switch e.Kind {
		case "policy":
			policy = e.Digest
		case "knowledge":
			knowledge = e.Digest
		}
	}
	if policy == "" || knowledge == "" {
		return "", "", fmt.Errorf("%w: v1 defaults", ErrUnknownDigest)
	}
	return policy, knowledge, nil
}

// DefaultPins returns the full pin bundle (digests + validated blob
// refs + manifest version) for intake-time default pinning. Single
// construction site: blob-ref validation lives here alone.
func DefaultPins() (policy, knowledge, policyRef, knowledgeRef, version string, err error) {
	policy, knowledge, err = Defaults()
	if err != nil {
		return "", "", "", "", "", err
	}
	if policyRef, err = BlobRefFor(policy); err != nil {
		return "", "", "", "", "", err
	}
	if knowledgeRef, err = BlobRefFor(knowledge); err != nil {
		return "", "", "", "", "", err
	}
	m, err := loadManifest()
	if err != nil {
		return "", "", "", "", "", err
	}
	return policy, knowledge, policyRef, knowledgeRef, m.Version, nil
}

// Resolve serves verified corpus bytes for one manifest digest.
// Pure content addressing: digest in, verified bytes out. Unknown
// digests, unreadable files, size violations, and hash mismatches
// all refuse — callers treat refusal as data inconsistency, never
// fall back to another source.
func Resolve(digest string) ([]byte, error) {
	m, err := loadManifest()
	if err != nil {
		return nil, err
	}
	for _, e := range m.Entries {
		if e.Digest != digest {
			continue
		}
		raw, err := knowledge.FS.ReadFile("v1/" + e.File)
		if err != nil {
			return nil, err
		}
		if len(raw) > MaxBlobBytes {
			return nil, fmt.Errorf("%w: %d bytes", ErrCorruptBlob, len(raw))
		}
		sum := sha256.Sum256(raw)
		if "sha256:"+hex.EncodeToString(sum[:]) != digest {
			return nil, fmt.Errorf("%w: %s", ErrCorruptBlob, e.File)
		}
		return raw, nil
	}
	return nil, fmt.Errorf("%w: %s", ErrUnknownDigest, digest)
}

// ParseBlobRef validates a pack blob reference into its digest.
// Only corpus refs parse: `corpus:<version>:<64 lowercase hex>`.
// Anything else (paths, URLs, unknown versions) is refused —
// resolvers never fetch arbitrary locations.
func ParseBlobRef(ref string) (digest string, err error) {
	parts := strings.Split(ref, ":")
	if len(parts) != 3 || parts[0] != "corpus" || parts[1] != "v1" {
		return "", fmt.Errorf("%w: %q", ErrBadRef, ref)
	}
	hexpart := parts[2]
	if len(hexpart) != 64 {
		return "", fmt.Errorf("%w: %q", ErrBadRef, ref)
	}
	for _, c := range hexpart {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", fmt.Errorf("%w: %q", ErrBadRef, ref)
		}
	}
	return "sha256:" + hexpart, nil
}

// BlobRefFor builds the canonical blob ref for a manifest digest.
// It round-trips through ParseBlobRef by construction.
func BlobRefFor(digest string) (string, error) {
	hexpart, ok := strings.CutPrefix(digest, "sha256:")
	if !ok || len(hexpart) != 64 {
		return "", fmt.Errorf("%w: %q", ErrBadRef, digest)
	}
	for _, c := range hexpart {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", fmt.Errorf("%w: %q", ErrBadRef, digest)
		}
	}
	return "corpus:v1:" + hexpart, nil
}
