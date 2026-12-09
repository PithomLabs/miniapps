// Package agentapi is the Role 2b HTTP service for the Role 2a agent
// (D-P5-02): versioned loopback endpoints for run drain (atomic
// claim), run context, availability reads, turn submission, tool
// results, events, progress, heartbeats, and proposals. Every
// endpoint verifies claim token + epoch + expiry AND conversation
// generation + active_agent state; mutating endpoints do check +
// mutation atomically under the conversation lock. Strict JSON,
// typed errors, no stack traces or secrets on the wire. The agent
// holds no database handles; everything durable lives here in Core.
package agentapi
