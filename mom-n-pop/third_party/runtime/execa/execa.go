// Package execa is the Miniapp-side Class A runtime (plan AP1-A-01,
// v3 §2.1/§5.1/§17): engine-owned transactions for Query/Command.
// It runs IN the Miniapp process (the data plane), composed over
// frozen K1/K2/K3 + pgx. No second authority: identity, authz,
// and the database do what they have always done; this package
// owns ONLY the v3 wiring (tx shape, permission mapping, KeyedBy
// placement, dedup record, bound enforcement, taxonomy).
//
// Lock ordering (global, deadlock-free by construction — each
// invocation holds at most one lock of each kind, always in this
// order): BEGIN → tenant GUC + timeouts (engine setup) →
// identity advisory lock (Command same-key serialization,
// engine-internal) → aggregate advisory lock (KeyedBy; the first
// APPLICATION-VISIBLE op per v3 §4.6) → business reads/writes.
// Single-lock-per-kind means no wait cycle can form.
package execa

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/identity"
	"github.com/PithomLabs/miniapp-studio/runtime/internal/agglock"
	"github.com/PithomLabs/miniapp-studio/runtime/internal/ids"
	"github.com/PithomLabs/miniapp-studio/runtime/internal/pgxadapt"
	"github.com/PithomLabs/miniapp-studio/runtime/internal/tenantctx"
	sdk "github.com/PithomLabs/miniapp-studio/sdk"
	"github.com/PithomLabs/miniapp-studio/sdk/policy"
)

// Outcome taxonomy (v3 §19: definite errors only, never UNKNOWN/
// fencing/cursor internals to business code). Handler errors pass
// through as the definite business result, EXCEPT bound-triggered
// failures, which normalize to ErrTimeout (mapHandlerErr).
var (
	ErrDenied      = errors.New("execa: denied")
	ErrConflict    = errors.New("execa: same key with conflicting input")
	ErrTimeout     = errors.New("execa: transaction bound exceeded")
	ErrUnavailable = errors.New("execa: store unavailable")
	ErrInternal    = errors.New("execa: internal wiring error")
)

// QueryHandler is Miniapp Query logic: read-only, no effects.
type QueryHandler[I, O any] func(ctx sdk.Reader, in I) (O, error)

// CommandHandler is Miniapp Command logic: one atomic transaction.
type CommandHandler[I, O any] func(ctx sdk.Writer, in I) (O, error)

// QueryOp binds a registered Query to its spec + handler.
type QueryOp[I, O any] struct {
	Ref     sdk.SyncOperationRef[I]
	Spec    sdk.Spec[I]
	Handler QueryHandler[I, O]
}

// CommandOp binds a registered Command to its spec + handler.
// The Spec SHOULD be the same literal passed to sdk.Command;
// the executor re-verifies it against the registry (fail-closed
// on mismatch — a hand-built spec never widens authority).
type CommandOp[I, O any] struct {
	Ref     sdk.SyncOperationRef[I]
	Spec    sdk.Spec[I]
	Handler CommandHandler[I, O]
}

// Tenant identity rides t1/identity (K1-anchored ambient identity),
// installed at every trusted ingress/worker boundary. There is
// exactly ONE tenant channel: policies (notably the reference
// GrantStore) read identity.FromContext and deny on absence.
// Miniapp code can read its tenant via TenantFromContext but can
// never install one (no setter is exposed to handlers — the
// writer/reader contexts are executor-built).

// TenantFromContext returns the executor-installed tenant (""
// before ingress resolution — policies must deny on empty).
func TenantFromContext(ctx context.Context) string {
	tenant, _ := tenantctx.Resolve(ctx)
	return tenant
}

// installIdentity attaches the trusted ingress identity. Callers
// pass values they verified (ingress tenant/principal args,
// intake-verified worker args, static trigger bindings) — never
// handler input, never raw job strings.
func installIdentity(ctx context.Context, tenant, principal string) context.Context {
	return tenantctx.Install(ctx, tenant, principal)
}

