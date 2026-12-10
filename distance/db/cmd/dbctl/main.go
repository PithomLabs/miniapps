// Command dbctl drives Distance schema operations (D-P2-02, D-REF-03):
//
//	dbctl up      apply pending SQL migrations + river tables + v3 runtime schema (idempotent)
//	dbctl seed-demo  seed the POC demo identity (tenant/project/contact/conversation/ledger)
//	dbctl status  print applied version, river presence, PG major (read-only)
//	dbctl probe   print PG major + public table inventory (read-only, exit 0;
//	              the owner-bind lineage check: a usable test branch is empty)
//	dbctl river   print river_job counts by kind+state + oldest waiter
//	              (read-only operator visibility; names/counts only)
//
// DSN resolves as DISTANCE_DATABASE_URL (explicit wins) else ./.dev/dsn
// (dev checkout default). DSN bytes never touch stdout (only the host).
package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	distance_db "github.com/PithomLabs/miniapps/distance/db"
	distance_seed "github.com/PithomLabs/miniapps/distance/db/seed"
	"github.com/jackc/pgx/v5/pgxpool"
)

func resolveDSN() (string, error) {
	if v := os.Getenv("DISTANCE_DATABASE_URL"); v != "" {
		return v, nil
	}
	raw, err := os.ReadFile(".dev/dsn")
	if err != nil {
		return "", fmt.Errorf("no DISTANCE_DATABASE_URL and no .dev/dsn (run dev:up first)")
	}
	return strings.TrimSpace(string(raw)), nil
}

func hostOf(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return "?"
	}
	return u.Hostname()
}

