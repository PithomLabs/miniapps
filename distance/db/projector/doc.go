// Package projector derives the Distance Item read-model (D-P3-05):
// one items_projection row per conversation for the three-bucket
// shell. READ-MODEL ONLY: the projector reads domain rows and writes
// projection rows; domain code NEVER reads projection rows back as
// truth (enforced by import direction — store, machine, and v1 never
// import this package — plus a test asserting exactly that).
//
// The public Item contract (P7 wire): JSON object with
// conversation_id, tenant_id, bucket, title, subtitle,
// receipt_refs[], updated_at (RFC 3339).
package projector