// Config wires an Executor. Pool is the Miniapp database pool;
// Pol is the R12-validated runtime profile; Auth is the Miniapp's
// K3 policy (static table or store-backed — userland-owned);
// App is the validated sdk registry (dup-checked at build);
// River is the delivery client (optional: nil executors run
// Commands fine but refuse Start with ErrInternal); Deliver
// builds the per-tx signal-delivery hook (optional: nil leaves
// Writers delivery-unbound — Deliver panics loudly).
type Config struct {
	Pool    *pgxpool.Pool
	Pol     policy.Profile
	Auth    authz.Policy
	App     *sdk.App
	River   *river.Client[pgx.Tx]
	Deliver func(tx pgx.Tx, tenant, principal string) sdk.DeliverHook
}

// Executor runs Class A operations. Fail-closed construction:
// any missing piece refuses to boot (no half executor).
type Executor struct {
	pool    *pgxpool.Pool
	pol     policy.Profile
	auth    authz.Policy
	ops     map[string]sdk.Registration
	river   *river.Client[pgx.Tx]
	deliver func(tx pgx.Tx, tenant, principal string) sdk.DeliverHook
	callees map[string]calleeSpec
}

// New validates config + policy and fails closed. R12: no valid
// finite policy ⇒ no executor (this IS the startup refusal).
func New(cfg Config) (*Executor, error) {
	if cfg.Pool == nil {
		return nil, fmt.Errorf("%w: pool required", ErrInternal)
	}
	if err := cfg.Pol.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInternal, err)
	}
	if cfg.Auth == nil {
		return nil, fmt.Errorf("%w: authz policy required (explicit DenyAll if unconfigured)", ErrInternal)
	}
	if cfg.App == nil {
		return nil, fmt.Errorf("%w: app registry required", ErrInternal)
	}
	ops := map[string]sdk.Registration{}
	for _, r := range cfg.App.Operations() {
		ops[r.Name] = r
	}
	return &Executor{pool: cfg.Pool, pol: cfg.Pol, auth: cfg.Auth, ops: ops, river: cfg.River, deliver: cfg.Deliver}, nil
}

