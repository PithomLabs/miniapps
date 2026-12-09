// Package seed owns the versioned deterministic fixture baseline
// (D-P2-04, D-P3-06). It lives apart from package db (the migrate
// runner): fixtures need machine/projector/store, whose tests need the
// runner — one package would import-cycle in test. Seed never migrates;
// callers migrate first (db.Migrate), then Seed.
package seed

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/PithomLabs/miniapps/distance/db/machine"
	"github.com/PithomLabs/miniapps/distance/db/projector"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
)

// Seed identities (fixed, deterministic; A-12 <prefix>_<ulid-ish> shape).
const (
	SeedTenantID  = "tn_seed01"
	SeedTenant    = "seed-tenant"
	SeedProjectID = "pr_seed01"
	SeedProject   = "seed-project"
	SeedUserID    = "us_seedop01"
	SeedUser      = "seed-operator"
)

// P3 domain fixture identities (v2 step; fixed, deterministic).
const (
	SeedContactID    = "ct_seed01"
	SeedChannelID    = "ci_seed01"
	SeedConvID       = "cv_seed01"
	SeedTicketID     = "tk_seed01"
	SeedNoteID       = "nt_seed01"
	SeedBookingID    = "bk_seed01"
	SeedPackID       = "kb_seed01"
	SeedPackDigest   = "seed-kb-digest-v1"
	SeedBundleID     = "pb_seed01"
	SeedBundleDigest = "seed-pol-digest-v1"
	SeedRunID        = "rn_seed01"
	SeedAttemptID    = "at_seed01"
	SeedToolCallID   = "tc_seed01"
	SeedEffectID     = "ef_seed01"
	SeedEffectKey    = "seed-key-01"
	SeedNotifID      = "nf_seed01"
	SeedLedgerID     = "lg_seed01"
	SeedReceiptID    = "rc_seed01"
	SeedToolReceipt  = "rc_tool_seed01"
)

// SeedVersion is the current seed content version. Bumped only with a
// deliberate fixture change; mismatched databases refuse loudly.
const SeedVersion = 2

// SmokeArgs is the P2 river smoke job (proves the EnqueueTx path; no
// worker consumes it — workers are P4; the row's existence + payload
// round-trip is the assertion surface).
type SmokeArgs struct {
	Note string `json:"note"`
}

func (SmokeArgs) Kind() string { return "p2.smoke" }

// SeedResult reports what the seed converged (additive: P2 fields
// keep their meaning; v2 fields extend).
type SeedResult struct {
	Version       int `json:"version"`
	Tenants       int `json:"tenants"`
	Projects      int `json:"projects"`
	Users         int `json:"users"`
	Jobs          int `json:"jobs"`
	Contacts      int `json:"contacts"`
	Conversations int `json:"conversations"`
	Messages      int `json:"messages"`
	Tickets       int `json:"tickets"`
	Bookings      int `json:"bookings"`
	Packs         int `json:"packs"`
	Runs          int `json:"runs"`
	Effects       int `json:"effects"`
	Ledgers       int `json:"ledgers"`
	Receipts      int `json:"receipts"`
	Projections   int `json:"projections"`
}

