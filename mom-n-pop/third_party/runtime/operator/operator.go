// Package operator implements the T-150 operator surface (v3 §15):
// Explain, ListHeld, Resolve, Redrive, Cancel, ContractCheck,
// ContractDiff over the SAME authorities as execution (no parallel
// control system), every action tenant-scoped (where the work is
// tenant-scoped), role-scoped, attributed, and audited.
//
// PLACEMENT (boundary-forced, not incidental): this package lives
// in runtime/ because the policy gate forbids riverqueue imports
// outside t1/river (boundary/engine-direct) and Redrive/Cancel
// REQUIRE River job operations (retry/cancel by ID) — root-owned
// code cannot legally touch them. runtime/ is gate-exempt and
// already River-integrated. Serving is CLI-first
// (runtime/cmd/studio-op + Taskfile op:* tasks — zero-CLI
// compliant); MCP/server serving is a deferred follow-up (it
// needs an operator RPC seam, not an authority invention).
//
// HOSTLESS BY DESIGN: the operator holds no host bindings (it
// runs disconnected, from any process with DB access). It never
// judges version servability (that's the in-process sweep's job);
// Redrive enqueues and lets the fleet route (wrong-deploy
// consumes back off self-healing; the right deploy serves).
//
// TRUSTED TENANT DISCIPLINE (§20.9): every tenant-scoped action
// takes the tenant as an explicit trusted parameter (the CLI
// passes the authenticated tenant; there are NO payload tenant
// fields anywhere in this API — structurally immune to tenant
// smuggling). Reference resolution (exec refs, job rows)
// verifies row-tenant == trusted tenant (mismatch denies).
// ContractCheck/ContractDiff are CODE-scoped (per §20.9's suite
// they carry no tenant isolation requirement); ContractDiff
// still REQUIRES a tenant for affected-work listing (fail-closed
// — platform-wide work listing is refused).
//
// OUTPUT DISCIPLINE (D-OP1, A16 by construction): Explain and
// ListHeld emit identities + engine errors + counts/shapes —
// NEVER raw business bytes (no inputs/outputs/payloads/args).
// "Last progress" is step names + statuses + attempts + byte
// counts. Secrets cannot appear because the fields that could
// carry them are never selected.
package operator

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/PithomLabs/miniapp-studio/kernel/audit"
	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	kpgstore "github.com/PithomLabs/miniapp-studio/kernel/pgstore"
	"github.com/PithomLabs/miniapp-studio/runtime/execa"
	tdurable "github.com/PithomLabs/miniapp-studio/t1/durable"
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
)

// Operator is the T-150 action surface (hostless — see package doc).
type Operator struct {
	pool  *pgxpool.Pool
	auth  authz.Policy
	ks    *kpgstore.Store
	t1    *tdurable.PGStore
	t1rt  *tdurable.Runtime
	river *river.Client[pgx.Tx]
}

// Config builds an Operator. Pool reaches the Miniapp database;
// Auth is the operator ROLE policy (static, deploy-configured —
// separate from business Permissions). The River client is built
// internally (insert-only — redrive/cancel job operations; the
// fleet's fenced/unfenced clients consume).
type Config struct {
	Pool *pgxpool.Pool
	Auth authz.Policy
}

// stubWorker satisfies River's kind validation on the
// insert-only client (never runs — the client never Starts;
// consumption belongs to the fleet's workers).
type stubWorker[T river.JobArgs] struct {
	river.WorkerDefaults[T]
}

func (stubWorker[T]) Work(ctx context.Context, job *river.Job[T]) error {
	return fmt.Errorf("operator: stub worker never runs (kind validation only)")
}

