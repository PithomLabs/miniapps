package demo

import (
	"context"
	"errors"
	"strings"

	"github.com/PithomLabs/miniapp-studio/runtime/execa"
	"github.com/PithomLabs/miniapp-studio/sdk"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// tenantOf resolves the ambient v3 tenant (installed by executor
// ingress/worker boundaries — exactly ONE tenant channel; handlers
// never take tenant from payloads).
func tenantOf(ctx context.Context) (string, error) {
	tn := execa.TenantFromContext(ctx)
	if tn == "" {
		return "", errors.New("demo: no tenant in context")
	}
	return tn, nil
}

// insertRequest stores one request row in the Command's transaction
// (tenant-scoped PK insert; duplicates fail the tx — the
// continuation-atomicity proof leans on exactly this).
func insertRequest(w sdk.Writer, id, title string) error {
	tn, err := tenantOf(w.Context())
	if err != nil {
		return err
	}
	_, err = w.DB().Exec(w.Context(),
		`INSERT INTO service_requests (id, tenant_id, title, status)
		VALUES ($1, $2, $3, 'new')`, id, tn, title)
	if err != nil {
		if isDuplicate(err) {
			return errDuplicateID
		}
		return err
	}
	return nil
}

// getRequest reads one request row (tenant-scoped; foreign or
// missing rows are uniformly not-found — no cross-tenant oracle).
func getRequest(r sdk.Reader, id string) (ServiceRequest, error) {
	tn, err := tenantOf(r.Context())
	if err != nil {
		return ServiceRequest{}, err
	}
	var out ServiceRequest
	err = r.DB().QueryRow(r.Context(),
		`SELECT id, title, status FROM service_requests
		WHERE id = $1 AND tenant_id = $2`, id, tn).Scan(&out.ID, &out.Title, &out.Status)
	if err != nil {
		if isNoRows(err) {
			return ServiceRequest{}, errNotFound
		}
		return ServiceRequest{}, err
	}
	return out, nil
}

// isDuplicate reports unique/PK violations (typed pgx match first,
// message fallback if the runtime adapter rewords — pinned by the
// atomicity test either way).
func isDuplicate(err error) bool {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return true
	}
	return err != nil && (strings.Contains(err.Error(), "duplicate key") ||
		strings.Contains(err.Error(), "23505"))
}

// isNoRows reports empty results the same way.
func isNoRows(err error) bool {
	if errors.Is(err, pgx.ErrNoRows) {
		return true
	}
	return err != nil && strings.Contains(err.Error(), "no rows")
}
