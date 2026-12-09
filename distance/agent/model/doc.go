// Package model is the agent-side (Role 2a) model boundary: a
// provider-neutral completion interface, a deterministic scripted
// fake, and the Fly Connector binding stub.
//
// Boundary rules (role-guard enforced): this package imports
// stdlib + distance/core/runtime/v1 + agent-local code ONLY. No
// database, no store, no Core packages, no fixtures, no network
// clients. Prompts may carry user content: the fake journals
// SHAPES (lengths, tool names, arg keys, usage, stop, error kind)
// and never prompt or input bytes. No model API keys exist
// anywhere in this package (source, config, logs, journals,
// evidence) — the Connector stub structurally cannot hold one,
// and live legs stay OWNER ACTION (G3b).
package model
