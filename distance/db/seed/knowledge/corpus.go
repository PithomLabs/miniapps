// Package knowledge is the SINGLE-SOURCED versioned seed corpus
// for agent knowledge + policy content (D-P5-04, Role 2b data):
// one canonical content set under v1/ with a sha256 manifest, no
// copies anywhere else in the tree (pinned by test).
//
// Consumers: the D-P5-02 Core resolver (distance/core/digests)
// embeds these bytes via FS below; the D-P5-07 eval harness reads
// the same files from disk (an import edge from agent-side eval
// code into db/ would violate the Role 2a boundary — same bytes,
// no import). Versions are append-only directories (v1/, v2/, …);
// existing versions are immutable (manifest digests would break
// otherwise).
package knowledge

import "embed"

// FS embeds the canonical corpus (v1/*.md + v1/manifest.json).
// Paths inside the FS are v1-relative ("v1/kb-v1.md", …).
//
//go:embed v1/*.md v1/manifest.json
var FS embed.FS
