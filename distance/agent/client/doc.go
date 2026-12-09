// Package client is the agent-side (Role 2a) HTTP client for the
// Core agent-service API: drain, context, availability, turns,
// tool results, events, progress, heartbeat, proposals. Loopback
// only (non-loopback base URLs refuse at construction); bearer
// credentials in memory only (bootstrap for drain, claim tokens
// per call); no DSN, no database handles anywhere on this path.
// Responses lenient-decode with required-field checks (Core owns
// its response vocabulary); failures map to typed errors the turn
// loop keys on.
package client
