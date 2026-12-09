// Package main: Mom n Pop executor host (AP1-A-03). This NESTED
// MODULE is invisible to sandbox validate builds (parent ./...
// patterns skip nested modules) and runs host-side with network/
// module-cache access. It wires the REAL mom ops (same handlers
// the registration declares — imported, never copied) through
// the REAL Class A executor + HTTP ingress: the mom-through-
// executor proof. Production serves this wiring; sandbox proves
// the stdlib surface; BOTH must stay green (different contexts,
// honestly labeled — see ap1-moma-v1.log).
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/runtime/execa"
	"github.com/PithomLabs/miniapp-studio/runtime/ingress"
	"github.com/PithomLabs/miniapp-studio/sdk/policy"

	"github.com/PithomLabs/miniapps/mom-n-pop/ops"
)

// demoPrincipal is the single demo actor. Production resolves
// tenant/principal from its own auth (session/token); the demo
// resolver below is test-shaped on purpose.
const demoPrincipal = "demo-owner"

// Grants cover exactly the mom-n-pop operation permissions (demo
// table — production userland policies implement authz.Policy).
func grants() []authz.Grant {
	var out []authz.Grant
	for op, perm := range map[string]string{
		"estimate.create": "estimate.create",
		"estimate.get":    "estimate.read",
		"lead.search":     "lead.search",
	} {
		out = append(out, authz.Grant{Subject: demoPrincipal, Object: "op:" + op, Operation: perm})
	}
	return out
}

// NewMux builds the demo HTTP surface over pool. River is nil
// (mom has no Jobs — Start refuses loudly, tested).
func NewMux(pool *pgxpool.Pool) (*http.ServeMux, error) {
	pol := policy.Default()
	if err := pol.Validate(); err != nil {
		return nil, err
	}
	e, err := execa.New(execa.Config{
		Pool: pool, Pol: pol, App: ops.App,
		Auth: authz.NewStaticPolicy(grants()),
	})
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	resolve := func(r *http.Request) (string, string, error) {
		return "demo-tenant", demoPrincipal, nil
	}
	ingress.HandleCommand(mux, "/estimate.create", e,
		execa.CommandOp[ops.CreateEstimate, ops.Estimate]{Ref: ops.CreateRef, Spec: ops.CreateSpec, Handler: ops.EstimateCreateHandler}, resolve)
	ingress.HandleQuery(mux, "/estimate.get", e,
		execa.QueryOp[ops.GetEstimate, ops.Estimate]{Ref: ops.GetRef, Spec: ops.GetSpec, Handler: ops.EstimateGetHandler}, resolve)
	ingress.HandleQuery(mux, "/lead.search", e,
		execa.QueryOp[ops.SearchLeads, []ops.Lead]{Ref: ops.SearchRef, Spec: ops.SearchSpec, Handler: ops.LeadSearchHandler}, resolve)
	return mux, nil
}

func main() {
	dsn := os.Getenv("MOM_DATABASE_URL")
	if dsn == "" {
		fmt.Fprintln(os.Stderr, "mom-host: MOM_DATABASE_URL required")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		// Static message: pool errors can echo DSN material.
		fmt.Fprintln(os.Stderr, "mom-host: pool init failed")
		os.Exit(1)
	}
	defer pool.Close()
	// F-05: consume release-migrated schema (prepared by
	// `studio-migrate up`); refuse clearly otherwise. Static
	// message (same DSN-hygiene rule).
	if err := requirePreparedSchema(ctx, pool); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	mux, err := NewMux(pool)
	if err != nil {
		fmt.Fprintln(os.Stderr, "mom-host:", err)
		os.Exit(1)
	}
	// Class B runtime (opt-in via MOM_MAILER_URL: no mailer, no
	// followups — the A surface serves either way).
	if mailerURL := os.Getenv("MOM_MAILER_URL"); mailerURL != "" {
		jr, err := NewJobRuntime(ctx, pool, dsn, mailerURL)
		if err != nil {
			fmt.Fprintln(os.Stderr, "mom-host: jobs init failed:", err)
			os.Exit(1)
		}
		defer jr.Close()
		if err := jr.Client.Start(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "mom-host: jobs start failed:", err)
			os.Exit(1)
		}
		defer jr.Client.Stop(context.Background())
		fmt.Println("mom-host: jobs serving (nightly followup bound)")
	} else {
		fmt.Println("mom-host: jobs disabled (MOM_MAILER_URL unset)")
	}
	addr := os.Getenv("MOM_ADDR")
	if addr == "" {
		addr = "127.0.0.1:18080"
	}
	fmt.Println("mom-host: serving", addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		fmt.Fprintln(os.Stderr, "mom-host:", err)
		os.Exit(1)
	}
}
