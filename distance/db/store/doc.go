// Package store implements the Distance Core repository layer (D-P3-02):
// typed pgx repositories over the A-12 schema, one group per file.
// Every method takes the tenant first and scopes every statement by
// tenant_id in SQL; cross-tenant access returns ErrNotFound (no
// leakage, no existence oracle). Child creates verify the parent's
// tenant inline (WHERE EXISTS) so tenant consistency is atomic, not
// check-then-act. Money is int64 minor units; IDs are
// <prefix>_<32 hex> via NewID (seed passes explicit deterministic IDs).
package store
