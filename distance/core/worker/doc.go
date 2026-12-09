// Package worker implements Core's six River workers (D-P4-03) on the
// verified t1/river adapter: dispatch, poll, effect-execute, notify,
// stuck-sweep, and unknown-reconcile. Workers own job handling, lease
// and attempt bookkeeping, and durable state transitions; authorization
// decisions, provider execution, and reconciliation evidence arrive
// through the seams below (real implementations land in D-P4-04…07;
// D-P4-03 tests drive fakes).
package worker