// New validates + wires (fail-closed construction — any missing
// piece refuses to boot, like the executors).
func New(ctx context.Context, cfg Config) (*Operator, error) {
	if cfg.Pool == nil {
		return nil, fmt.Errorf("operator: pool required")
	}
	if cfg.Auth == nil {
		return nil, fmt.Errorf("operator: role policy required (explicit DenyAll if unconfigured)")
	}
	workers := river.NewWorkers()
	river.AddWorker(workers, stubWorker[t1river.ResumeArgs]{})
	river.AddWorker(workers, stubWorker[execa.JobArgs]{})
	river.AddWorker(workers, stubWorker[execa.BatchArgs]{})
	client, err := river.NewClient(riverpgxv5.New(cfg.Pool), &river.Config{Workers: workers})
	if err != nil {
		return nil, fmt.Errorf("operator: river client: %w", err)
	}
	ks, err := kpgstore.Open(ctx, cfg.Pool.Config().ConnString())
	if err != nil {
		return nil, fmt.Errorf("operator: kernel store: %w", err)
	}
	t1store, err := tdurable.NewPGStore(cfg.Pool)
	if err != nil {
		ks.Close()
		return nil, fmt.Errorf("operator: t1 store: %w", err)
	}
	// T1 runtime WITHOUT definitions: Cancel touches no defs
	// (GetWorkflow + supervised CAS + audit — verified). Any
	// def-needing call fails loud (unknown kind), never silently.
	t1rt, err := tdurable.NewRuntime(tdurable.Config{Store: t1store,
		Claims: ks.Idempotency(), Audit: ks.Sink(), Receipts: ks.Receipts(),
		ClaimTTL: time.Second, EnqueueResume: func(ctx context.Context, tenant, id string) error {
			return fmt.Errorf("operator: runtime drives nothing (definitionless)")
		}})
	if err != nil {
		ks.Close()
		return nil, fmt.Errorf("operator: t1 runtime: %w", err)
	}
	return &Operator{pool: cfg.Pool, auth: cfg.Auth, ks: ks,
		t1: t1store, t1rt: t1rt, river: client}, nil
}

// Close releases operator-owned handles (not the pool/client).
func (o *Operator) Close() { o.ks.Close() }

// authorize enforces the operator role policy (separate from
// business Permissions — Subject is the operator actor,
// Object is fixed "operator", Operation is the action verb).
func (o *Operator) authorize(ctx context.Context, actor, action string) error {
	if strings.TrimSpace(actor) == "" {
		return fmt.Errorf("operator: actor required (unattributed actions never act)")
	}
	if err := authz.Check(ctx, o.auth, authz.Permission{
		Subject: actor, Object: "operator", Operation: action}); err != nil {
		return fmt.Errorf("operator: denied: %w", err)
	}
	return nil
}

// audit appends the immutable action record (kernel_audit_events
// is append-only — no UPDATE path exists, structurally).
func (o *Operator) audit(ctx context.Context, tenant, actor, action, outcome, object string, details map[string]string) {
	if details == nil {
		details = map[string]string{}
	}
	_ = o.ks.Sink().Append(ctx, audit.Event{Tenant: tenant, Actor: actor,
		Action: "op." + action, Outcome: outcome, Object: object, Details: details})
}

// target resolves an execution locator to (op, key): exec refs
// ("v1:...") via the resolution table, else literal "op/key".
// The row MUST belong to the trusted tenant (mismatch denies —
// the A15 core: references never cross tenant boundaries).
func (o *Operator) target(ctx context.Context, tenant, locator string) (op, key string, err error) {
	if strings.HasPrefix(locator, "v1:") {
		var rowTenant string
		err := o.pool.QueryRow(ctx, `SELECT tenant_id, operation, logical_key
FROM miniapp_exec_refs WHERE exec_ref = $1`, locator).Scan(&rowTenant, &op, &key)
		if err != nil {
			return "", "", fmt.Errorf("operator: unknown execution ref")
		}
		if rowTenant != tenant {
			return "", "", fmt.Errorf("operator: denied (reference belongs to another tenant)")
		}
		return op, key, nil
	}
	parts := strings.SplitN(locator, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("operator: locator %q (want v1:<ref> or op/key)", locator)
	}
	// Literal form: verify the intake row exists AND belongs to
	// the trusted tenant (no existence oracle across tenants —
	// unknown and foreign are indistinguishable).
	var one int
	err = o.pool.QueryRow(ctx, `SELECT 1 FROM miniapp_job_intake
WHERE tenant_id = $1 AND operation = $2 AND logical_key = $3`,
		tenant, parts[0], parts[1]).Scan(&one)
	if err != nil {
		return "", "", fmt.Errorf("operator: unknown execution %q", locator)
	}
	return parts[0], parts[1], nil
}

// stores builds the minirun bundle for journal actions.
func (o *Operator) stores() *minirun.Stores {
	return &minirun.Stores{Idempotency: o.ks.Idempotency(), Journal: o.ks.Journal(),
		Receipts: o.ks.Receipts(), Audit: o.ks.Sink(), Authz: o.auth, Atomic: o.ks}
}