// Query invokes a registered Query: RO transaction, no dedup
// record (read-only cannot write one), no KeyedBy (refused).
// Pure ingress-resolved inputs: tenant + principal come from the
// trusted binding, never the payload.
func InvokeQuery[I, O any](ctx context.Context, e *Executor, op QueryOp[I, O], tenant, principal string, in I) (O, error) {
	var zero O
	reg, err := e.checkOp(op.Ref, op.Spec.Permission, sdk.OpQuery)
	if err != nil {
		return zero, err
	}
	_ = reg
	if op.Spec.KeyedBy != nil {
		return zero, fmt.Errorf("%w: KeyedBy on Query (v3 §4.6)", ErrInternal)
	}
	if op.Handler == nil {
		return zero, fmt.Errorf("%w: nil Query handler", ErrInternal)
	}
	if err := checkIngress(tenant, principal); err != nil {
		return zero, err
	}
	if _, verr := tenantctx.VerifyInstall(ctx, tenant); verr != nil {
		return zero, fmt.Errorf("%w: %v", ErrDenied, verr)
	}
	ctx = installIdentity(ctx, tenant, principal)
	if err := authz.Check(ctx, e.auth, permission(principal, op.Ref.Name(), op.Spec.Permission)); err != nil {
		return zero, mapAuthz(err)
	}
	ctx, cancel := context.WithTimeout(ctx, e.pol.ClassATxDefault)
	defer cancel()
	tx, err := e.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return zero, timeoutOr(ctx, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := setupTx(ctx, tx, e.pol, tenant); err != nil {
		return zero, timeoutOr(ctx, err)
	}
	now, err := txTime(ctx, tx)
	if err != nil {
		return zero, timeoutOr(ctx, err)
	}
	out, err := op.Handler(sdk.NewReader(ctx, pgxadapt.New(tx), now), in)
	if err != nil {
		return zero, mapHandlerErr(ctx, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return zero, timeoutOr(ctx, err)
	}
	return out, nil
}

// Command invokes a registered Command: RW transaction, KeyedBy
// serialization, atomic business write + logical-result record,
// same-key convergence + conflict rejection (v3 §2.1/§4.4).
func InvokeCommand[I, O any](ctx context.Context, e *Executor, op CommandOp[I, O], tenant, principal string, in I) (O, error) {
	var zero O
	reg, err := e.checkOp(op.Ref, op.Spec.Permission, sdk.OpCommand)
	if err != nil {
		return zero, err
	}
	_ = reg
	if op.Spec.LogicalKey == nil {
		return zero, fmt.Errorf("%w: Command without LogicalKey", ErrInternal)
	}
	if op.Handler == nil {
		return zero, fmt.Errorf("%w: nil Command handler", ErrInternal)
	}
	if err := checkIngress(tenant, principal); err != nil {
		return zero, err
	}
	key := op.Spec.LogicalKey(in)
	if key == "" {
		return zero, fmt.Errorf("%w: empty LogicalKey", ErrInternal)
	}
	fp, err := fingerprint(op.Ref.Name(), in)
	if err != nil {
		return zero, fmt.Errorf("%w: input not fingerprintable: %v", ErrInternal, err)
	}
	if _, verr := tenantctx.VerifyInstall(ctx, tenant); verr != nil {
		return zero, fmt.Errorf("%w: %v", ErrDenied, verr)
	}
	ctx = installIdentity(ctx, tenant, principal)
	if err := authz.Check(ctx, e.auth, permission(principal, op.Ref.Name(), op.Spec.Permission)); err != nil {
		return zero, mapAuthz(err)
	}
	ctx, cancel := context.WithTimeout(ctx, e.pol.ClassATxDefault)
	defer cancel()
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return zero, timeoutOr(ctx, err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(ctx)
		}
	}()
	if err := setupTx(ctx, tx, e.pol, tenant); err != nil {
		return zero, timeoutOr(ctx, err)
	}
	// Identity lock (engine-internal): serializes same-key Commands
	// so check-then-insert converges instead of racing. Xact-scoped
	// (released at commit/rollback). Components join with \x1f
	// (NUL is unrepresentable in PG text): residual join ambiguity
	// can only ever OVER-serialize (safe direction per v3 §20.10 —
	// never breaks isolation).
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1), hashtext($2))`,
		"miniapp.command:\x1f"+tenant+"\x1f"+op.Ref.Name(), key); err != nil {
		return zero, timeoutOr(ctx, err)
	}
	// Aggregate lock (first APPLICATION-VISIBLE op, v3 §4.6;
	// shared agglock package — identical strings or cross-class
	// serialization silently splits).
	if op.Spec.KeyedBy != nil {
		agg := op.Spec.KeyedBy(in)
		if agg.Type == "" || agg.ID == "" {
			return zero, fmt.Errorf("%w: empty aggregate", ErrInternal)
		}
		if err := agglock.Lock(ctx, tx, tenant, agg.Type, agg.ID); err != nil {
			return zero, timeoutOr(ctx, err)
		}
	}
	now, err := txTime(ctx, tx)
	if err != nil {
		return zero, timeoutOr(ctx, err)
	}
	// Dedup read (under the identity lock — no race): same key +
	// same fingerprint returns the recorded result WITHOUT running
	// the handler; same key + conflicting fingerprint rejects.
	var recorded []byte
	var storedFp string
	err = tx.QueryRow(ctx, `SELECT input_fingerprint, result FROM miniapp_command_results