func main() {
	if len(os.Args) < 2 || len(os.Args) > 3 || (os.Args[1] != "up" && os.Args[1] != "status" && os.Args[1] != "seed" && os.Args[1] != "seed-demo" && os.Args[1] != "probe" && os.Args[1] != "river") || (len(os.Args) == 3 && os.Args[1] != "river") {
		fmt.Fprintln(os.Stderr, "usage: dbctl up|status|seed|seed-demo|probe|river [kind-substr]")
		os.Exit(2)
	}
	histKind := ""
	if len(os.Args) == 3 {
		histKind = os.Args[2]
	}
	dsn, err := resolveDSN()
	if err != nil {
		fmt.Fprintln(os.Stderr, "dbctl:", err)
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if os.Args[1] == "status" {
		applied, riverOK, pgMajor, err := distance_db.Status(ctx, dsn)
		if err != nil {
			fmt.Fprintln(os.Stderr, "dbctl: status:", err)
			os.Exit(1)
		}
		latest, err := distance_db.LatestAvailable()
		if err != nil {
			fmt.Fprintln(os.Stderr, "dbctl:", err)
			os.Exit(1)
		}
		fmt.Printf("host=%s pg=%s applied=%d latest=%d river=%v\n", hostOf(dsn), pgMajor, applied, latest, riverOK)
		if pgMajor != "18" || applied != latest || !riverOK {
			os.Exit(1)
		}
		return
	}
	if os.Args[1] == "probe" {
		pool, err := pgxpool.New(ctx, dsn)
		if err != nil {
			fmt.Fprintln(os.Stderr, "dbctl: pool:", err)
			os.Exit(1)
		}
		defer pool.Close()
		var num string
		if err := pool.QueryRow(ctx, `SHOW server_version_num`).Scan(&num); err != nil {
			fmt.Fprintln(os.Stderr, "dbctl: probe:", err)
			os.Exit(1)
		}
		major := num
		if len(num) >= 2 {
			major = num[:2]
		}
		rows, err := pool.Query(ctx, `SELECT tablename FROM pg_tables WHERE schemaname = 'public' ORDER BY 1`)
		if err != nil {
			fmt.Fprintln(os.Stderr, "dbctl: probe:", err)
			os.Exit(1)
		}
		var tables []string
		for rows.Next() {
			var t string
			if err := rows.Scan(&t); err != nil {
				fmt.Fprintln(os.Stderr, "dbctl: probe:", err)
				os.Exit(1)
			}
			tables = append(tables, t)
		}
		rows.Close()
		// Names only, never row data (lineage evidence, not a dump).
		fmt.Printf("host=%s pg=%s tables=%d list=%s\n", hostOf(dsn), major, len(tables), strings.Join(tables, ","))
		return
	}
	if os.Args[1] == "river" {
		pool, err := pgxpool.New(ctx, dsn)
		if err != nil {
			fmt.Fprintln(os.Stderr, "dbctl: pool:", err)
			os.Exit(1)
		}
		defer pool.Close()
		rows, err := pool.Query(ctx, `SELECT kind, state, COUNT(*), MIN(scheduled_at)::text, MAX(attempt)
			FROM river_job GROUP BY 1, 2 ORDER BY 1, 2`)
		if err != nil {
			fmt.Fprintln(os.Stderr, "dbctl: river:", err)
			os.Exit(1)
		}
		defer rows.Close()
		fmt.Printf("host=%s\n", hostOf(dsn))
		for rows.Next() {
			var kind, state, oldest string
			var n, maxatt int
			if err := rows.Scan(&kind, &state, &n, &oldest, &maxatt); err != nil {
				fmt.Fprintln(os.Stderr, "dbctl: river:", err)
				os.Exit(1)
			}
			fmt.Printf("kind=%s state=%s n=%d oldest=%s maxattempt=%d\n", kind, state, n, oldest, maxatt)
		}
		// Oldest runnable waiter (what SHOULD be picked up next).
		var wkind, wstate, wsched string
		var wid, wattempt int
		err = pool.QueryRow(ctx, `SELECT id, kind, state, attempt, scheduled_at::text FROM river_job
			WHERE state IN ('available','retryable','scheduled') ORDER BY scheduled_at LIMIT 1`,
		).Scan(&wid, &wkind, &wstate, &wattempt, &wsched)
		if err != nil {
			fmt.Printf("waiter=none\n")
		} else {
			fmt.Printf("waiter id=%d kind=%s state=%s attempt=%d scheduled=%s\n", wid, wkind, wstate, wattempt, wsched)
		}
		// Recent terminal history with attempts + first error
		// (root-cause material for stalls and retries).
		hrows, err := pool.Query(ctx, `SELECT id, kind, state, attempt,
			COALESCE(args->>'key', args->>'run_id', ''), COALESCE(errors[1]->>'error','') FROM river_job
			WHERE state IN ('completed','discarded','cancelled')
			AND ($1 = '' OR kind LIKE '%' || $1 || '%')
			ORDER BY id DESC LIMIT 8`, histKind)
		if err != nil {
			fmt.Fprintln(os.Stderr, "dbctl: river:", err)
			os.Exit(1)
		}
		defer hrows.Close()
		for hrows.Next() {
			var hid int
			var hkind, hstate, hkey, herr string
			var hattempt int
			if err := hrows.Scan(&hid, &hkind, &hstate, &hattempt, &hkey, &herr); err != nil {
				fmt.Fprintln(os.Stderr, "dbctl: river:", err)
				os.Exit(1)
			}
			if len(herr) > 200 {
				herr = herr[:200]
			}
			fmt.Printf("hist id=%d kind=%s state=%s attempt=%d key=%s err=%q\n", hid, hkind, hstate, hattempt, hkey, herr)
		}
		return
	}
	if os.Args[1] == "seed" {
		res, err := distance_seed.Seed(ctx, dsn)
		if err != nil {
			fmt.Fprintln(os.Stderr, "dbctl: seed:", err)
			os.Exit(1)
		}
		fmt.Printf("host=%s seeded v=%d tenants=%d projects=%d users=%d jobs=%d convs=%d\n",
			hostOf(dsn), res.Version, res.Tenants, res.Projects, res.Users, res.Jobs, res.Conversations)
		return
	}
	if os.Args[1] == "seed-demo" {
		pool, err := pgxpool.New(ctx, dsn)
		if err != nil {
			fmt.Fprintln(os.Stderr, "dbctl: pool:", err)
			os.Exit(1)
		}
		defer pool.Close()
		demo, err := distance_seed.SeedDemo(ctx, pool)
		if err != nil {
			fmt.Fprintln(os.Stderr, "dbctl: seed-demo:", err)
			os.Exit(1)
		}
		fmt.Printf("host=%s demo=%s/%s/%s/%s\n",
			hostOf(dsn), demo.Tenant, demo.Project, demo.Contact, demo.Conversation)
		return
	}
	ver, err := distance_db.Migrate(ctx, dsn)
	if err != nil {
		fmt.Fprintln(os.Stderr, "dbctl: migrate:", err)
		os.Exit(1)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		fmt.Fprintln(os.Stderr, "dbctl: pool:", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := distance_db.V3Migrate(ctx, pool); err != nil {
		fmt.Fprintln(os.Stderr, "dbctl: v3 migrate:", err)
		os.Exit(1)
	}
	fmt.Printf("host=%s migrated=%d v3=ok\n", hostOf(dsn), ver)
}
