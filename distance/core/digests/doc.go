// Package digests owns Core-side RESOLUTION for P5-local agent
// runs: versioned knowledge + policy blobs addressed by sha256,
// served digest-verified, never fetched from arbitrary locations.
// Content itself lives single-sourced in
// distance/db/seed/knowledge (D-P5-04); this package embeds
// nothing. Role 2b.
package digests
