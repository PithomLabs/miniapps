package seed

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	distance_db "github.com/PithomLabs/miniapps/distance/db"
	"github.com/jackc/pgx/v5/pgxpool"
)

// testDSN returns the test database URL or skips (hermetic-compatible).
func testDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("DISTANCE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("DISTANCE_TEST_DATABASE_URL unset (DB leg runs under test-db.sh)")
	}
	return dsn
}

func ctxTest() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Minute)
}

func TestSeedConverges(t *testing.T) {
	dsn := testDSN(t)
	ctx, cancel := ctxTest()
	defer cancel()
	if _, err := distance_db.Migrate(ctx, dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	r1, err := Seed(ctx, dsn)
	if err != nil {
		t.Fatalf("seed 1: %v", err)
	}
	if r1.Tenants != 1 || r1.Projects != 1 || r1.Users != 1 || r1.Jobs != 1 {
		t.Fatalf("seed 1 counts: %+v", r1)
	}
	if r1.Version != SeedVersion {
		t.Fatalf("seed version: %d, want %d", r1.Version, SeedVersion)
	}
	want := SeedResult{Version: SeedVersion, Tenants: 1, Projects: 1, Users: 1,
		Jobs: 1, Contacts: 1, Conversations: 1, Messages: 2, Tickets: 1,
		Bookings: 1, Packs: 2, Runs: 1, Effects: 1, Ledgers: 1,
		Receipts: 2, Projections: 1}
	if r1 != want {
		t.Fatalf("seed 1: %+v, want %+v", r1, want)
	}
	r2, err := Seed(ctx, dsn)
	if err != nil {
		t.Fatalf("seed 2: %v", err)
	}
	if r2 != r1 {
		t.Fatalf("re-seed diverged: %+v vs %+v", r2, r1)
	}
	// Row-level proof: exact contents, exact counts.
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var tenant, project, user string
	var jobs int
	row := pool.QueryRow(ctx, `SELECT t.id, p.id, u.id FROM tenants t
		JOIN projects p ON p.tenant_id = t.id JOIN users u ON u.tenant_id = t.id`)
	if err := row.Scan(&tenant, &project, &user); err != nil {
		t.Fatalf("seed rows: %v", err)
	}
	if tenant != SeedTenantID || project != SeedProjectID || user != SeedUserID {
		t.Fatalf("ids: %s %s %s", tenant, project, user)
	}
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM river_job WHERE kind = 'p2.smoke'`).Scan(&jobs); err != nil {
		t.Fatalf("smoke count: %v", err)
	}
	if jobs != 1 {
		t.Fatalf("smoke jobs: %d", jobs)
	}
	var payload string
	if err := pool.QueryRow(ctx, `SELECT args::text FROM river_job WHERE kind = 'p2.smoke'`).Scan(&payload); err != nil {
		t.Fatalf("smoke payload: %v", err)
	}
	if payload == "" || payload == "null" || payload == "{}" {
		t.Fatalf("smoke payload empty: %q", payload)
	}
}

// TestSeedV2Graph pins the deterministic v2 fixture contents: exact
// IDs, digests, state, and cross-table links (timestamps excluded by
// design — determinism covers content, not clocks).
func TestSeedV2Graph(t *testing.T) {
	dsn := testDSN(t)
	ctx, cancel := ctxTest()
	defer cancel()
	if _, err := distance_db.Migrate(ctx, dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := Seed(ctx, dsn); err != nil {
		t.Fatalf("seed: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var state, kd, pd string
	err = pool.QueryRow(ctx, `SELECT state, knowledge_digest, policy_digest
		FROM conversations WHERE id = $1`, SeedConvID).Scan(&state, &kd, &pd)
	if err != nil {
		t.Fatal(err)
	}
	if state != "active_agent" || kd != SeedPackDigest || pd != SeedBundleDigest {
		t.Fatalf("conv: %s %s %s", state, kd, pd)
	}
	var stamp string
	if err := pool.QueryRow(ctx, `SELECT value FROM seed_meta WHERE key = 'version'`).Scan(&stamp); err != nil {
		t.Fatal(err)
	}
	if stamp != "2" {
		t.Fatalf("stamp: %q", stamp)
	}
	checks := []struct {
		name  string
		query string
		want  int
	}{
		{"messages", `SELECT COUNT(*) FROM messages WHERE conversation_id = 'cv_seed01'`, 2},
		{"event", `SELECT COUNT(*) FROM interaction_events WHERE id = 'ev_seed01'`, 1},
		{"ticket", `SELECT COUNT(*) FROM tickets WHERE id = 'tk_seed01'`, 1},
		{"note", `SELECT COUNT(*) FROM ticket_notes WHERE id = 'nt_seed01'`, 1},
		{"booking", `SELECT COUNT(*) FROM bookings WHERE id = 'bk_seed01' AND status = 'held'`, 1},
		{"packs", `SELECT COUNT(*) FROM knowledge_packs WHERE id = 'kb_seed01'`, 1},
		{"bundles", `SELECT COUNT(*) FROM policy_bundles WHERE id = 'pb_seed01'`, 1},
		{"run", `SELECT COUNT(*) FROM agent_runs WHERE id = 'rn_seed01'`, 1},
		{"attempt", `SELECT COUNT(*) FROM run_attempts WHERE id = 'at_seed01' AND n = 1`, 1},
		{"toolcall", `SELECT COUNT(*) FROM tool_calls WHERE id = 'tc_seed01' AND receipt_id = 'rc_tool_seed01'`, 1},
		{"effect", `SELECT COUNT(*) FROM effects WHERE id = 'ef_seed01' AND idempotency_key = 'seed-key-01'`, 1},
		{"inbox", `SELECT COUNT(*) FROM inbox_dedup WHERE channel = 'slack' AND event_id = 'evt-seed-01'`, 1},
		{"notif", `SELECT COUNT(*) FROM notifications WHERE id = 'nf_seed01'`, 1},
		{"ledger", `SELECT COUNT(*) FROM budget_ledgers WHERE id = 'lg_seed01' AND cap_minor = 100000 AND spent_minor = 0`, 1},
		{"receipts", `SELECT COUNT(*) FROM audit_receipts WHERE id IN ('rc_seed01', 'rc_tool_seed01')`, 2},
		{"projection", `SELECT COUNT(*) FROM items_projection WHERE conversation_id = 'cv_seed01' AND bucket = 'running_quietly'`, 1},
		{"identity", `SELECT COUNT(*) FROM channel_identities WHERE id = 'ci_seed01'`, 1},
	}
	for _, c := range checks {
		var n int
		if err := pool.QueryRow(ctx, c.query).Scan(&n); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if n != c.want {
			t.Errorf("%s: count %d, want %d", c.name, n, c.want)
		}
	}
}

// TestSeedVersionMismatchRefuses proves foreign stamps refuse loudly
// (older AND newer), with an explicit re-seed instruction — never
// silent drift, never auto-migration.
func TestSeedVersionMismatchRefuses(t *testing.T) {
	dsn := testDSN(t)
	ctx, cancel := ctxTest()
	defer cancel()
	if _, err := distance_db.Migrate(ctx, dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := Seed(ctx, dsn); err != nil {
		t.Fatalf("seed: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, foreign := range []string{"1", "99"} {
		if _, err := pool.Exec(ctx, `UPDATE seed_meta SET value = $1 WHERE key = 'version'`, foreign); err != nil {
			t.Fatal(err)
		}
		_, err := Seed(ctx, dsn)
		if err == nil {
			t.Fatalf("stamp v%s accepted", foreign)
		}
		msg := err.Error()
		if !strings.Contains(msg, "mismatch") || !strings.Contains(msg, "re-seed") {
			t.Fatalf("stamp v%s: weak refusal %q", foreign, msg)
		}
	}
	// Restore the true stamp: the database converges again (the
	// refusals changed nothing).
	if _, err := pool.Exec(ctx, `UPDATE seed_meta SET value = '2' WHERE key = 'version'`); err != nil {
		t.Fatal(err)
	}
	if _, err := Seed(ctx, dsn); err != nil {
		t.Fatalf("re-seed after restore: %v", err)
	}
}
