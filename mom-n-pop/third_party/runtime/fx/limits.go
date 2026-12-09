package fx

// Authoritative provider limiter (v3 §11.3, AP1-ACC): the
// effective declared bound (rate and/or concurrency) enforced
// across workers/attempts by ONE authority (these PG-backed
// primitives — no kernel primitives, Miniapp-owned userland
// tables). Scope keys are tenant-qualified declaration scopes
// (tenant from the trusted effect key, never input).
//
// Discipline: acquire BEFORE the provider call; exhaustion
// returns Held (lease-paced redelivery — never spin, never
// bypass, never a silent drop). Slots self-heal at TTL expiry
// (crashed holders temporarily reduce capacity, never exceed
// it). Rate buckets are windowed + self-cleaning. Unspecified
// limits claim nothing (no enforcement); NoProviderLimit is
// declaration trust (like Classify — the adapter asserts an
// evidence-backed provider contract; review-time, not
// runtime-verifiable). Deployment-stricter bounds are a
// documented residual (no profile knob exists yet —
// effective == declared until one does).

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	sdk "github.com/PithomLabs/miniapp-studio/sdk"
)

// ConcSlotTTL bounds leaked-slot lifetime (provisional,
// guard-pinned: attempts realistically end far sooner (turn
// leases/statement timeouts kill them first); a slot expiring
// mid-attempt transiently over-admits by one — accepted bound).
const ConcSlotTTL = 10 * time.Minute

// limitScope keys one quota namespace (tenant-qualified).
func limitScope(tenant, declared string) string {
	return tenant + "\x1f" + declared
}

// ValidateLimits enforces §11.3 declaration rules (fail-fast at
// host wiring via ValidateDeclaration, never at call time).
func ValidateLimits(lim sdk.Limits) error {
	concFinite := lim.MaxConcurrency.State == sdk.LimitFinite
	rateFinite := lim.Rate.State == sdk.LimitFinite
	if !concFinite && !rateFinite {
		return nil // no claim — nothing to enforce
	}
	if lim.Scope == "" {
		return fmt.Errorf("fx: finite limits need a non-empty scope")
	}
	if strings.ContainsAny(lim.Scope, "\x1f\x00") {
		return fmt.Errorf("fx: limit scope carries a namespace separator")
	}
	if concFinite && lim.MaxConcurrency.Value == 0 {
		return fmt.Errorf("fx: finite concurrency needs a positive value")
	}
	if rateFinite && (lim.Rate.Requests == 0 || lim.Rate.PerNanos <= 0) {
		return fmt.Errorf("fx: finite rate needs positive requests + window")
	}
	return nil
}

