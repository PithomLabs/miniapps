// Package knowledge is the agent-side (Role 2a) pinned-content
// loader: it validates Core-served knowledge/policy bundles against
// the run's pinned digests, preserves retrieval provenance, and
// refuses anything else. It fetches nothing (there is no fetch API
// and no net import — content arrives only inside Core context
// responses) and holds no business-policy authority (Core owns
// authorization; this package proves WHAT was served, never what
// is allowed).
package knowledge
