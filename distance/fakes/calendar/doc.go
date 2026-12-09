// Package calendar provides the local-development availability double
// (D-P2-05): an in-memory slot store shaped by the A-11
// check_availability/book tools and the A-12 bookings table (hold/
// confirm/expiry + idempotency keys). No network, deterministic.
//
// Idempotency contract (R4, binding shape for live providers):
//   - Hold converges same-key same-args replays; same key with
//     different args refuses (ErrIdempotent); different keys on a
//     held slot refuse (ErrSlotBusy).
//   - Confirm requires the held state and fails otherwise
//     (ErrHoldMismatch) — including a same-args re-confirm of an
//     already-confirmed slot. Redelivery convergence is the CALLER's
//     job: the booking executor replays via Hold-first state check
//     (confirmed ⇒ skip Confirm), never blind re-Confirm.
//   - Cancel releases held/confirmed/expired holds by key; unknown
//     keys refuse (ErrUnknownHold).
//   - Inspect reports the slot held under a key WITHOUT mutating
//     (read-only ambiguity recovery); foreign/unknown/empty keys
//     refuse (ErrUnknownHold).
//
// Live calendar providers must document the same per-operation
// guarantees before integration; post-fence-check adoption races are
// closed ONLY by provider-side idempotency plus reconciliation (see
// the ADR-0001 remediation amendment).
package calendar
