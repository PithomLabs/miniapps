package execb

// Class C Batch driver (plan AP1-C-01, v3 §12/§7/§20.6): source
// pages → minirun.RunBatch → per-item Task-verb dispatch. The
// driver is a THIN bridge, never an engine:
//
//   - Cursor/item-claim/report authority is minirun.RunBatch +
//     CursorStore (§12.3 names them; no second cursor store).
//   - Step/result authority is the shared SG-1 marker protocol
//     (StepKey with the Record.ID — per-item markers, same code
//     as Jobs; nothing Batch-specific in steps.go).
//   - Source pagination runs INLINE in the worker (bounded by
//     batchMaxPages/Items/Payload — no background scanning, no
//     timers, no second scheduler; the no-second-engine gate pins
//     this structurally).
//   - The source snapshot is the ADAPTER's contract (§12.1): the
//     same batch key replays the same ordered record identities.
//     Resume feeds the SAME materialized list; kernel digest
//     identity refuses silently-changed sources (terminal).
//
// Disposition mapping (BatchWorker.Work):
//   - intake/fp/version gates mirror the Job worker (Start-only
//     ingress; §20.7 hold on skew — same VersionHoldSnooze).
//   - RunBatch nil → ack.
//   - entry/mid-run deny (authz.ErrDenied) → JobSnooze (held;
//     revoked stays held, restore resumes — never burns attempts).
//   - abort wrapping fx.HeldError → JobSnooze (item held past a
//     lease/denial; cursor parked aborted, redelivery resumes).
//   - abort wrapping *sdk.BusinessError → JobCancel (deterministic
//     item bug: the pinned list can never complete — terminal,
//     no attempt burn; operator fixes + starts a new batch key).
//   - digest mismatch → JobCancel (source changed under a pinned
//     run; tripwired by test — see digestMismatch).
//   - BatchCanceled → JobCancel; timeout/conflict/other → transient.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	"github.com/PithomLabs/miniapp-studio/runtime/execa"
	"github.com/PithomLabs/miniapp-studio/runtime/fx"
	sdk "github.com/PithomLabs/miniapp-studio/sdk"
	"github.com/PithomLabs/miniapp-studio/wireschema"
)

// Provisional Batch engine bounds (AP1-C-01; deployment policy
// later — TestBatchBoundsPins forces conscious changes).
const (
	// batchMaxItems caps records per run (kernel refuses more —
	// split the batch, never stream it).
	batchMaxItems = 1000
	// batchMaxPages caps source page reads per run (a source
	// emitting more pages than items allows is pathological).
	batchMaxPages = 1024
	// batchMaxPayloadBytes caps aggregate record JSON per run.
	batchMaxPayloadBytes = 4 << 20
	// batchMaxDuration bounds one RunBatch call (past it, new
	// items stop and redelivery resumes under a fresh deadline).
	batchMaxDuration = 10 * time.Minute
	// batchItemTimeout bounds one item attempt.
	batchItemTimeout = 60 * time.Second
)

// batchNamespace scopes kernel cursors/claims per operation
// (stable, readable, Join-escaped by the kernel).
func batchNamespace(op string) string { return "op:" + op }

// errSourceContract marks deterministic source/materialization
// failures (empty IDs, conflicting fingerprints, bound overruns —
// the pinned input can never run; operator fixes + new key).
var errSourceContract = errors.New("execb: source contract violated")

// BatchBinding[I, Q, T] is the host-side Batch wiring: the typed
// source, the input→query mapping, and the item handler. I is the
// Start input (LogicalKey derives from it); Q is the source
// query; T is the record value.
type BatchBinding[I, Q, T any] struct {
	Ref     sdk.AsyncOperationRef[I]
	Spec    sdk.Spec[I]
	Source  sdk.Source[Q, T]
	QueryOf func(I) Q
	Handler func(sdk.Item, sdk.Record[T]) error
}

// boundBatch is the type-erased Batch binding.
type boundBatch struct {
	spec    anySpec
	decl    sdk.SourceDeclaration
	decode  func(json.RawMessage) (any, error)
	queryOf func(any) (any, error)
	read    func(ctx any, sc sdk.SourceContext, q any, cur sdk.Cursor) ([]any, sdk.Cursor, bool, error)
	handle  func(item sdk.Item, recID string, val any) error
}

