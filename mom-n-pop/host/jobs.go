package main

// Class B runtime for Mom n Pop (AP1-B slice): the REAL followup
// Job (same handler, imported from ops/) through the REAL Job
// executor + River worker + fx effect driver. Demo-shaped: the
// nightly trigger re-nudges the seeded draft (production would
// enumerate due drafts); the mailer is the configured HTTP
// endpoint (test: stub server). Grants cover exactly the demo
// principal + trigger (production userland policies implement
// authz.Policy and own tenant resolution).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	kpgstore "github.com/PithomLabs/miniapp-studio/kernel/pgstore"
	"github.com/PithomLabs/miniapp-studio/kernel/retry"
	"github.com/PithomLabs/miniapp-studio/runtime/execa"
	"github.com/PithomLabs/miniapp-studio/runtime/execb"
	"github.com/PithomLabs/miniapp-studio/runtime/fx"
	sdk "github.com/PithomLabs/miniapp-studio/sdk"
	"github.com/PithomLabs/miniapp-studio/sdk/policy"

	"github.com/PithomLabs/miniapps/mom-n-pop/ops"
)

// triggerPrincipal is the demo schedule trigger (ordinary K3
// principal: holds a start-grant; revoking it disables fires).
const triggerPrincipal = "trigger:mom-nightly"

// nightlySchedule fires at 02:00 UTC daily.
type nightlySchedule struct{}

func (nightlySchedule) Next(now time.Time) time.Time {
	n := now.UTC()
	next := time.Date(n.Year(), n.Month(), n.Day(), 2, 0, 0, 0, time.UTC)
	if !next.After(n) {
		next = next.Add(24 * time.Hour)
	}
	return next
}

// mailSent is the demo mailer response shape.
type mailSent struct {
	Sent bool `json:"sent"`
}

// mailerCap adapts the configured mailer endpoint (demo userland
// adapter: POST send / GET status+effect id).
type mailerCap struct{}

func (mailerCap) Ref() sdk.CapabilityRef { return sdk.CapabilityRef{ID: "mom.mailer"} }

func (mailerCap) Call(ctx any, conn sdk.Connection, req ops.FollowupInput, id sdk.EffectID) (mailSent, error) {
	body, _ := json.Marshal(map[string]string{"estimate": req.EstimateID, "effect": string(id)})
	resp, err := conn.Do(ctx, sdk.ProviderRequest{Method: "POST", Path: "send", Body: body})
	if err != nil {
		return mailSent{}, err
	}
	if resp.StatusCode >= 300 {
		return mailSent{}, &fx.RetryableError{Err: errors.New("mom: mailer busy")}
	}
	return mailSent{Sent: true}, nil
}

func (mailerCap) Reconcile(ctx any, conn sdk.Connection, req ops.FollowupInput, id sdk.EffectID) (mailSent, sdk.Outcome, error) {
	resp, err := conn.Do(ctx, sdk.ProviderRequest{Method: "GET", Path: "status", Query: map[string]string{"effect": string(id)}})
	if err != nil {
		return mailSent{}, sdk.OutcomeUnknown, err
	}
	if strings.Contains(string(resp.Body), `"sent":true`) {
		return mailSent{Sent: true}, sdk.OutcomeApplied, nil
	}
	return mailSent{}, sdk.OutcomeUnknown, nil
}

func (mailerCap) Classify(err error) sdk.Outcome {
	var re *fx.RetryableError
	if errors.As(err, &re) {
		return sdk.OutcomeNotApplied
	}
	return sdk.OutcomeUnknown
}

// JobRuntime is the bound Class B runtime (client starts/stops
// with the caller: main serves it, tests drive it).
type JobRuntime struct {
	Exec   *execa.Executor
	Client *river.Client[pgx.Tx]
	Grants *fx.GrantStore
	ks     interface{ Close() }
}