WHERE tenant_id = $1 AND operation = $2 AND logical_key = $3`,
		tenant, op.Ref.Name(), key).Scan(&storedFp, &recorded)
	switch {
	case err == nil:
		if storedFp != fp {
			return zero, fmt.Errorf("%w: %s/%s", ErrConflict, op.Ref.Name(), key)
		}
		var out O
		if err := json.Unmarshal(recorded, &out); err != nil {
			return zero, fmt.Errorf("%w: recorded result undecodable: %v", ErrInternal, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return zero, timeoutOr(ctx, err)
		}
		committed = true
		return out, nil
	case errors.Is(err, pgx.ErrNoRows):
		// New key: execute.
	default:
		return zero, timeoutOr(ctx, err)
	}
	w := sdk.NewWriter(ctx, pgxadapt.New(tx), now)
	sdk.BindExecution(w, e.StartHook(tenant, principal, op.Ref.Name(), key))
	if e.deliver != nil {
		sdk.BindDelivery(w, e.deliver(tx, tenant, principal))
	}
	out, err := op.Handler(w, in)
	if err != nil {
		return zero, mapHandlerErr(ctx, err)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return zero, fmt.Errorf("%w: result not serializable: %v", ErrInternal, err)
	}
	if int64(len(raw)) > e.pol.MaxResultBytes {
		return zero, fmt.Errorf("%w: result %d bytes exceeds %d", ErrInternal, len(raw), e.pol.MaxResultBytes)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO miniapp_command_results
(tenant_id, operation, logical_key, input_fingerprint, result) VALUES ($1, $2, $3, $4, $5)`,
		tenant, op.Ref.Name(), key, fp, raw); err != nil {
		return zero, timeoutOr(ctx, err)
	}
	if err := tx.Commit(ctx); err != nil {
		// Ambiguous commit (v3 §2.1): NEVER assume rollback.
		// Reconcile by the stable identity on a fresh connection;
		// commit-won returns the recorded result as SUCCESS.
		recorded, rerr := e.reconcile(ctx, tenant, op.Ref.Name(), key, fp, err)
		if rerr != nil {
			return zero, rerr
		}
		var out O
		if uerr := json.Unmarshal(recorded, &out); uerr != nil {
			return zero, fmt.Errorf("%w: recorded result undecodable: %v", ErrInternal, uerr)
		}
		return out, nil
	}
	committed = true
	return out, nil
}

// reconcile resolves a failed/ambiguous commit (v3 §2.1): the row
// is either durably present (commit won → recorded bytes) or
// absent (report the original failure). Timeout is not proof of
// rollback — only the fresh read decides.
func (e *Executor) reconcile(ctx context.Context, tenant, op, key, fp string, commitErr error) ([]byte, error) {
	rctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var recorded []byte
	var storedFp string
	err := e.pool.QueryRow(rctx, `SELECT input_fingerprint, result FROM miniapp_command_results
WHERE tenant_id = $1 AND operation = $2 AND logical_key = $3`, tenant, op, key).Scan(&storedFp, &recorded)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, timeoutOr(ctx, commitErr)
		}
		return nil, fmt.Errorf("%w: reconcile read failed: %v", ErrUnavailable, err)
	}
	if storedFp != fp {
		return nil, fmt.Errorf("%w: %s/%s", ErrConflict, op, key)
	}
	return recorded, nil
}

// checkOp verifies the ref is registered with the expected kind
// and that the caller-passed Permission matches the registry
// (a hand-built spec never widens authority).
func (e *Executor) checkOp(ref interface {
	Name() string
}, perm string, kind sdk.OpKind,
) (sdk.Registration, error) {
	if ref == nil {
		return sdk.Registration{}, fmt.Errorf("%w: nil operation ref", ErrInternal)
	}
	reg, ok := e.ops[ref.Name()]
	if !ok {
		return sdk.Registration{}, fmt.Errorf("%w: unregistered operation %q", ErrInternal, ref.Name())
	}
	if reg.Kind != kind {
		return sdk.Registration{}, fmt.Errorf("%w: %q is %s, not %s", ErrInternal, ref.Name(), reg.Kind, kind)
	}
	if reg.Permission != perm {
		return sdk.Registration{}, fmt.Errorf("%w: permission mismatch for %q", ErrInternal, ref.Name())
	}
	return reg, nil
}

