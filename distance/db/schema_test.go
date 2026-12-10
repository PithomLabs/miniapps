package db

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// a12Tables is the exact table inventory (D-P3-01 A-12 baseline +
// ruled additions, each commented with its work unit). River tables
// are asserted separately by riverOK in the migrate test; seed_meta
// is pinned seed infrastructure (D-P3-06); anything else in the
// schema fails this test.

// kernelTables pins the exact Kernel K1-K8 table set (D-P4-02) that
// db.Migrate installs via kernel pgstore Migrate. Owned upstream by
// miniapp-kernel v0.1.4: a new kernel table fails loudly here for
// deliberate review, never slips in silently.
var kernelTables = []string{
	"kernel_audit_events",
	"kernel_idempotency",
	"kernel_effects",
	"kernel_attempts",
	"kernel_receipts",
	"kernel_cursors",
	"kernel_tick_controls",
	"kernel_schema_migrations",
}

// v3Tables pins the exact v3 runtime table set (D-REF-03/06) that
// db.V3Migrate installs. Owned upstream by miniapp-studio/runtime
// v0.1.4: a new table fails loudly here for deliberate review.
// OPTIONAL presence (not required): v3 tables exist only after
// demo tests or dbctl migrated them in the same database —
// isolated db legs never see them, full integration always does.
var v3Tables = []string{
	"miniapp_approval_accepts",
	"miniapp_approval_bindings",
	"miniapp_command_results",
	"miniapp_delivery_identities",
	"miniapp_effect_attempt_authz",
	"miniapp_effect_grants",
	"miniapp_effect_grants_quarantine",
	"miniapp_exec_refs",
	"miniapp_fx_conc",
	"miniapp_fx_rate",
	"miniapp_fx_slots",
	"miniapp_job_intake",
	"miniapp_schema_migrations",
	"miniapp_start_attribution",
	"miniapp_step_markers",
	"miniapp_version_adoptions",
	"miniapp_wait_expiries",
}

// durableTables pins the exact T1 durable table set (D-REF-06)
// that db.V3Migrate installs via tdurable.MigrateUp. Owned
// upstream by miniapp-studio/t1 v0.1.4. OPTIONAL presence, same
// rule as v3Tables.
var durableTables = []string{
	"durable_schema_migrations",
	"durable_signals",
	"durable_steps",
	"durable_workflows",
}
var a12Tables = []string{
	"tenants", "projects", "users",
	"reconcile_records",                               // P4 addition (D-P4-04), not A-12
	"agent_claims", "agent_turns", "turn_checkpoints", // P5 (D-P5-02)
	"service_requests", // POC demo (D-REF-03)
	"contacts", "channel_identities",
	"conversations", "messages", "interaction_events",
	"tickets", "ticket_notes",
	"bookings",
	"knowledge_packs", "policy_bundles",
	"agent_runs", "run_attempts", "tool_calls",
	"effects", "inbox_dedup",
	"notifications", "budget_ledgers",
	"items_projection",
	"audit_receipts",
	"seed_meta",
}