// NewJobRuntime binds the followup Job + nightly trigger. ctx
// bounds setup only (the client runs until the caller stops it).
func NewJobRuntime(ctx context.Context, pool *pgxpool.Pool, dsn, mailerURL string) (*JobRuntime, error) {
	if pool == nil || dsn == "" || mailerURL == "" {
		return nil, fmt.Errorf("mom-host: jobs need pool, dsn, and mailer url")
	}
	ks, err := kpgstore.Open(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if err := ks.Migrate(ctx); err != nil {
		ks.Close()
		return nil, err
	}
	m, err := rivermigrate.New(riverpgxv5.New(pool), nil)
	if err != nil {
		ks.Close()
		return nil, err
	}
	if _, err := m.Migrate(ctx, rivermigrate.DirectionUp, nil); err != nil {
		ks.Close()
		return nil, err
	}
	// F-05: Miniapp tables are release-migrated (kernel keeps
	// migrating its own store above; River migrates its own).
	// Refuse clearly on missing/incompatible schema.
	if err := requirePreparedSchema(ctx, pool); err != nil {
		ks.Close()
		return nil, err
	}
	grants, err := fx.NewGrantStore(pool)
	if err != nil {
		ks.Close()
		return nil, err
	}
	// Effect authorization for the trigger principal (the worker
	// executes trigger-started jobs AS the trigger). Tenant-bound
	// (F-01): the demo's single tenant; production provisions
	// per-tenant grants through the same call.
	if err := grants.Grant(ctx, "demo-tenant", triggerPrincipal, "op:estimate.followup", "estimate.followup"); err != nil {
		ks.Close()
		return nil, err
	}
	stores := &minirun.Stores{Idempotency: ks.Idempotency(), Journal: ks.Journal(),
		Receipts: ks.Receipts(), Audit: ks.Sink(), Authz: grants, Atomic: ks}
	driver, err := fx.NewDriver(stores, pool, grants, policy.Default(), retry.Policy{
		MaxAttempts: 4, InitialBackoff: 10 * time.Millisecond, Multiplier: 2, MaxBackoff: 200 * time.Millisecond,
	})
	if err != nil {
		ks.Close()
		return nil, err
	}
	host, err := execb.NewHost(driver, pool, ks.Idempotency(), policy.Default())
	if err != nil {
		ks.Close()
		return nil, err
	}
	hc := &http.Client{Timeout: 10 * time.Second}
	conn, err := fx.NewConn(hc, mailerURL, 1<<20)
	if err != nil {
		ks.Close()
		return nil, err
	}
	if err := execb.BindCapability(host, mailerCap{}, sdk.CapabilityDeclaration{
		Name: "mom.mailer", Kind: sdk.CapabilityMutatingEffect,
		Idempotency: sdk.ProviderIdempotency{Mode: sdk.ProviderHonorsEffectID,
			Scope: "mailer", Retention: sdk.IdempotencyRetention{Kind: sdk.RetentionNeverExpires}},
	}, conn); err != nil {
		ks.Close()
		return nil, err
	}
	if err := execb.BindJob(host, ops.App, execb.JobBinding[ops.FollowupInput]{Ref: ops.FollowupRef,
		Spec: ops.FollowupSpec, Handler: ops.EstimateFollowupHandler}); err != nil {
		ks.Close()
		return nil, err
	}
	worker, err := execb.NewWorker(host, pool)
	if err != nil {
		ks.Close()
		return nil, err
	}
	workers := river.NewWorkers()
	river.AddWorker(workers, worker)
	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Queues:  map[string]river.QueueConfig{"default": {MaxWorkers: 4}},
		Workers: workers,
	})
	if err != nil {
		ks.Close()
		return nil, err
	}
	exec, err := execa.New(execa.Config{Pool: pool, Pol: policy.Default(), App: ops.App,
		Auth: authz.NewStaticPolicy([]authz.Grant{
			{Subject: triggerPrincipal, Object: "op:estimate.followup", Operation: "start"},
		}),
		River: client})
	if err != nil {
		ks.Close()
		return nil, err
	}
	if err := execa.BindJob(exec, ops.FollowupRef, ops.FollowupSpec); err != nil {
		ks.Close()
		return nil, err
	}
	tw, err := execb.NewTriggerWorker(host, exec)
	if err != nil {
		ks.Close()
		return nil, err
	}
	river.AddWorker(workers, tw)
	if err := execb.BindSchedule(host, client, "mom-nightly", "demo-tenant", "estimate.followup",
		nightlySchedule{},
		func(occ string) (any, error) {
			// Demo: re-nudge the seeded draft. Production
			// enumerates due drafts per occurrence.
			return ops.FollowupInput{EstimateID: "e-001"}, nil
		}); err != nil {
		ks.Close()
		return nil, err
	}
	return &JobRuntime{Exec: exec, Client: client, Grants: grants, ks: ks}, nil
}

// Close releases the kernel store (call after Client.Stop).
func (r *JobRuntime) Close() {
	if r != nil && r.ks != nil {
		r.ks.Close()
	}
}
