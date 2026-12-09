// Package kernel is the Miniapp-facing Kernel v0 library (roadmap8.3
// §3.7): a closed, versioned Go surface for identity, tenancy,
// local authorization, audit evidence, and effect-safety mechanics.
//
// This module is SELF-CONTAINED (stdlib + pgx only) so generated
// Miniapps can require it without any Studio dependency: no Studio
// imports, no Studio database, no live Studio calls. Anything here
// that needs Studio is a defect, not a feature.
//
// Two kernel series exist; do not confuse them (status doc §B):
//
//   - Studio implementation cards K0–K6 (platform foundation inside
//     Studio; deliberately NO kernel/ directory for those).
//   - Miniapp-facing primitives K1–K8 (THIS module).
//
// WU-KLIB implements K1/K2/K3/K4/K6 + the canonical Postgres
// adapter. WU-KEFFECT extends the SAME adapter with K5/K7/K8 —
// K5/K6/K8 share exactly one canonical store (owner invariant).
// Policy data, provider clients, and domain behavior are NEVER
// kernel: they live in Miniapp userland by composition.
package kernel

// Version pins the Kernel v0 contract implemented by this module.
// Miniapps record it in their runtime contract (kernel pin).
const Version = "v0.1.0"
