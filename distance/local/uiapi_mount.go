package local

import (
	"fmt"

	"github.com/PithomLabs/miniapps/distance/core/auth"
	"github.com/PithomLabs/miniapps/distance/core/uiapi"
	"github.com/PithomLabs/miniapps/distance/db/machine"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	riverqueue "github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
)

// coreDeps builds the shared Core service triple over one pool:
// an insert-only River client (job enqueue; no workers run here —
// same empty-config construction as the seeder), the Core tenant
// auth, and the conversation machine. Both Core mounts (agent API,
// UI API) build from this helper so the construction never drifts.
func coreDeps(pool *pgxpool.Pool) (*riverqueue.Client[pgx.Tx], t1river.TenantAuth, *machine.Machine, error) {
	client, err := riverqueue.NewClient(riverpgxv5.New(pool), &riverqueue.Config{})
	if err != nil {
		return nil, nil, nil, err
	}
	return client, auth.CoreTenantAuth{Store: store.New(pool)}, machine.New(pool), nil
}

// MountUIAPI mounts the narrow Role 2b UI service on a Core-role
// server. Core role ONLY (the UI process calls it; the UI port
// never serves it). token is the raw UI-process service credential
// (only its hash is kept; bytes never reach logs). Tenant, project,
// and contact pin the demo identity (served from seed constants by
// the launcher — never parsed from requests).
func (s *Server) MountUIAPI(token []byte, tenant, project, contact string) error {
	if s.Role != RoleCore {
		return fmt.Errorf("local: UI API mounts on core only (role %q)", s.Role)
	}
	if s.uiAPI != nil {
		return fmt.Errorf("local: UI API already mounted")
	}
	client, ta, mach, err := coreDeps(s.Pool)
	if err != nil {
		return err
	}
	api, err := uiapi.New(uiapi.Config{
		Pool: s.Pool, River: client, Auth: ta, Machine: mach,
		ServiceToken: token, Tenant: tenant, Project: project, Contact: contact,
	})
	if err != nil {
		return err
	}
	s.uiAPI = api.Routes()
	return nil
}
