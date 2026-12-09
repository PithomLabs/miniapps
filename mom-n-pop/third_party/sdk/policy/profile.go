// Package policy publishes the versioned Miniapp runtime policy
// profile (plan AP1-0-03, v3 §17.1/R12): the finite Class A
// transaction bound (default + deployment-override maximum),
// result size limits, and tombstone retention floors. Values are
// PROPOSED until owner-ratified (see DESIGN.md rationale); the
// enforcement shape (fail-closed Validate + Load) is final.
//
// Single source: Default() in this file. profile.json carries the
// same values as the deployment-override document and is tested
// byte-equivalent to Default(). R12 (admit/) consumes Validate()
// through CheckRuntimePolicy; the Miniapp executors consume
// Default()/Load() at startup and refuse to boot otherwise.
package policy

import (
	"encoding/json"
	"fmt"
	"os"
	"time"
)

// ProfileVersion is the current profile schema version. A new
// version is a compatibility decision (T-140), never silent.
const ProfileVersion = 1

// Profile is the runtime policy: finite bounds only. Zero or
// negative durations/sizes are invalid (no unbounded sentinels).
type Profile struct {
	Version int `json:"version"`
	// ClassATxDefault bounds every Class A Query/Command
	// transaction (context deadline + statement controls).
	ClassATxDefault time.Duration `json:"class_a_tx_default"`
	// ClassATxMax caps deployment overrides of the default.
	ClassATxMax time.Duration `json:"class_a_tx_max"`
	// ClassAStatementMax bounds any single statement inside the
	// transaction (statement_timeout). Must be <= TxDefault.
	ClassAStatementMax time.Duration `json:"class_a_statement_max"`
	// ClassALockMax bounds lock acquisition (lock_timeout).
	ClassALockMax time.Duration `json:"class_a_lock_max"`
	// MaxResultBytes caps one recorded Load/Tx result (large
	// objects travel by stable reference, v3 §6.2).
	MaxResultBytes int64 `json:"max_result_bytes"`
	// TombstoneRetainDays floors terminal-identity retention
	// AFTER work leaves pending/held/unresolved (which is never
	// GC'd at all — see DESIGN.md P-5).
	TombstoneRetainDays int `json:"tombstone_retain_days"`
}

// Default returns the compiled-in profile. VALUES PROPOSED —
// owner ratification required before any phase exits on them.
func Default() Profile {
	return Profile{
		Version:             ProfileVersion,
		ClassATxDefault:     30 * time.Second,
		ClassATxMax:         5 * time.Minute,
		ClassAStatementMax:  10 * time.Second,
		ClassALockMax:       5 * time.Second,
		MaxResultBytes:      1 << 20,
		TombstoneRetainDays: 90,
	}
}

// Validate fails closed on any missing/unbounded/incoherent
// bound. It is the R12 enforcement core.
func (p Profile) Validate() error {
	if p.Version != ProfileVersion {
		return fmt.Errorf("policy: version %d, want %d", p.Version, ProfileVersion)
	}
	for name, d := range map[string]time.Duration{
		"class_a_tx_default": p.ClassATxDefault,
		"class_a_tx_max":     p.ClassATxMax,
		"class_a_statement":  p.ClassAStatementMax,
		"class_a_lock":       p.ClassALockMax,
	} {
		if d <= 0 {
			return fmt.Errorf("policy: %s must be finite positive (got %s)", name, d)
		}
	}
	if p.ClassATxDefault > p.ClassATxMax {
		return fmt.Errorf("policy: default %s exceeds max %s", p.ClassATxDefault, p.ClassATxMax)
	}
	if p.ClassAStatementMax > p.ClassATxDefault {
		return fmt.Errorf("policy: statement bound %s exceeds tx default %s", p.ClassAStatementMax, p.ClassATxDefault)
	}
	if p.MaxResultBytes <= 0 {
		return fmt.Errorf("policy: max_result_bytes must be positive (got %d)", p.MaxResultBytes)
	}
	if p.TombstoneRetainDays <= 0 {
		return fmt.Errorf("policy: tombstone_retain_days must be positive (got %d)", p.TombstoneRetainDays)
	}
	return nil
}

// Load reads + validates a deployment profile document. Empty
// path returns Default() (platform fallback, still validated).
func Load(path string) (Profile, error) {
	if path == "" {
		p := Default()
		return p, p.Validate()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Profile{}, fmt.Errorf("policy: read %s: %w", path, err)
	}
	var p Profile
	if err := json.Unmarshal(raw, &p); err != nil {
		return Profile{}, fmt.Errorf("policy: parse %s: %w", path, err)
	}
	if err := p.Validate(); err != nil {
		return Profile{}, fmt.Errorf("policy: %s: %w", path, err)
	}
	return p, nil
}
