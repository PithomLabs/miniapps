// Package reconcile resolves UNKNOWN effects and notifications
// (D-P4-04): query the provider through a capability-declared adapter,
// classify the verbatim response into K6 evidence, evaluate what it
// authorizes, and apply terminal resolutions. Ambiguity never
// re-executes blindly: safe re-fire requires qualifying evidence, and
// re-execution always flows through the worker's adopt path with fresh
// authorization.
package reconcile