// acquireRate consumes one rate token (windowed bucket).
// Returns held=true when the window is exhausted.
//
// DECLARED PROPERTY (M-05): fixed windows admit a bounded
// 2× boundary burst — max requests at the end of window N
// plus max at the start of window N+1 (2×max within a
// sub-window span). Inherent to fixed windows (not a bug);
// providers needing strict sliding-window caps must declare
// tighter bounds. Pinned by TestFxRateBurstDeclared.
func acquireRate(ctx context.Context, pool *pgxpool.Pool, scope string, max uint64, perNanos int64) (held bool, err error) {
	perSecs := float64(perNanos) / 1e9
	tx, err := pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Opportunistic stale-window cleanup (bounded table).
	if _, err := tx.Exec(ctx, `DELETE FROM miniapp_fx_rate
WHERE scope = $1 AND window_start < now() - make_interval(secs => $2 * 2)`,
		scope, perSecs); err != nil {
		return false, err
	}
	var used int64
	err = tx.QueryRow(ctx, `INSERT INTO miniapp_fx_rate AS b (scope, window_start, used)
VALUES ($1, to_timestamp(floor(extract(epoch from now()) / $2) * $2), 1)
ON CONFLICT (scope, window_start) DO UPDATE SET used = b.used + 1
WHERE b.used < $3
RETURNING b.used`, scope, perSecs, int64(max)).Scan(&used)
	if err != nil {
		// No row returned ⟺ the WHERE refused (exhausted) or
		// a real error — distinguish by re-reading.
		var n int64
		if rerr := tx.QueryRow(ctx, `SELECT used FROM miniapp_fx_rate
WHERE scope = $1 AND window_start = to_timestamp(floor(extract(epoch from now()) / $2) * $2)`,
			scope, perSecs).Scan(&n); rerr == nil && n >= int64(max) {
			_ = tx.Commit(ctx)
			return true, nil
		}
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return false, nil
}

// acquireLimits enforces the declared finite bounds (most
// restrictive applies — rate AND concurrency both acquired;
// either exhausted holds). No-op for unspecified/absent
// limits. Returns the concurrency release (no-op when
// unacquired) or a HeldError (a consumed rate token is NOT
// refunded on subsequent conc-exhaustion — conservative:
// over-counting only throttles earlier, never exceeds).
func acquireLimits(ctx context.Context, pool *pgxpool.Pool, tenant string, lim sdk.Limits) (func(context.Context), error) {
	noop := func(context.Context) {}
	rateFinite := lim.Rate.State == sdk.LimitFinite
	concFinite := lim.MaxConcurrency.State == sdk.LimitFinite
	if !rateFinite && !concFinite {
		return noop, nil
	}
	scope := limitScope(tenant, lim.Scope)
	if rateFinite {
		held, err := acquireRate(ctx, pool, scope, lim.Rate.Requests, lim.Rate.PerNanos)
		if err != nil {
			return noop, err
		}
		if held {
			return noop, &HeldError{Reason: "provider rate limit exhausted; redrive",
				Evidence: scope}
		}
	}
	if concFinite {
		release, held, err := acquireConc(ctx, pool, scope, lim.MaxConcurrency.Value)
		if err != nil {
			return noop, err
		}
		if held {
			return noop, &HeldError{Reason: "provider concurrency exhausted; redrive",
				Evidence: scope}
		}
		return release, nil
	}
	return noop, nil
}

// acquireConc takes one concurrency slot (leased holder).
// Returns (release, held). Exhaustion ⟹ held (no slot taken).
// Decisions count live slots (crashed holders expire out —
// the conc row is a LOCK ANCHOR (serializes slot-takers),
// never a counter; M-05 removed the misleading active column).
func acquireConc(ctx context.Context, pool *pgxpool.Pool, scope string, max uint64) (release func(context.Context), held bool, err error) {
	noop := func(context.Context) {}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return noop, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `INSERT INTO miniapp_fx_conc (scope) VALUES ($1)
ON CONFLICT DO NOTHING`, scope); err != nil {
		return noop, false, err
	}
	var one int
	if err := tx.QueryRow(ctx, `SELECT 1 FROM miniapp_fx_conc WHERE scope = $1 FOR UPDATE`,
		scope).Scan(&one); err != nil {
		return noop, false, err
	}
	// Reconcile crashed holders (expired slots don't count).
	if _, err := tx.Exec(ctx, `DELETE FROM miniapp_fx_slots WHERE scope = $1 AND expires_at <= now()`,
		scope); err != nil {
		return noop, false, err
	}
	var active int64
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM miniapp_fx_slots WHERE scope = $1`,
		scope).Scan(&active); err != nil {
		return noop, false, err
	}
	if active >= int64(max) {
		_ = tx.Commit(ctx)
		return noop, true, nil
	}
	var hb [8]byte
	if _, err := rand.Read(hb[:]); err != nil {
		return noop, false, err
	}
	holder := hex.EncodeToString(hb[:])
	if _, err := tx.Exec(ctx, `INSERT INTO miniapp_fx_slots (scope, holder, expires_at)
VALUES ($1, $2, now() + make_interval(secs => $3))`,
		scope, holder, ConcSlotTTL.Seconds()); err != nil {
		return noop, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return noop, false, err
	}
	return func(rctx context.Context) {
		_, _ = pool.Exec(rctx, `DELETE FROM miniapp_fx_slots WHERE scope = $1 AND holder = $2`,
			scope, holder)
	}, false, nil
}
