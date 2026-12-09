// Package t1 is the reusable Miniapp application mechanics layer
// (Tier 1): narrow, app-meaning-free packages that generated
// Miniapps import directly. Locked catalogue (12 core + 4
// capability for v0.1.0); see plans/prompt77/v0-1-plan-v1.md §4.
//
// Slot map: every catalogue package lives here EXCEPT minirun,
// whose slot is satisfied directly by frozen kernel/minirun (no
// wrapper, no duplicate authority — documented, not reimplemented).
//
// Rules: no app meaning, no second authority (auth/scheduler/
// retry/workflow belong to K3/K7/River/Durable), no Studio
// imports (compiler-enforced: separate module), versioned as one
// module via tags. Catalogue changes need explicit ADR + need +
// cross-Miniapp reuse justification.
package t1
