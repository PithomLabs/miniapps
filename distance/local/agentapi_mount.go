package local

import (
	"fmt"

	"github.com/PithomLabs/miniapps/distance/core/agentapi"
	riverqueue "github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
)

// MountAgentAPI mounts the Role 2b agent service on a Core-role
// server. Core role ONLY (a non-Core mount fails loud — the UI port
// must never serve the agent API). bootstrap is the raw per-boot
// drain credential (only its hash is kept; the caller owns the
// bytes and they never reach logs).
//
// The River client is insert-only here (proposal job enqueue; no
// workers run in this process — the same empty-config
// construction as the seeder). Availability is the deterministic
// empty fixture: local/dev owns no provider inventory (the live
// seam arrives with provider-backed Core, out of P5 scope).
func (s *Server) MountAgentAPI(bootstrap []byte) error {
	if s.Role != RoleCore {
		return fmt.Errorf("local: agent API mounts on core only (role %q)", s.Role)
	}
	if s.agentAPI != nil {
		return fmt.Errorf("local: agent API already mounted")
	}
	client, err := riverqueue.NewClient(riverpgxv5.New(s.Pool), &riverqueue.Config{})
	if err != nil {
		return err
	}
	api, err := agentapi.New(agentapi.Config{
		Pool:           s.Pool,
		River:          client,
		BootstrapToken: bootstrap,
		Avail:          agentapi.NewFakeAvailability(nil),
	})
	if err != nil {
		return err
	}
	s.agentAPI = api.Routes()
	return nil
}