// recordOf marshals one erased record value for the kernel item
// payload (single marshal — the driver never re-decodes).
func marshalRecord(v any) ([]byte, error) {
	return json.Marshal(v)
}

// BindBatch registers a Batch operation + its source. Admission
// (v3 §12.1): registry + permission + LogicalKey re-verified;
// the source declaration re-admitted (sdk admitted it at
// registration; the host re-admits the BOUND value — the two may
// differ by operator error, and the bound one is what reads);
// every declared connection must resolve (factory bound via
// BindSourceConn — unresolvable refs refuse here, not mid-run).
func BindBatch[I, Q, T any](h *Host, app *sdk.App, op BatchBinding[I, Q, T]) error {
	if h == nil {
		return fmt.Errorf("execb: host required")
	}
	if op.Ref == nil || op.Handler == nil || op.QueryOf == nil {
		return fmt.Errorf("execb: ref, query, and handler required")
	}
	if op.Source == nil {
		return fmt.Errorf("execb: Batch %q without a source (v3 §12.1)", op.Ref.Name())
	}
	name := op.Ref.Name()
	found := false
	for _, r := range app.Operations() {
		if r.Name == name {
			found = true
			if r.Kind != sdk.OpBatch {
				return fmt.Errorf("execb: %q is %s, not Batch", name, r.Kind)
			}
			if r.Permission != op.Spec.Permission {
				return fmt.Errorf("execb: permission mismatch for %q", name)
			}
		}
	}
	if !found {
		return fmt.Errorf("execb: unregistered Batch %q", name)
	}
	if op.Spec.LogicalKey == nil {
		return fmt.Errorf("execb: Batch %q without LogicalKey", name)
	}
	decl := op.Source.Declaration()
	if err := admitBatchSource(name, decl); err != nil {
		return err
	}
	if h.sourceConns == nil {
		h.sourceConns = map[string]sourceConnFactory{}
	}
	for _, c := range decl.Connections {
		if _, ok := h.sourceConns[c.Name()]; !ok {
			return fmt.Errorf("execb: Batch %q connection %q has no bound factory (BindSourceConn first)", name, c.Name())
		}
	}
	src := op.Source
	qf := op.QueryOf
	hf := op.Handler
	if h.batches == nil {
		h.batches = map[string]boundBatch{}
	}
	inShape, serr := wireschema.Of(reflect.TypeOf((*I)(nil)).Elem())
	if serr != nil {
		return fmt.Errorf("execb: input shape for %q: %v", name, serr)
	}
	h.batches[name] = boundBatch{
		spec: anySpec{permission: op.Spec.Permission, version: op.Spec.Version,
			keyOf: eraseKey[I](name, op.Spec.LogicalKey), uses: op.Spec.Uses, inputShape: inShape},
		decl: decl,
		decode: func(raw json.RawMessage) (any, error) {
			var v I
			if err := json.Unmarshal(raw, &v); err != nil {
				return nil, err
			}
			return v, nil
		},
		queryOf: func(in any) (any, error) {
			typed, ok := in.(I)
			if !ok {
				return nil, fmt.Errorf("execb: input type mismatch for %q", name)
			}
			return qf(typed), nil
		},
		read: func(ctx any, sc sdk.SourceContext, q any, cur sdk.Cursor) ([]any, sdk.Cursor, bool, error) {
			typed, ok := q.(Q)
			if !ok {
				return nil, nil, false, fmt.Errorf("execb: query type mismatch for %q", name)
			}
			page, err := src.Read(ctx, sc, typed, cur)
			if err != nil {
				return nil, nil, false, err
			}
			recs := make([]any, 0, len(page.Records))
			for _, r := range page.Records {
				recs = append(recs, r)
			}
			return recs, page.Next, page.Done, nil
		},
		handle: func(item sdk.Item, recID string, val any) error {
			rec, ok := val.(sdk.Record[T])
			if !ok {
				return fmt.Errorf("execb: record type mismatch for %q", name)
			}
			if rec.ID != recID {
				return fmt.Errorf("execb: record identity drift for %q (%q vs %q)", name, rec.ID, recID)
			}
			return hf(item, rec)
		},
	}
	return nil
}