// permission maps (principal, op, spec.Permission) onto K3.
// Tenant scoping lives in the POLICY (via t1/identity ambient
// tenant) — K3 Permission has no tenant field by kernel design.
func permission(principal, op, perm string) authz.Permission {
	return authz.Permission{Subject: principal, Object: "op:" + op, Operation: perm}
}

// mapAuthz preserves the K3 denied-vs-sick distinction (a store
// outage mislabeled "denied" would hide the outage).
func mapAuthz(err error) error {
	if errors.Is(err, authz.ErrDenied) {
		return fmt.Errorf("%w: %v", ErrDenied, err)
	}
	return fmt.Errorf("%w: authz failure: %v", ErrUnavailable, err)
}

// mapHandlerErr normalizes bound-triggered handler failures to
// ErrTimeout (the bound is engine-enforced — callers must not
// parse PG error strings). Everything else passes through as the
// definite business error. Positive evidence only: SQLSTATE 57014
// (statement timeout), 55P03 (lock timeout), context deadline,
// or the ctx already expired. 55P03 maps here (not a separate
// Busy) because the lock bound IS a policy bound; callers treat
// ErrTimeout as safely retryable-with-same-key.
func mapHandlerErr(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("%w: %v", ErrTimeout, err)
	}
	s := err.Error()
	if strings.Contains(s, "57014") || strings.Contains(s, "55P03") ||
		strings.Contains(s, "statement timeout") || strings.Contains(s, "lock timeout") ||
		strings.Contains(s, "context deadline exceeded") {
		return fmt.Errorf("%w: %v", ErrTimeout, err)
	}
	return err
}

func checkIngress(tenant, principal string) error {
	if tenant == "" || principal == "" {
		return fmt.Errorf("%w: tenant and principal required (ingress contract)", ErrInternal)
	}
	id := identity.Identity{ID: principal, Name: principal}
	if err := id.Validate(); err != nil {
		return fmt.Errorf("%w: bad principal: %v", ErrInternal, err)
	}
	return nil
}

// setupTx applies engine setup INSIDE the tx, before any lock or
// handler work: timeouts, then tenant context (O3 order: tenant
// context precedes the advisory locks so the lock namespace is
// never wrong).
func setupTx(ctx context.Context, tx pgx.Tx, pol policy.Profile, tenant string) error {
	if _, err := tx.Exec(ctx, `SELECT set_config('statement_timeout', $1, true)`,
		fmt.Sprintf("%dms", pol.ClassAStatementMax.Milliseconds())); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true)`,
		fmt.Sprintf("%dms", pol.ClassALockMax.Milliseconds())); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenant); err != nil {
		return err
	}
	return nil
}

// txTime captures authoritative transaction time once per tx.
func txTime(ctx context.Context, tx pgx.Tx) (t time.Time, err error) {
	err = tx.QueryRow(ctx, `SELECT now()`).Scan(&t)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

// fingerprint renders the canonical input fingerprint: operation
// name (schema scope) + deterministic JSON bytes. encoding/json is
// deterministic for a fixed Go type (sorted map keys, shortest
// floats); a type change across deploys alters bytes → same-key
// conflict-reject (fail-closed on schema drift, never silent
// attach). NOT cross-language canonical — same-deployment
// stability is the proven property (documented, not overclaimed).
func fingerprint(op string, in any) (string, error) {
	raw, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	return ids.InputFingerprint("op:"+op, raw), nil
}

func timeoutOr(ctx context.Context, err error) error {
	if ctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("%w: %v", ErrTimeout, err)
	}
	if err != nil && isConnErr(err) {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return nil
}

func isConnErr(err error) bool {
	s := err.Error()
	for _, sub := range []string{"connection refused", "connection reset", "broken pipe",
		"no connection", "dial ", "timeout", "too many clients", "terminating connection",
		"connection closed", "EOF"} {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
