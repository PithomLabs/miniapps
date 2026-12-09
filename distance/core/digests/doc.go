// Package digests owns the Core content corpus for P5-local agent
// runs: versioned knowledge + policy blobs addressed by sha256,
// served digest-verified, never fetched from arbitrary locations.
// Stdlib-only (embed + crypto): safe for P4 files (intake defaults)
// and the P5 resolver/harness alike. Role 2b data.
package digests
