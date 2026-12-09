package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Run statuses (P4-owned vocabulary; stored opaquely by P3).
const (
	RunPending    = "pending"
	RunRunning    = "running"
	RunSucceeded  = "succeeded"
	RunFailed     = "failed"
	RunDeadLetter = "dead_letter"
)

// P4 Core extensions (D-P4-02..07): lifecycle updates the P3
// create/read surface deliberately omitted. All methods are
// tenant-first; zero rows means missing/foreign (NotFound). Outcome
// recording is never closed-guarded: audit must land even if the
// conversation sealed mid-flight (CompleteToolCall precedent).

// UpdateAgentRun sets a run's status, usage, and stop reason
// (heartbeats updated_at). No transition guard: workers own the
// lifecycle; replay re-drives rows through dispatch.
func (s *Store) UpdateAgentRun(ctx context.Context, tenantID, id, status string, usage []byte, stopReason string) error {
	if len(usage) == 0 {
		usage = []byte("{}")
	}
	tag, err := s.db.Exec(ctx, `UPDATE agent_runs SET status = $1,
		usage = $2, stop_reason = $3, updated_at = $4
		WHERE id = $5 AND tenant_id = $6`,
		status, usage, stopReason, nowUTC(), id, tenantID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetAttemptOutcome records one attempt's outcome.
func (s *Store) SetAttemptOutcome(ctx context.Context, tenantID, id, outcome string) error {
	tag, err := s.db.Exec(ctx, `UPDATE run_attempts SET outcome = $1,
		updated_at = $2 WHERE id = $3 AND tenant_id = $4`,
		outcome, nowUTC(), id, tenantID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchRun heartbeats a run and (re)arms its lease. A nil lease clears
// it. Workers call this on progress; sweep.stuck reaps expired leases.
func (s *Store) TouchRun(ctx context.Context, tenantID, id string, leaseUntil *time.Time) error {
	var lu any
	if leaseUntil != nil {
		t := leaseUntil.UTC()
		lu = t
	}
	tag, err := s.db.Exec(ctx, `UPDATE agent_runs SET updated_at = $1,
		lease_until = $2 WHERE id = $3 AND tenant_id = $4`,
		nowUTC(), lu, id, tenantID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListStaleRuns returns IDs of live runs whose lease expired before
// now, oldest first, capped at limit. Tenant-scoped; sweep input.
func (s *Store) ListStaleRuns(ctx context.Context, tenantID string, now time.Time, limit int) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT id FROM agent_runs
		WHERE tenant_id = $1 AND status IN ('pending', 'running')
		AND lease_until IS NOT NULL AND lease_until < $2
		ORDER BY lease_until LIMIT $3`, tenantID, now.UTC(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// GetEffect reads one effect by ID; cross-tenant is NotFound.
func (s *Store) GetEffect(ctx context.Context, tenantID, id string) (*Effect, error) {
	e := &Effect{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, conversation_id, kind,
		idempotency_key, generation, status, outcome_ref, subject_type,
		subject_id, created_at, updated_at
		FROM effects WHERE id = $1 AND tenant_id = $2`, id, tenantID).Scan(
		&e.ID, &e.TenantID, &e.ConversationID, &e.Kind, &e.IdempotencyKey,
		&e.Generation, &e.Status, &e.OutcomeRef, &e.SubjectType,
		&e.SubjectID, &e.CreatedAt, &e.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return e, nil
}

// TryAuthorizeEffect moves one effect pending -> authorized exactly
// once (conditional update: concurrent authorizers converge, single
// winner). Returns firstAuth=true only to the winner; repeats reload
// the current row. Runs inside the caller's tx when bound.
func (s *Store) TryAuthorizeEffect(ctx context.Context, tenantID, id string) (firstAuth bool, current *Effect, err error) {
	tag, err := s.db.Exec(ctx, `UPDATE effects SET status = 'authorized',
		updated_at = $1 WHERE id = $2 AND tenant_id = $3 AND status = 'pending'`,
		nowUTC(), id, tenantID)
	if err != nil {
		return false, nil, err
	}
	current, err = s.GetEffect(ctx, tenantID, id)
	if err != nil {
		return false, nil, err
	}
	return tag.RowsAffected() == 1, current, nil
}

// AttachEffectSubject names the domain row an effect acts on (first
// writer wins: a set subject is immutable — re-pointing would fork an
// authorized execution's meaning). Cross-tenant is NotFound.
func (s *Store) AttachEffectSubject(ctx context.Context, tenantID, id, subjectType, subjectID string) error {
	tag, err := s.db.Exec(ctx, `UPDATE effects SET subject_type = $1,
		subject_id = $2, updated_at = $3
		WHERE id = $4 AND tenant_id = $5 AND subject_type = '' AND subject_id = ''`,
		subjectType, subjectID, nowUTC(), id, tenantID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	cur, err := s.GetEffect(ctx, tenantID, id)
	if err != nil {
		return err
	}
	if cur.SubjectType != "" {
		return ErrAlreadyExists
	}
	return ErrNotFound
}

// SetEffectOutcome records an effect's terminal/progress outcome. The
// status must belong to the A-12 closed set (enforced by schema CHECK).
func (s *Store) SetEffectOutcome(ctx context.Context, tenantID, id, status, outcomeRef string) error {
	tag, err := s.db.Exec(ctx, `UPDATE effects SET status = $1,
		outcome_ref = $2, updated_at = $3
		WHERE id = $4 AND tenant_id = $5`,
		status, outcomeRef, nowUTC(), id, tenantID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetNotificationOutcome records a delivery attempt: status +
// provider ref, attempts incremented atomically.
func (s *Store) SetNotificationOutcome(ctx context.Context, tenantID, id, status, providerRef string) error {
	tag, err := s.db.Exec(ctx, `UPDATE notifications SET status = $1,
		provider_ref = $2, attempts = attempts + 1, updated_at = $3
		WHERE id = $4 AND tenant_id = $5`,
		status, providerRef, nowUTC(), id, tenantID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetBookingStatus moves a booking through hold/confirm/expiry/cancel
// (A-12 closed set, schema-enforced) and records the provider ref.
func (s *Store) SetBookingStatus(ctx context.Context, tenantID, id, status, providerRef string) error {
	tag, err := s.db.Exec(ctx, `UPDATE bookings SET status = $1,
		provider_ref = $2, updated_at = $3
		WHERE id = $4 AND tenant_id = $5`,
		status, providerRef, nowUTC(), id, tenantID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// GetNotification reads one notification; cross-tenant is NotFound.
func (s *Store) GetNotification(ctx context.Context, tenantID, id string) (*Notification, error) {
	n := &Notification{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, dest, body_digest,
		status, provider_ref, attempts, created_at, updated_at
		FROM notifications WHERE id = $1 AND tenant_id = $2`,
		id, tenantID).Scan(
		&n.ID, &n.TenantID, &n.Dest, &n.BodyDigest, &n.Status,
		&n.ProviderRef, &n.Attempts, &n.CreatedAt, &n.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return n, nil
}

// CreateNextAttempt records the next numbered attempt of a run,
// computing n = max+1. Retries the number on unique collision (two
// workers racing the same run converge; at most 3 tries, then the
// collision error propagates for River retry).
func (s *Store) CreateNextAttempt(ctx context.Context, tenantID, id, runID string) (*RunAttempt, error) {
	for range 3 {
		var n int
		err := s.db.QueryRow(ctx, `SELECT COALESCE(MAX(n), 0) + 1
			FROM run_attempts WHERE tenant_id = $1 AND run_id = $2`,
			tenantID, runID).Scan(&n)
		if err != nil {
			return nil, err
		}
		a, err := s.CreateRunAttempt(ctx, tenantID, fmt.Sprintf("%s_n%d", id, n), runID, n)
		if err == nil {
			return a, nil
		}
		if !isUnique(err) {
			return nil, err
		}
	}
	return nil, fmt.Errorf("store: attempt numbering contention on run %s", runID)
}

// CompleteToolCallOnce attaches outcome + receipt iff the call is still
// open (outcome ”). Returns applied=false with the converged row when
// a previous callback already decided it: first writer wins, repeats
// converge, conflicting outcomes never overwrite. Cross-tenant is
// NotFound.
func (s *Store) CompleteToolCallOnce(ctx context.Context, tenantID, id, outcome, receiptID string) (applied bool, existing *ToolCall, err error) {
	tag, err := s.db.Exec(ctx, `UPDATE tool_calls SET outcome = $1,
		receipt_id = NULLIF($2, ''), updated_at = $3
		WHERE id = $4 AND tenant_id = $5 AND outcome = ''`,
		outcome, receiptID, nowUTC(), id, tenantID)
	if err != nil {
		return false, nil, err
	}
	if tag.RowsAffected() == 1 {
		existing, err = s.getToolCall(ctx, tenantID, id)
		return true, existing, err
	}
	existing, err = s.getToolCall(ctx, tenantID, id)
	if err != nil {
		return false, nil, err
	}
	return false, existing, nil
}

// getToolCall reads one tool call by ID; cross-tenant is NotFound.
func (s *Store) getToolCall(ctx context.Context, tenantID, id string) (*ToolCall, error) {
	c := &ToolCall{}
	var receipt *string
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, run_id, tool,
		envelope, outcome, receipt_id, created_at, updated_at
		FROM tool_calls WHERE id = $1 AND tenant_id = $2`,
		id, tenantID).Scan(
		&c.ID, &c.TenantID, &c.RunID, &c.Tool, &c.Envelope,
		&c.Outcome, &receipt, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	if receipt != nil {
		c.ReceiptID = *receipt
	}
	return c, nil
}

// ListUnknownEffects returns IDs of effects stuck UNKNOWN since
// before cutoff, oldest first, capped. Tenant-scoped; sweep input.
func (s *Store) ListUnknownEffects(ctx context.Context, tenantID string, before time.Time, limit int) ([]string, error) {
	return s.listStuckByStatus(ctx, "effects", tenantID, EffectUnknown, before, limit)
}

// ListUnknownNotifications returns IDs of notifications stuck UNKNOWN
// since before cutoff, oldest first, capped. Tenant-scoped.
func (s *Store) ListUnknownNotifications(ctx context.Context, tenantID string, before time.Time, limit int) ([]string, error) {
	return s.listStuckByStatus(ctx, "notifications", tenantID, "unknown", before, limit)
}

// ListStuckNotifications returns IDs of notifications stuck QUEUED
// since before cutoff (retryable sender failures whose jobs died),
// oldest first, capped. Tenant-scoped; sweep input. The sweep
// subjects only those with expired undecided K6 claims to
// provider-evidence reconciliation; live claims stay with their
// holder. Queued is ambiguous (send may have run), so recovery is
// evidence-gated, never blind.
func (s *Store) ListStuckNotifications(ctx context.Context, tenantID string, before time.Time, limit int) ([]string, error) {
	return s.listStuckByStatus(ctx, "notifications", tenantID, "queued", before, limit)
}

func (s *Store) listStuckByStatus(ctx context.Context, table, tenantID, status string, before time.Time, limit int) ([]string, error) {
	if table != "effects" && table != "notifications" {
		return nil, errors.New("store: stuck-list table not allowlisted")
	}
	rows, err := s.db.Query(ctx, `SELECT id FROM `+table+`
		WHERE tenant_id = $1 AND status = $2 AND updated_at < $3
		ORDER BY updated_at LIMIT $4`, tenantID, status, before.UTC(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// Reconcile evidence types (the evaluation column vocabulary).
const (
	// ReconcileApplied: provider confirmed it applied the operation.
	ReconcileApplied = "applied"
	// ReconcileTerminal: provider terminally refused it.
	ReconcileTerminal = "terminal"
	// ReconcileStaleRefused: stale subject confirmed not re-executable
	// (provider absent + quiescence + stale generation, or recovery
	// budget exhausted while stale). Terminal without execution.
	ReconcileStaleRefused = "stale-refused"
	// ReconcileRecoveryExhausted: recovery backstop hit — too many
	// recorded evaluations without resolution. Terminal failed with
	// history instead of churning forever.
	ReconcileRecoveryExhausted = "recovery-exhausted"
	// ReconcileRefused: evidence evaluated to refusal (no authorization).
	ReconcileRefused = "refused"
	// ReconcileAuthorizedRetry: evidence authorizes one re-execution;
	// the ONLY record that unlocks adopt-then-execute in workers.
	ReconcileAuthorizedRetry = "authorized-retry"
)

// ReconcileRecord is one persisted reconcile evaluation.
type ReconcileRecord struct {
	ID           string
	TenantID     string
	SubjectType  string
	SubjectID    string
	Provider     string
	OpKey        string
	EvidenceType string
	Transcript   string
	Evaluation   string
	Generation   int64
	CreatedAt    time.Time
}

// RecordReconcile appends one reconcile evaluation (explicit ID).
// Generation binds authorized-retry records to one K6 generation
// (single-use); pass 0 for applied/terminal/refused records.
func (s *Store) RecordReconcile(ctx context.Context, tenantID, id, subjectType, subjectID, provider, opKey, evidenceType, transcript, evaluation string, generation int64) (*ReconcileRecord, error) {
	r := &ReconcileRecord{ID: id, TenantID: tenantID, SubjectType: subjectType,
		SubjectID: subjectID, Provider: provider, OpKey: opKey,
		EvidenceType: evidenceType, Transcript: transcript, Evaluation: evaluation,
		Generation: generation}
	now := nowUTC()
	err := s.db.QueryRow(ctx, `INSERT INTO reconcile_records
		(id, tenant_id, subject_type, subject_id, provider, op_key,
		 evidence_type, transcript, evaluation, generation, created_at)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11 WHERE EXISTS
		(SELECT 1 FROM tenants WHERE id = $2)
		RETURNING created_at`,
		id, tenantID, subjectType, subjectID, provider, opKey,
		evidenceType, transcript, evaluation, generation, now).Scan(&r.CreatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		return nil, notFound(err)
	}
	return r, nil
}

// CountReconcileAttempts counts prior evaluations for one subject
// (attempt numbering for attestation windows).
func (s *Store) CountReconcileAttempts(ctx context.Context, tenantID, subjectType, subjectID string) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM reconcile_records
		WHERE tenant_id = $1 AND subject_type = $2 AND subject_id = $3`,
		tenantID, subjectType, subjectID).Scan(&n)
	return n, err
}

// LatestReconcile returns the newest evaluation for one subject, or
// NotFound when none exists. Workers consult it before adopting.
func (s *Store) LatestReconcile(ctx context.Context, tenantID, subjectType, subjectID string) (*ReconcileRecord, error) {
	r := &ReconcileRecord{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, subject_type, subject_id,
		provider, op_key, evidence_type, transcript, evaluation, generation,
		created_at
		FROM reconcile_records
		WHERE tenant_id = $1 AND subject_type = $2 AND subject_id = $3
		ORDER BY created_at DESC LIMIT 1`,
		tenantID, subjectType, subjectID).Scan(
		&r.ID, &r.TenantID, &r.SubjectType, &r.SubjectID, &r.Provider,
		&r.OpKey, &r.EvidenceType, &r.Transcript, &r.Evaluation,
		&r.Generation, &r.CreatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return r, nil
}

// ListPendingEffects returns IDs of a conversation's pending effects,
// oldest first. Tenant-scoped; raise/resume re-drive input.
func (s *Store) ListPendingEffects(ctx context.Context, tenantID, conversationID string) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT id FROM effects
		WHERE tenant_id = $1 AND conversation_id = $2 AND status = 'pending'
		ORDER BY created_at`, tenantID, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// EnsureLedger creates a ledger or converges to the existing one.
// Unlike CreateLedger (which errors ErrAlreadyExists), this NEVER
// errors on duplicates — it uses ON CONFLICT DO NOTHING + reselect,
// so it is safe inside multi-statement transactions (a unique
// violation would abort the whole tx). Cross-tenant is NotFound.
func (s *Store) EnsureLedger(ctx context.Context, tenantID, id, scopeType, scopeID, window string, capMinor int64) (*BudgetLedger, error) {
	l := &BudgetLedger{ID: id, TenantID: tenantID, ScopeType: scopeType,
		ScopeID: scopeID, Window: window, CapMinor: capMinor, Version: 1}
	now := nowUTC()
	err := s.db.QueryRow(ctx, `INSERT INTO budget_ledgers
		(id, tenant_id, scope_type, scope_id, "window", spent_minor,
		 cap_minor, version, created_at, updated_at)
		SELECT $1, $2, $3, $4, $5, 0, $6, 1, $7, $7 WHERE EXISTS
		(SELECT 1 FROM tenants WHERE id = $2)
		ON CONFLICT (id) DO NOTHING
		RETURNING spent_minor, version, created_at, updated_at`,
		id, tenantID, scopeType, scopeID, window, capMinor, now).Scan(
		&l.SpentMinor, &l.Version, &l.CreatedAt, &l.UpdatedAt)
	if err == nil {
		return l, nil
	}
	if !isNoRows(err) {
		return nil, err
	}
	return s.GetLedger(ctx, tenantID, id)
}

// RaiseLedgerCap raises a ledger cap (owner action). Succeeds (true)
// only when the new cap exceeds the current one; equal-or-lower
// refuses loudly (lowering a live cap needs an explicit
// close-and-replace, never a silent edit). Cross-tenant is NotFound.
func (s *Store) RaiseLedgerCap(ctx context.Context, tenantID, id string, newCap int64) (bool, error) {
	tag, err := s.db.Exec(ctx, `UPDATE budget_ledgers SET cap_minor = $1,
		updated_at = $2 WHERE id = $3 AND tenant_id = $4 AND cap_minor < $1`,
		newCap, nowUTC(), id, tenantID)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 1 {
		return true, nil
	}
	l, err := s.GetLedger(ctx, tenantID, id)
	if err != nil {
		return false, err
	}
	if l.CapMinor == newCap {
		return false, nil
	}
	return false, fmt.Errorf("store: refuse to lower ledger %s cap", id)
}

// ListConversationsByContact returns one contact's conversation IDs,
// freshest first. Tenant-scoped; intake routing input.
func (s *Store) ListConversationsByContact(ctx context.Context, tenantID, contactID string) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT id FROM conversations
		WHERE tenant_id = $1 AND contact_id = $2
		ORDER BY updated_at DESC, id`, tenantID, contactID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
