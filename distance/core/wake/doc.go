// Package wake implements worker.Waker transports (Role 2b): how Core
// wakes an agent for one dispatched run. The Sidecar transport spawns
// the local agent binary per wake (P5 launch contract); a future Fly
// Sprite transport implements the same seam against hosted
// infrastructure (OWNER ACTION — provisioning, bindings, and the
// Sprite-side listener are owner-gated and NOT part of this package).
package wake