// admitBatchSource mirrors sdk snapshot admission for the BOUND
// source value (fail-closed, same rules — the bound value is
// what reads, so it is what must prove its declaration).
func admitBatchSource(op string, d sdk.SourceDeclaration) error {
	if d.Name == "" {
		return fmt.Errorf("execb: Batch %q source needs a stable name (v3 §12.1)", op)
	}
	if d.Schema == "" {
		return fmt.Errorf("execb: Batch %q source needs a schema identity (v3 §12.1)", op)
	}
	if d.RecordIdentity == "" {
		return fmt.Errorf("execb: Batch %q source needs record identity semantics (v3 §12.1)", op)
	}
	if d.CursorFormat == "" {
		return fmt.Errorf("execb: Batch %q source needs a cursor format version (v3 §12.1)", op)
	}
	if d.SnapshotSemantics == "" {
		return fmt.Errorf("execb: Batch %q source must state its stable-snapshot guarantee (v3 §12.1)", op)
	}
	for _, c := range d.Connections {
		if c == nil || c.Name() == "" {
			return fmt.Errorf("execb: Batch %q source declares an unnamed connection (v3 §12.1)", op)
		}
	}
	return nil
}

// eraseKey type-erases a LogicalKey func (shared by Job/Batch binds).
func eraseKey[I any](name string, lk func(I) string) func(any) (string, error) {
	return func(in any) (string, error) {
		typed, ok := in.(I)
		if !ok {
			return "", fmt.Errorf("execb: input type mismatch for %q", name)
		}
		k := lk(typed)
		if k == "" {
			return "", fmt.Errorf("execb: empty LogicalKey for %q", name)
		}
		return k, nil
	}
}

// sourceConnFactory resolves one source connection for the
// TRUSTED executing tenant (engine-held credentials live behind
// it; the factory receives only the tenant string — never
// registration state, never payload data).
type sourceConnFactory func(tenant string) (*fx.Conn, error)

// BindSourceConn registers a connection factory under a declared
// name (called before BindBatch for every declared ref).
func BindSourceConn(h *Host, name string, f sourceConnFactory) error {
	if h == nil || name == "" || f == nil {
		return fmt.Errorf("execb: host, connection name, and factory required")
	}
	if h.sourceConns == nil {
		h.sourceConns = map[string]sourceConnFactory{}
	}
	h.sourceConns[name] = f
	return nil
}

// sourceResolver is the runtime's SourceConnResolver (v3 §12):
// per-run, trusted-tenant-bound. It refuses undeclared refs
// (not in the batch's declaration) and unbound names (no
// factory) before any tenant resolution.
type sourceResolver struct {
	host   *Host
	tenant string
	decl   sdk.SourceDeclaration
}

func (s *sourceResolver) ResolveSourceConn(ref sdk.SourceConnectionRef) (sdk.Connection, error) {
	if ref == nil {
		return nil, fmt.Errorf("execb: nil connection ref refused")
	}
	declared := false
	for _, c := range s.decl.Connections {
		if c != nil && c.Name() == ref.Name() {
			declared = true
			break
		}
	}
	if !declared {
		return nil, fmt.Errorf("execb: connection %q not declared by source %q", ref.Name(), s.decl.Name)
	}
	f, ok := s.host.sourceConns[ref.Name()]
	if !ok {
		return nil, fmt.Errorf("execb: connection %q has no bound factory", ref.Name())
	}
	conn, err := f(s.tenant)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, fmt.Errorf("execb: connection %q factory returned nil", ref.Name())
	}
	return conn, nil
}

// BatchWorker executes Batch runs (miniapp.batch kind).
type BatchWorker struct {
	river.WorkerDefaults[execa.BatchArgs]
	host   *Host
	pool   *pgxpool.Pool
	stores *minirun.Stores
}

// NewBatchWorker builds the worker. stores MUST carry Cursors +
// Lifecycle (kernel fails those paths loudly without them); the
// operator builds them from the kernel store alongside the fx
// driver stores.
func NewBatchWorker(host *Host, pool *pgxpool.Pool, stores *minirun.Stores) (*BatchWorker, error) {
	if host == nil || pool == nil || stores == nil {
		return nil, fmt.Errorf("execb: host, pool, and stores required")
	}
	if stores.Cursors == nil {
		return nil, fmt.Errorf("execb: batch stores need Cursors (v3 §12.3 authority)")
	}
	return &BatchWorker{host: host, pool: pool, stores: stores}, nil
}

