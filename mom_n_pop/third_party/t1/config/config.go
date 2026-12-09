// Package config: implementation. Typed env-driven deploy config;
// see doc.go for the contract.
package config

import (
	"fmt"
	"os"
	"strings"
)

// Field declares one configuration value.
type Field struct {
	// Name without prefix (lookup key is Prefix+Name).
	Name string
	// Default applies when the variable is absent or empty.
	Default string
	// Required fails Load when absent/empty and no default.
	Required bool
	// Secret marks values that must never print (refs + redaction).
	Secret bool
	// Desc documents purpose (surfaced in Spec).
	Desc string
}

// Snapshot is an immutable loaded configuration.
type Snapshot struct {
	prefix string
	fields []Field
	values map[string]string
}

// Lookup reads one raw variable (key includes prefix).
type Lookup func(key string) (string, bool)

// Load reads fields via lookup, applying defaults and enforcing
// required. All missing-required errors join (fail-fast with the
// complete report, never first-only). Empty value == absent.
func Load(prefix string, fields []Field, lookup Lookup) (Snapshot, error) {
	values := make(map[string]string, len(fields))
	var missing []string
	for _, f := range fields {
		v, ok := lookup(prefix + f.Name)
		if !ok || v == "" {
			v = f.Default
		}
		if f.Required && v == "" {
			missing = append(missing, f.Name)
			continue
		}
		values[f.Name] = v
	}
	if len(missing) != 0 {
		return Snapshot{}, fmt.Errorf("config: missing required: %s", strings.Join(missing, ", "))
	}
	cp := make([]Field, len(fields))
	copy(cp, fields)
	return Snapshot{prefix: prefix, fields: cp, values: values}, nil
}

// LoadEnv loads from the process environment (os.LookupEnv).
func LoadEnv(prefix string, fields []Field) (Snapshot, error) {
	return Load(prefix, fields, os.LookupEnv)
}

// Get returns the loaded value ("" for unknown names — snapshots
// are closed over their declared fields).
func (s Snapshot) Get(name string) string {
	return s.values[name]
}

// MaskedValue is the redaction stand-in for secrets.
const MaskedValue = "<redacted>"

// Redacted returns a copy with secret values masked (keys kept so
// presence stays visible; mutating the copy cannot touch the
// snapshot).
func (s Snapshot) Redacted() map[string]string {
	out := make(map[string]string, len(s.values))
	secrets := make(map[string]bool, len(s.fields))
	for _, f := range s.fields {
		if f.Secret {
			secrets[f.Name] = true
		}
	}
	for k, v := range s.values {
		if secrets[k] {
			out[k] = MaskedValue
			continue
		}
		out[k] = v
	}
	return out
}

// Spec is the machine-readable configuration declaration.
type Spec struct {
	Prefix string  `json:"prefix"`
	Fields []Field `json:"fields"`
}

// Spec returns a copy of the declaration (safe to serialize).
func (s Snapshot) Spec() Spec {
	cp := make([]Field, len(s.fields))
	copy(cp, s.fields)
	return Spec{Prefix: s.prefix, Fields: cp}
}
