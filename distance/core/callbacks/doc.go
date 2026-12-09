// Package callbacks receives agent callbacks idempotently (D-P4-04):
// tool results keyed by (run_id, tool_call_id) and run events keyed
// by (run_id, event_id), both with deterministic stable row IDs and
// first-writer-wins convergence. Conditional writes serialize
// duplicates; no K6 needed (K6 guards execution claims, these guard
// receipt convergence).
package callbacks