// Seed upserts the deterministic fixture baseline. Idempotent: re-runs
// converge (upsert by natural key; smoke job inserted once by unique key).
// Version-gated: an unstamped database is adopted + stamped; a foreign
// stamp refuses loudly (explicit re-seed from empty, never silent drift).
func Seed(ctx context.Context, dsn string) (SeedResult, error) {
	var out SeedResult
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return out, err
	}
	defer pool.Close()
	var stamped string
	err = pool.QueryRow(ctx, `SELECT value FROM seed_meta WHERE key = 'version'`).Scan(&stamped)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			return out, fmt.Errorf("seed: read version (run migrate first): %w", err)
		}
	} else if stamped != fmt.Sprint(SeedVersion) {
		return out, fmt.Errorf("seed: version mismatch: database has v%s, code wants v%d — reset the database and re-seed from empty (seed rows are never auto-migrated)", stamped, SeedVersion)
	}
	s := store.New(pool)
	if err := seedV1(ctx, pool); err != nil {
		return out, err
	}
	out.Version, out.Tenants, out.Projects, out.Users = SeedVersion, 1, 1, 1
	// Smoke job: unique-keyed so re-seeds converge instead of duplicating.
	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		return out, fmt.Errorf("seed river client: %w", err)
	}
	_, err = client.Insert(ctx, SmokeArgs{Note: "p2-smoke"}, &river.InsertOpts{
		UniqueOpts: river.UniqueOpts{ByArgs: true},
	})
	if err != nil {
		return out, fmt.Errorf("seed smoke job: %w", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM river_job WHERE kind = 'p2.smoke'`).Scan(&n); err != nil {
		return out, fmt.Errorf("seed smoke count: %w", err)
	}
	out.Jobs = n
	if err := seedV2(ctx, pool, s); err != nil {
		return out, err
	}
	out.Contacts, out.Conversations, out.Messages = 1, 1, 2
	out.Tickets, out.Bookings, out.Packs = 1, 1, 2
	out.Runs, out.Effects, out.Ledgers = 1, 1, 1
	out.Receipts, out.Projections = 2, 1
	if _, err := pool.Exec(ctx, `INSERT INTO seed_meta (key, value, updated_at)
		VALUES ('version', $1, now())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`,
		fmt.Sprint(SeedVersion)); err != nil {
		return out, fmt.Errorf("seed: stamp version: %w", err)
	}
	return out, nil
}

// seedV1 is the P2 baseline (byte-identical behavior): tenancy root.
func seedV1(ctx context.Context, pool *pgxpool.Pool) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, $2)
		ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, updated_at = now()`,
		SeedTenantID, SeedTenant); err != nil {
		return fmt.Errorf("seed tenant: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO projects (id, tenant_id, name) VALUES ($1, $2, $3)
		ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, updated_at = now()`,
		SeedProjectID, SeedTenantID, SeedProject); err != nil {
		return fmt.Errorf("seed project: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO users (id, tenant_id, handle, role) VALUES ($1, $2, $3, $4)
		ON CONFLICT (id) DO UPDATE SET handle = EXCLUDED.handle, updated_at = now()`,
		SeedUserID, SeedTenantID, SeedUser, "operator"); err != nil {
		return fmt.Errorf("seed user: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("seed commit: %w", err)
	}
	return nil
}

// converge swallows AlreadyExists (idempotent re-run); all other
// errors propagate.
func converge(err error) error {
	if errors.Is(err, store.ErrAlreadyExists) {
		return nil
	}
	return err
}

// seedV2 builds the full P3 domain fixture graph with fixed IDs and
// contents. Every step converges on re-run (AlreadyExists-tolerant;
// transitions guarded by current state).
func seedV2(ctx context.Context, pool *pgxpool.Pool, s *store.Store) error {
	tn := SeedTenantID
	if err := converge(func() error {
		_, err := s.CreateContact(ctx, tn, SeedContactID, "Seed Contact")
		return err
	}()); err != nil {
		return fmt.Errorf("seed contact: %w", err)
	}
	if err := converge(func() error {
		_, err := s.CreateChannelIdentity(ctx, tn, SeedChannelID, SeedContactID, "slack", "U_seed01")
		return err
	}()); err != nil {
		return fmt.Errorf("seed channel identity: %w", err)
	}
	if err := converge(func() error {
		_, err := s.CreateConversation(ctx, tn, SeedConvID, SeedProjectID, SeedContactID)
		return err
	}()); err != nil {
		return fmt.Errorf("seed conversation: %w", err)
	}
	conv, err := s.GetConversation(ctx, tn, SeedConvID)
	if err != nil {
		return fmt.Errorf("seed conv read: %w", err)
	}
	if conv.State == store.ConvNew {
		m := machine.New(pool)
		if _, err := m.Transition(ctx, tn, SeedConvID, machine.AcceptInbound, "seed"); err != nil {
			return fmt.Errorf("seed accept: %w", err)
		}
	}
	if err := converge(func() error {
		_, err := s.AppendMessage(ctx, tn, "ms_seed01", SeedConvID, store.MsgIn, "slack", "", "seed hello")
		return err
	}()); err != nil {
		return fmt.Errorf("seed message 1: %w", err)
	}
	if err := converge(func() error {
		_, err := s.AppendMessage(ctx, tn, "ms_seed02", SeedConvID, store.MsgOut, "slack", "", "seed reply")
		return err
	}()); err != nil {
		return fmt.Errorf("seed message 2: %w", err)
	}
	if err := converge(func() error {
		_, err := s.RecordEvent(ctx, tn, "ev_seed01", SeedConvID, "seeded", []byte(`{"v":2}`))
		return err
	}()); err != nil {
		return fmt.Errorf("seed event: %w", err)
	}
	if err := converge(func() error {
		_, err := s.CreateTicket(ctx, tn, SeedTicketID, SeedConvID, "seed ticket", "normal")
		return err
	}()); err != nil {
		return fmt.Errorf("seed ticket: %w", err)
	}
	if err := converge(func() error {
		_, err := s.AddTicketNote(ctx, tn, SeedNoteID, SeedTicketID, "system", "seed note")
		return err
	}()); err != nil {
		return fmt.Errorf("seed note: %w", err)
	}
	slotStart := time.Date(2027, 6, 1, 9, 0, 0, 0, time.UTC)
	slotEnd := time.Date(2027, 6, 1, 10, 0, 0, 0, time.UTC)
	holdExp := time.Date(2027, 5, 1, 9, 0, 0, 0, time.UTC)
	if err := converge(func() error {
		_, err := s.CreateBooking(ctx, tn, SeedBookingID, SeedConvID, "seed-room", slotStart, slotEnd, holdExp)
		return err
	}()); err != nil {
		return fmt.Errorf("seed booking: %w", err)
	}
	if err := converge(func() error {
		_, err := s.CreateKnowledgePack(ctx, tn, SeedPackID, SeedProjectID, "v1", SeedPackDigest, "seed-blob-kb-v1")
		return err
	}()); err != nil {
		return fmt.Errorf("seed pack: %w", err)
	}
	if err := converge(func() error {
		_, err := s.CreatePolicyBundle(ctx, tn, SeedBundleID, SeedProjectID, "v1", SeedBundleDigest, "seed-blob-pol-v1")
		return err
	}()); err != nil {
		return fmt.Errorf("seed bundle: %w", err)
	}
	if err := s.PinConversationDigests(ctx, tn, SeedConvID, SeedBundleDigest, SeedPackDigest); err != nil {
		return fmt.Errorf("seed pin: %w", err)
	}
	if err := converge(func() error {
		_, err := s.CreateAgentRun(ctx, tn, SeedRunID, SeedConvID, 0, []byte(`{"turns":9}`))
		return err
	}()); err != nil {
		return fmt.Errorf("seed run: %w", err)
	}
	if err := converge(func() error {
		_, err := s.CreateRunAttempt(ctx, tn, SeedAttemptID, SeedRunID, 1)
		return err
	}()); err != nil {
		return fmt.Errorf("seed attempt: %w", err)
	}
	if err := converge(func() error {
		_, err := s.RecordToolCall(ctx, tn, SeedToolCallID, SeedRunID, "book", []byte(`{"slot":"seed"}`))
		return err
	}()); err != nil {
		return fmt.Errorf("seed tool call: %w", err)
	}
	if err := converge(func() error {
		_, err := s.RecordReceipt(ctx, tn, SeedToolReceipt, store.ReceiptEffect, store.ReceiptMock,
			[]byte(`{"run":"seed"}`), "seed")
		return err
	}()); err != nil {
		return fmt.Errorf("seed tool receipt: %w", err)
	}
	if err := s.CompleteToolCall(ctx, tn, SeedToolCallID, "ok", SeedToolReceipt); err != nil {
		return fmt.Errorf("seed complete call: %w", err)
	}
	if err := converge(func() error {
		_, err := s.CreateEffect(ctx, tn, SeedEffectID, SeedConvID, "book", SeedEffectKey, 0)
		return err
	}()); err != nil {
		return fmt.Errorf("seed effect: %w", err)
	}
	if _, _, err := s.ClaimInbox(ctx, tn, "slack", "evt-seed-01", SeedConvID); err != nil {
		return fmt.Errorf("seed inbox: %w", err)
	}
	if err := converge(func() error {
		_, err := s.CreateNotification(ctx, tn, SeedNotifID, "slack:U_seed01", "seed-body-digest")
		return err
	}()); err != nil {
		return fmt.Errorf("seed notification: %w", err)
	}
	if err := converge(func() error {
		_, err := s.CreateLedger(ctx, tn, SeedLedgerID, store.LedgerConversation, SeedConvID, "", 100000)
		return err
	}()); err != nil {
		return fmt.Errorf("seed ledger: %w", err)
	}
	if err := converge(func() error {
		_, err := s.RecordReceipt(ctx, tn, SeedReceiptID, store.ReceiptDecision, store.ReceiptMock,
			[]byte(`{"seed":2}`), "seed")
		return err
	}()); err != nil {
		return fmt.Errorf("seed receipt: %w", err)
	}
	if _, err := projector.New(s).Rebuild(ctx, tn, SeedConvID); err != nil {
		return fmt.Errorf("seed projection: %w", err)
	}
	return nil
}
