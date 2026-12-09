// Package jobs defines Core's River job taxonomy (A-09; D-P4-02/03):
// argument structs with Kind + per-kind InsertOpts (queue, uniqueness).
// Workers live in distance/core/worker; this package carries no
// execution logic, only the stable job contract.
//
// Every args struct pointer-embeds *t1river.TenantArgs. The embedded
// pointer MUST be non-nil at enqueue time (the adapter stamps through
// it without a nil check); construct args with &t1river.TenantArgs{}.
package jobs
