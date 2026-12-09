// Package adapters implements P4 effect adapters (D-P4-07): the booking
// hold/confirm/expiry executor over the deterministic fake calendar,
// and the hardened generic webhook sender against local test
// endpoints. No live endpoints, no real records, no marketplace, no
// extra verticals. Provider credentials never leave this package's
// configuration (and never reach Role 2a, which does not exist yet).
package adapters