func TestSchemaA12Inventory(t *testing.T) {
	dsn := testDSN(t)
	ctx, cancel := ctxTest()
	defer cancel()
	if _, err := Migrate(ctx, dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	rows, err := pool.Query(ctx, `SELECT tablename FROM pg_tables
		WHERE schemaname = 'public' AND tablename NOT LIKE 'river_%'
		AND tablename NOT IN ('schema_migrations', 'goose_db_version')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		got = append(got, n)
	}
	if rows.Err() != nil {
		t.Fatal(rows.Err())
	}
	want := map[string]bool{}
	for _, n := range a12Tables {
		want[n] = true
	}
	for _, n := range kernelTables {
		want[n] = true
	}
	allowed := map[string]bool{}
	for _, n := range v3Tables {
		allowed[n] = true
	}
	for _, n := range durableTables {
		allowed[n] = true
	}
	for _, n := range got {
		if !want[n] && !allowed[n] {
			t.Errorf("unexpected table %q (schema inventory drift)", n)
		}
		delete(want, n)
	}
	for n := range want {
		t.Errorf("missing table %q", n)
	}
}

// TestSchemaFKIndexCoverage enforces the A-12 index discipline from the
// catalog: every foreign key must have a covering index with the FK
// columns leftmost. Unindexed FKs lock whole tables on parent updates.
// NOTE (D-P5-02): indkey casts to a 0-based int2[], so the leftmost-N
// slice is [0:N-1], not [0:N] — the old form compared N+1 elements
// and only passed because every pre-P5 PK was single-column. The
// assertion (covering index required) is unchanged; only the
// detector's arithmetic was fixed.
func TestSchemaFKIndexCoverage(t *testing.T) {
	dsn := testDSN(t)
	ctx, cancel := ctxTest()
	defer cancel()
	if _, err := Migrate(ctx, dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	rows, err := pool.Query(ctx, `
		SELECT conrelid::regclass, conname
		FROM pg_constraint c
		WHERE c.contype = 'f'
		AND NOT EXISTS (
			SELECT 1 FROM pg_index i
			WHERE i.indrelid = c.conrelid
			AND (i.indkey::int2[])[0:array_length(c.conkey, 1)-1] = c.conkey::int2[]
		)`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var rel, name string
		if err := rows.Scan(&rel, &name); err != nil {
			t.Fatal(err)
		}
		t.Errorf("FK without covering index: %s.%s", rel, name)
	}
	if rows.Err() != nil {
		t.Fatal(rows.Err())
	}
}

// TestSchemaKeyUniques pins the A-12 uniqueness contracts that carry
// correctness (dedup convergence, content addressing, K6 claims).
func TestSchemaKeyUniques(t *testing.T) {
	dsn := testDSN(t)
	ctx, cancel := ctxTest()
	defer cancel()
	if _, err := Migrate(ctx, dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	type uniq struct{ table, cols string }
	want := []uniq{
		{"effects", "idempotency_key"},
		{"knowledge_packs", "digest"},
		{"policy_bundles", "digest"},
		{"knowledge_packs", "project_id,version"},
		{"policy_bundles", "project_id,version"},
		{"run_attempts", "run_id,n"},
		{"budget_ledgers", "scope_type,scope_id,window"},
		{"users", "tenant_id,handle"},
	}
	for _, w := range want {
		var n int
		err := pool.QueryRow(ctx, `
			SELECT COUNT(*) FROM pg_constraint c
			JOIN pg_class t ON t.oid = c.conrelid
			WHERE t.relname = $1 AND c.contype = 'u'
			AND (SELECT string_agg(a.attname, ',' ORDER BY o.ord)
				FROM unnest(c.conkey) WITH ORDINALITY o(att, ord)
				JOIN pg_attribute a ON a.attrelid = c.conrelid
					AND a.attnum = o.att) = $2`, w.table, w.cols).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("unique(%s.%s): found %d, want exactly 1", w.table, w.cols, n)
		}
	}
	// channel identity scope + inbox dedup key are composite by design.
	var ci, dd int
	err = pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM pg_constraint c JOIN pg_class t ON t.oid = c.conrelid
		WHERE t.relname = 'channel_identities' AND c.contype = 'u'
		AND (SELECT string_agg(a.attname, ',' ORDER BY o.ord)
			FROM unnest(c.conkey) WITH ORDINALITY o(att, ord)
			JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = o.att)
			= 'channel,external_id'`).Scan(&ci)
	if err != nil {
		t.Fatal(err)
	}
	if ci != 1 {
		t.Errorf("channel_identities(channel,external_id) unique: found %d", ci)
	}
	err = pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM pg_constraint c JOIN pg_class t ON t.oid = c.conrelid
		WHERE t.relname = 'inbox_dedup' AND c.contype = 'p'`).Scan(&dd)
	if err != nil {
		t.Fatal(err)
	}
	if dd != 1 {
		t.Errorf("inbox_dedup primary key: found %d", dd)
	}
}