// Work executes one Batch run: intake/version gates, source
// materialization, RunBatch, disposition mapping.
func (w *BatchWorker) Work(ctx context.Context, job *river.Job[execa.BatchArgs]) error {
	args := job.Args
	var fp, initiatedBy string
	var pinned int
	var shape *string
	err := w.pool.QueryRow(ctx, `SELECT fingerprint, initiated_by, callee_version, input_shape
FROM miniapp_job_intake
WHERE tenant_id = $1 AND operation = $2 AND logical_key = $3`,
		args.Tenant, args.Operation, args.Key).Scan(&fp, &initiatedBy, &pinned, &shape)
	if err != nil {
		return river.JobCancel(fmt.Errorf("execb: no intake for %s/%s (Start-only ingress)", args.Operation, args.Key))
	}
	if fp != args.Fingerprint {
		return river.JobCancel(fmt.Errorf("execb: fingerprint mismatch for %s/%s (forgery or bug)", args.Operation, args.Key))
	}
	// F-01: trusted identity AFTER the intake gate (args.Tenant
	// anchored to a real intake row, not merely claimed).
	ctx = installWorkerIdentity(ctx, args.Tenant, initiatedBy)
	b, ok := w.host.batches[args.Operation]
	if !ok {
		return river.JobCancel(fmt.Errorf("execb: no batch bound for %q", args.Operation))
	}
	if b.spec.version != pinned {
		return river.JobSnooze(VersionHoldSnooze)
	}
	// F-04: same-version input-shape skew HOLDS before decode
	// (deploy-skew semantics; zero items run on reinterpreted
	// bytes). NULL shapes grandfather.
	if hold, _ := inputShapeHold(shape, b.spec.inputShape); hold {
		return river.JobSnooze(VersionHoldSnooze)
	}
	in, err := b.decode(args.Input)
	if err != nil {
		return river.JobCancel(fmt.Errorf("execb: batch input undecodable: %w", err))
	}
	perm := authz.Permission{Subject: initiatedBy, Object: "op:" + args.Operation, Operation: b.spec.permission}
	if err := w.run(ctx, args.Tenant, initiatedBy, perm, args.Operation, args.Key, b, in); err != nil {
		return w.mapRunError(err)
	}
	return nil
}

// mapRunError maps driver outcomes to River dispositions (see the
// package header for the full table).
func (w *BatchWorker) mapRunError(err error) error {
	if errors.Is(err, authz.ErrDenied) {
		return river.JobSnooze(JobSnooze)
	}
	var held *fx.HeldError
	if errors.As(err, &held) {
		return river.JobSnooze(JobSnooze)
	}
	var biz *sdk.BusinessError
	if errors.As(err, &biz) {
		return river.JobCancel(err)
	}
	if digestMismatch(err) {
		return river.JobCancel(err)
	}
	var canceled *minirun.BatchCanceledError
	if errors.As(err, &canceled) {
		return river.JobCancel(err)
	}
	if errors.Is(err, errSourceContract) {
		return river.JobCancel(err)
	}
	return err // timeout/conflict/transient → River redelivery
}

// digestMismatch detects the kernel's resume-identity refusal. It
// is a plain (untyped) kernel error, so detection matches its
// message — TRIPWIRED: TestBatchDigestChangedRefuses asserts the
// cancel mapping, so a kernel rewording fails loudly instead of
// silently remapping to transient.
func digestMismatch(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "digest mismatch") || strings.Contains(msg, "different item list")
}

