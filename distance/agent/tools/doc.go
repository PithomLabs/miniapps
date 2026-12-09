// Package tools implements the six frozen v1 tools on the agent
// side (Role 2a): kb_lookup (agent-local over verified content),
// extract_fields (pure), check_availability (scoped Core read),
// book/escalate/respond (proposal construction → Core intake,
// receipts recorded). Reads run synchronously; proposals NEVER
// execute agent-side (no local effects, no shell, no filesystem,
// no arbitrary HTTP/SQL/MCP/dynamic tools — pinned by test).
// Inputs strict-decode against v1-mirror schemas (unknown fields
// and missing required keys refuse); Core owns definitive
// validation at intake. v1 itself is untouched.
package tools
