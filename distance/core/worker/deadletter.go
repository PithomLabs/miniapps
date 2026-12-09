package worker

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/PithomLabs/miniapps/distance/db/store"
)

// DeadLetterEventKind marks run dead-letters in interaction_events.
// The payload carries the replay key consumed by ReplayDeadRun.
const DeadLetterEventKind = "run_dead_letter"

// recordDeadLetter appends the dead-letter evidence event for a run.
// Best-effort ordering: the run row moves first (UpdateAgentRun by the
// caller), then this marker. Event IDs are unique per call, so racing
// dead-letters append markers without colliding.
func recordDeadLetter(ctx context.Context, s *store.Store, tenant, runID, reason string) error {
	rn, err := s.GetAgentRun(ctx, tenant, runID)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(map[string]string{
		"run_id": runID, "reason": reason, "replay_key": "replay-run:" + runID,
	})
	if err != nil {
		return err
	}
	id, err := store.NewID("ev")
	if err != nil {
		return err
	}
	// The run row (moved first by the caller) is the primary evidence;
	// the event marker is secondary. On a sealed conversation the
	// marker is skipped rather than breaking the seal: the sealed
	// archive stays sealed, the dead run stays visible.
	_, err = s.RecordEvent(ctx, tenant, id, rn.ConversationID, DeadLetterEventKind, raw)
	if errors.Is(err, store.ErrClosed) {
		return nil
	}
	return err
}
