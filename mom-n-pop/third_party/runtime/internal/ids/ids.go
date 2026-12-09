// Package ids implements the v3 §4.1 canonical identity encoding
// (plan AP1-0-01): a versioned, domain-separated hash constructor
// plus the v3 identity compositions (EffectID, StepID, execution,
// start-invocation, signal-delivery) and canonical input
// fingerprints. Stdlib only; no kernel import (the runtime maps
// these hex digests onto K6/Journal keys and asserts the fit).
// Location note (prompt2 deviation disposition): identity
// composition is engine-owned machinery, NOT Miniapp developer
// API — hence internal/ to the runtime module. Promote to a
// public package only with a concrete external requirement plus
// a documented compatibility contract.
//
// Encoding rules (all normative, all tested):
//   - SHA-256 over a framed byte stream; output is lowercase hex.
//   - The domain string (e.g. "miniapp.effect.v1") is the first
//     framed component: changing the domain or its version changes
//     every digest (compatibility/migration decision, never silent).
//   - Framing: tag byte + uvarint length + bytes for strings;
//     absent (nil optional) is tag 0x00 with no payload, present is
//     tag 0x01 — absent and empty NEVER alias.
//   - Integers are tag 0x02 + fixed 8-byte big-endian (no
//     process-dependent formatting).
//   - Byte slices are tag 0x03 + length-prefixed bytes.
//   - Strings hash as raw UTF-8 bytes AS GIVEN: no Unicode
//     normalization is applied (stdlib has no NFC; adding x/text
//     would add a dependency to the zero-dep sdk module). This is
//     the fail-closed direction — distinct byte sequences never
//     alias; at worst two visually identical keys stay distinct
//     identities (conflict-reject, never silent merge). Recorded
//     residual, not a hole.
//   - Map/object ordering: CanonicalJSON sorts object keys
//     byte-wise and emits no whitespace; numbers use their
//     shortest round-trip decimal form (see CanonicalJSON).
package ids

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// K6MaxKeyLen mirrors kernel/idempotency.MaxKeyLen (256). The
// runtime asserts this equality where the kernel module is
// importable (sdk/runtime); this package stays dependency-free.
const K6MaxKeyLen = 256

// Domain separators (v3 §4). The version suffix is part of the
// contract: a new version is a compatibility decision (T-140).
const (
	DomainEffect           = "miniapp.effect.v1"
	DomainStep             = "miniapp.step.v1"
	DomainExecution        = "miniapp.execution.v1"
	DomainStart            = "miniapp.start.v1"
	DomainSignalDelivery   = "miniapp.signal-delivery.v1"
	DomainInputFingerprint = "miniapp.input.v1"
	DomainSite             = "miniapp.site.v1"
)

const (
	tagAbsent = 0x00
	tagString = 0x01
	tagInt    = 0x02
	tagBytes  = 0x03
)

// Str frames a present string component.
func Str(s string) []byte { return frame(tagString, []byte(s)) }

// Absent frames a nil optional component. Absent() != Str("").
func Absent() []byte { return []byte{tagAbsent} }

// OptStr frames an optional string: nil-ness is explicit.
func OptStr(s string, present bool) []byte {
	if !present {
		return Absent()
	}
	return Str(s)
}

// Int frames an int64 component (fixed 8-byte big-endian).
func Int(n int64) []byte {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(n))
	out := []byte{tagInt}
	return append(out, b[:]...)
}

// Bytes frames a byte-slice component.
func Bytes(b []byte) []byte { return frame(tagBytes, b) }

func frame(tag byte, b []byte) []byte {
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(tmp[:], uint64(len(b)))
	out := make([]byte, 0, 1+n+len(b))
	out = append(out, tag)
	out = append(out, tmp[:n]...)
	return append(out, b...)
}

