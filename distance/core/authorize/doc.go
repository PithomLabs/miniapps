// Package authorize implements P4 atomic effect authorization
// (D-P4-05, ADR-0001 step 1): one short transaction locks the
// conversation, compares the envelope generation, checks the budget,
// and pays exactly once. No provider I/O happens here or under these
// locks — execution follows in the worker (D-P4-03) after this
// decision, and recording re-verifies generation (fencing at rest).
package authorize
