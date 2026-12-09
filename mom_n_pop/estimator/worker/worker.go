// Package worker is the River adapter: jobs call the canonical
// usecase operations — the workers add only job framing, tenant
// fencing verification, and River error mapping.
package worker

import (
	"context"
	"fmt"
	"strings"

	"github.com/PithomLabs/miniapp-studio/t1/identity"
	"github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/followup"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/usecase"
	riverqueue "github.com/riverqueue/river"
)

// FollowupArgs delivers one follow-up (slice B over River).
type FollowupArgs struct {
	river.TenantArgs
	LeadID   string `json:"lead_id"`
	LeadName string `json:"lead_name"`
	Channel  string `json:"channel"`
	To       string `json:"to"`
}

// Kind implements river.JobArgs (stable across deploys).
func (FollowupArgs) Kind() string { return "followup-send" }

// FollowupWorker delivers follow-ups via the canonical operation.
type FollowupWorker struct {
	riverqueue.WorkerDefaults[FollowupArgs]
	Ops *usecase.Ops
}

// Work implements river.Worker[FollowupArgs].
func (w *FollowupWorker) Work(ctx context.Context, job *riverqueue.Job[FollowupArgs]) error {
	if w.Ops == nil {
		return riverqueue.JobCancel(fmt.Errorf("worker: ops required"))
	}
	tenant := river.TenantFromContext(ctx)
	if tenant == "" {
		return riverqueue.JobCancel(fmt.Errorf("worker: followup requires fenced execution (no tenant in context)"))
	}
	a := job.Args
	if strings.TrimSpace(a.LeadID) == "" || strings.TrimSpace(a.To) == "" {
		return riverqueue.JobCancel(fmt.Errorf("worker: followup job missing lead or destination"))
	}
	ctx = identity.WithIdentity(ctx, identity.Identity{
		Tenant: tenant, Principal: "river-worker",
	})
	// Tenant derives from the fenced context, never the job payload.
	if err := w.Ops.SendFollowup(ctx, followup.Args{
		LeadID: a.LeadID, LeadName: a.LeadName,
		Channel: a.Channel, To: a.To,
	}); err != nil {
		return err // transient: River retries; K5 dedups delivery
	}
	return nil
}