// run materializes the source snapshot and drives RunBatch.
func (w *BatchWorker) run(ctx context.Context, tenant, principal string, perm authz.Permission, op, key string, b boundBatch, in any) error {
	q, err := b.queryOf(in)
	if err != nil {
		return err
	}
	items, values, err := w.materialize(ctx, tenant, key, b, q)
	if err != nil {
		return err
	}
	// Lazy execution-grant ensure (idempotent, revocation-stable:
	// ON CONFLICT DO NOTHING never touches a revoked row, so an
	// operator revocation holds while absent rows provision).
	// Per-batch-key exact triples are forced: the kernel's
	// BatchPermission names the key, and keys are runtime data —
	// no operator can pre-provision them.
	obj := minirun.BatchObject(tenant, batchNamespace(op), key)
	if _, err := w.pool.Exec(ctx, `INSERT INTO miniapp_effect_grants
(tenant, subject, object, operation, version, revoked_at) VALUES ($1, $2, $3, $4, 1, NULL)
ON CONFLICT DO NOTHING`, tenant, principal, obj, minirun.OpBatchExecute); err != nil {
		return err
	}
	pol := minirun.BatchPolicy{
		MaxItems: batchMaxItems, OnError: minirun.OnErrorAbort,
		Lease: fx.DefaultLeaseTTL, MaxDuration: batchMaxDuration,
		ItemTimeout: batchItemTimeout, MaxPayloadBytes: batchMaxPayloadBytes,
		MaxConcurrency: 1,
	}
	handler := func(hctx minirun.HandlerCtx, it minirun.Item) error {
		val, ok := values[it.ID]
		if !ok {
			return fmt.Errorf("execb: item %q not in materialized snapshot", it.ID)
		}
		recID := it.ID
		item := sdk.NewItemCtx(hctx, tenant, principal, it.ID, sdk.TaskHooks{
			Effect: func(site string, ref sdk.CapabilityRef, rin any) (any, error) {
				return w.host.effect(hctx, op, tenant, principal, perm,
					boundHandler{spec: b.spec}, key, &recID, site, ref, rin)
			},
			Load: func(site string, fn any) ([]byte, error) {
				return w.host.loadVerb(hctx, tenant, op, key, site, &recID, fn)
			},
			Tx: func(site string, fn any) ([]byte, error) {
				return w.host.txVerb(hctx, tenant, principal, op, key, site, &recID, fn)
			},
		})
		return b.handle(item, it.ID, val)
	}
	_, _, err = minirun.RunBatch(ctx, w.stores, tenant, batchNamespace(op), key, items, pol, principal, handler)
	return err
}

// materialize reads every source page INLINE (bounded; no
// background scanning — the no-second-engine gate pins this).
// It enforces §12.2 record rules: non-empty IDs, duplicate-ID
// fingerprint conflicts, and the run bounds.
func (w *BatchWorker) materialize(ctx context.Context, tenant, key string, b boundBatch, q any) ([]minirun.Item, map[string]any, error) {
	sc := sdk.NewSourceContext(tenant, key,
		&sourceResolver{host: w.host, tenant: tenant, decl: b.decl})
	var items []minirun.Item
	values := map[string]any{}
	fps := map[string]string{}
	var payloadBytes int
	var cur sdk.Cursor
	for page := 0; ; page++ {
		if page >= batchMaxPages {
			return nil, nil, fmt.Errorf("%w: %d pages without Done (bound %d)", errSourceContract, page, batchMaxPages)
		}
		recs, next, done, err := b.read(ctx, sc, q, cur)
		if err != nil {
			return nil, nil, err
		}
		for _, r := range recs {
			id, fp, raw, err := recordParts(r)
			if err != nil {
				return nil, nil, err
			}
			if id == "" {
				return nil, nil, fmt.Errorf("%w: empty Record.ID", errSourceContract)
			}
			if prev, dup := fps[id]; dup {
				if prev != fp {
					return nil, nil, fmt.Errorf("%w: Record.ID %q repeated with conflicting content", errSourceContract, id)
				}
				continue // identical duplicate: harmless, keep first
			}
			fps[id] = fp
			payloadBytes += len(raw)
			if len(items)+1 > batchMaxItems {
				return nil, nil, fmt.Errorf("%w: %d records exceed MaxItems %d (split the batch)", errSourceContract, len(items)+1, batchMaxItems)
			}
			if payloadBytes > batchMaxPayloadBytes {
				return nil, nil, fmt.Errorf("%w: payload exceeds %d bytes (split the batch)", errSourceContract, batchMaxPayloadBytes)
			}
			items = append(items, minirun.Item{ID: id, Payload: raw})
			values[id] = r
		}
		if done {
			return items, values, nil
		}
		cur = next
	}
}

// recordParts extracts (ID, value fingerprint, raw JSON) from one
// erased Record[T] via its JSON shape (ID + Value fields —
// recordOfID avoids a second generic instantiation).
func recordParts(r any) (string, string, []byte, error) {
	raw, err := marshalRecord(r)
	if err != nil {
		return "", "", nil, fmt.Errorf("%w: record not serializable: %v", errSourceContract, err)
	}
	var shape struct {
		ID    string          `json:"ID"`
		Value json.RawMessage `json:"Value"`
	}
	if err := json.Unmarshal(raw, &shape); err != nil {
		return "", "", nil, fmt.Errorf("%w: record shape unreadable: %v", errSourceContract, err)
	}
	sum := sha256.Sum256(shape.Value)
	return shape.ID, hex.EncodeToString(sum[:]), raw, nil
}