// H hashes the domain + framed components. Callers build
// components with Str/Absent/OptStr/Int/Bytes.
func H(domain string, components ...[]byte) string {
	h := sha256.New()
	h.Write(frame(tagString, []byte(domain)))
	for _, c := range components {
		h.Write(c)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// EffectID composes v3 §4.2. recordID must be present (non-nil)
// for Batch items and absent for all other classes; the boolean
// is explicit so call sites cannot silently drop it.
func EffectID(tenant, operation, logicalKey, site string, recordID *string) string {
	rec := Absent()
	if recordID != nil {
		rec = Str(*recordID)
	}
	return H(DomainEffect, Str(tenant), Str(operation), Str(logicalKey), rec, Str(site))
}

// StepID composes v3 §4.3 with the same record-ID discipline.
func StepID(tenant, operation, logicalKey, site string, recordID *string) string {
	rec := Absent()
	if recordID != nil {
		rec = Str(*recordID)
	}
	return H(DomainStep, Str(tenant), Str(operation), Str(logicalKey), rec, Str(site))
}

// LogicalExecutionID composes v3 §4.5 callee identity.
func LogicalExecutionID(tenant, calleeOperation, calleeLogicalKey string) string {
	return H(DomainExecution, Str(tenant), Str(calleeOperation), Str(calleeLogicalKey))
}

// StartInvocationID composes v3 §4.5 caller attribution.
// sourceKind is one of "internal", "schedule", "webhook",
// "operator"; sourceIdentity is the kind-specific sub-hash
// (already hex) or canonical identity string.
func StartInvocationID(tenant, calleeOperation, calleeLogicalKey, sourceKind, sourceIdentity string) string {
	return H(DomainStart, Str(tenant), Str(calleeOperation), Str(calleeLogicalKey),
		Str(sourceKind), Str(sourceIdentity))
}

// InternalSourceIdentity composes the v3 §4.5 internal caller
// identity (caller op/key, optional record, start site).
func InternalSourceIdentity(callerOperation, callerLogicalKey, startSite string, callerRecordID *string) string {
	rec := Absent()
	if callerRecordID != nil {
		rec = Str(*callerRecordID)
	}
	return H(DomainStart+".internal", Str(callerOperation), Str(callerLogicalKey), rec, Str(startSite))
}

// SignalDeliveryID composes v3 §4.1 delivery identity. Exactly
// one source form must be present (enforced: empty sourceKind or
// sourceIdentity is a programmer error and panics — delivery
// identity must never be accidental).
func SignalDeliveryID(tenant, flowExecutionID, signalName, sourceKind, sourceIdentity string) string {
	if sourceKind == "" || sourceIdentity == "" {
		panic("ids: signal delivery requires exactly one source identity form")
	}
	return H(DomainSignalDelivery, Str(tenant), Str(flowExecutionID), Str(signalName),
		Str(sourceKind), Str(sourceIdentity))
}

// SiteFor derives a deterministic site string from a fixed prefix
// and a stable occurrence key (v3 §6.1). Both must be non-empty.
// Decimal length-framing makes ("a:b","c") and ("a","b:c")
// distinct; the output is printable ASCII (PG-safe, no NUL).
func SiteFor(prefix, key string) (string, error) {
	if prefix == "" || key == "" {
		return "", fmt.Errorf("ids: SiteFor requires non-empty prefix and key")
	}
	if strings.ContainsRune(prefix, 0) || strings.ContainsRune(key, 0) {
		return "", fmt.Errorf("ids: SiteFor components must not contain NUL")
	}
	return fmt.Sprintf("%d:%s:%s", len(prefix), prefix, key), nil
}

// InputFingerprint hashes a canonical input encoding under the
// input schema identity (v3 §4.4). canonical must already be in
// CanonicalJSON form; schemaID names the input schema version.
func InputFingerprint(schemaID string, canonical []byte) string {
	return H(DomainInputFingerprint, Str(schemaID), Bytes(canonical))
}

// CanonicalJSON renders v as canonical JSON: object keys sorted
// byte-wise, no whitespace, UTF-8 as-is (no \u escapes beyond
// encoding/json's minimal set), HTML escaping disabled.
// Supported values: nil, bool, string, json.Number, int/uint
// family, float64 (shortest round-trip via strconv), []any,
// map[string]any. Structs are NOT accepted (field order and
// tagging are caller-controlled — marshal via an explicit map).
// Anything else (notably map[any]...) is an error, never silently
// coerced.
func CanonicalJSON(v any) ([]byte, error) {
	switch t := v.(type) {
	case nil:
		return []byte("null"), nil
	case bool:
		if t {
			return []byte("true"), nil
		}
		return []byte("false"), nil
	case string:
		return json.Marshal(t)
	case json.Number:
		if _, err := canonicalNumber(string(t)); err != nil {
			return nil, err
		}
		return []byte(t.String()), nil
	case int:
		return []byte(strconv.FormatInt(int64(t), 10)), nil
	case int64:
		return []byte(strconv.FormatInt(t, 10)), nil
	case int32:
		return []byte(strconv.FormatInt(int64(t), 10)), nil
	case uint64:
		return []byte(strconv.FormatUint(t, 10)), nil
	case float64:
		return []byte(strconv.FormatFloat(t, 'g', -1, 64)), nil
	case []any:
		var b strings.Builder
		b.WriteByte('[')
		for i, e := range t {
			if i > 0 {
				b.WriteByte(',')
			}
			eb, err := CanonicalJSON(e)
			if err != nil {
				return nil, err
			}
			b.Write(eb)
		}
		b.WriteByte(']')
		return []byte(b.String()), nil
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var b strings.Builder
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			kb, err := json.Marshal(k)
			if err != nil {
				return nil, err
			}
			b.Write(kb)
			b.WriteByte(':')
			vb, err := CanonicalJSON(t[k])
			if err != nil {
				return nil, fmt.Errorf("ids: canonical key %q: %w", k, err)
			}
			b.Write(vb)
		}
		b.WriteByte('}')
		return []byte(b.String()), nil
	default:
		return nil, fmt.Errorf("ids: canonical JSON rejects %T (marshal via explicit map)", v)
	}
}

// canonicalNumber validates a json.Number literal (digits with at
// most one dot/exponent — rejects NaN/Inf/hex/forms encoding/json
// itself would refuse).
func canonicalNumber(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", fmt.Errorf("ids: empty number")
	}
	dec := json.Number(s)
	if _, err := dec.Float64(); err != nil {
		// Float64 refuses some valid forms (big ints); accept
		// via Int64 fallback before rejecting.
		if _, err2 := dec.Int64(); err2 != nil {
			return "", fmt.Errorf("ids: invalid number %q", s)
		}
	}
	lower := strings.ToLower(s)
	if strings.ContainsAny(lower, "nabx") { // NaN, Inf, hex
		return "", fmt.Errorf("ids: non-decimal number %q", s)
	}
	return s, nil
}
