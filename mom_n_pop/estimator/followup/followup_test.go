package followup

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	"github.com/PithomLabs/miniapp-studio/t1/providerkit"
)

type allowAll struct{}

func (allowAll) Allows(context.Context, authz.Permission) (bool, error) { return true, nil }

func testStores() *minirun.Stores {
	s := minirun.MemoryStores()
	s.Authz = allowAll{}
	return s
}

type simSender struct {
	mu    sync.Mutex
	calls []sentCall
	sent  map[string]string
	fail  error // definite failure (returned without recording)
	ambig error // ambiguous failure (recorded, then lost)
}

type sentCall struct{ to, subject, body, key string }

func (s *simSender) Issue(_ context.Context, to, subject, body, key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sent == nil {
		s.sent = map[string]string{}
	}
	s.calls = append(s.calls, sentCall{to, subject, body, key})
	if s.fail != nil {
		return "", s.fail
	}
	if ref, ok := s.sent[key]; ok {
		return ref, nil
	}
	s.sent[key] = "prov-ref-1"
	if s.ambig != nil {
		return "", s.ambig
	}
	return "prov-ref-1", nil
}

func (s *simSender) Query(_ context.Context, key string) (providerkit.DeliveryState, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ref, ok := s.sent[key]; ok {
		return providerkit.DeliveryConfirmed, ref, nil
	}
	return providerkit.DeliveryUnknown, "", nil
}

func TestFollowup_SendOnce(t *testing.T) {
	sender := &simSender{}
	args := Args{Tenant: "acme", LeadID: "l-1", Channel: "sms", To: "+1555", LeadName: "Ana"}
	if err := args.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := Send(context.Background(), testStores(), sender, args, "op-1"); err != nil {
		t.Fatal(err)
	}
	if len(sender.calls) != 1 {
		t.Fatalf("sent %d times, want 1", len(sender.calls))
	}
}

func TestFollowup_RedeliveryDedups(t *testing.T) {
	s := testStores()
	sender := &simSender{}
	args := Args{Tenant: "acme", LeadID: "l-1", Channel: "sms", To: "+1555", LeadName: "Ana"}
	for i := 0; i < 3; i++ {
		if err := Send(context.Background(), s, sender, args, "op-1"); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	if len(sender.calls) != 1 {
		t.Fatalf("sent %d times over 3 deliveries, want exactly 1", len(sender.calls))
	}
}

func TestFollowup_ChannelIsolates(t *testing.T) {
	s := testStores()
	sender := &simSender{}
	base := Args{Tenant: "acme", LeadID: "l-1", LeadName: "Ana", To: "x"}
	for _, ch := range []string{"sms", "email"} {
		args := base
		args.Channel = ch
		if err := Send(context.Background(), s, sender, args, "op-1"); err != nil {
			t.Fatal(err)
		}
	}
	if len(sender.calls) != 2 {
		t.Fatalf("sent %d times, want 2 (one per channel)", len(sender.calls))
	}
}

func TestFollowup_Validation(t *testing.T) {
	for _, bad := range []Args{
		{},
		{Tenant: "t"},
		{Tenant: "t", LeadID: "l"},
		{Tenant: "t", LeadID: "l", Channel: "pigeon"},
	} {
		if err := bad.Validate(); err == nil {
			t.Fatalf("args %+v accepted", bad)
		}
	}
}

func TestFollowup_AmbiguousUnknownThenReconcile(t *testing.T) {
	s := testStores()
	sender := &simSender{ambig: &providerkit.Error{Ambiguous: true, Code: "transport"}}
	args := Args{Tenant: "acme", LeadID: "l-9", Channel: "sms", To: "+1555", LeadName: "Ana"}
	err := Send(context.Background(), s, sender, args, "op-1")
	var unknown *minirun.EffectUnknownError
	if !errors.As(err, &unknown) {
		t.Fatalf("send = %v, want EffectUnknownError", err)
	}
	out, err := ReconcileSend(context.Background(), s, sender, args, "op-1")
	if err != nil {
		t.Fatal(err)
	}
	if out != "confirmed" {
		t.Fatalf("reconcile = %q", out)
	}
	// Replay after resolve resends nothing.
	if err := Send(context.Background(), s, sender, args, "op-1"); err != nil {
		t.Fatalf("replay: %v", err)
	}
	if len(sender.calls) != 1 {
		t.Fatalf("sent %d times, want 1", len(sender.calls))
	}
}

func TestFollowup_DefiniteFailsTerminal(t *testing.T) {
	s := testStores()
	sender := &simSender{fail: &providerkit.Error{Code: "refused"}}
	args := Args{Tenant: "acme", LeadID: "l-8", Channel: "sms", To: "+1555", LeadName: "Ana"}
	err := Send(context.Background(), s, sender, args, "op-1")
	var failed *minirun.EffectFailedError
	if !errors.As(err, &failed) {
		t.Fatalf("send = %v, want EffectFailedError", err)
	}
	out, err := ReconcileSend(context.Background(), s, sender, args, "op-1")
	if err != nil {
		t.Fatal(err)
	}
	if out != "failed" {
		t.Fatalf("reconcile = %q, want failed", out)
	}
}

func TestFollowup_HeldWhenIndeterminate(t *testing.T) {
	s := testStores()
	sender := &simSender{ambig: &providerkit.Error{Ambiguous: true, Code: "transport"}}
	args := Args{Tenant: "acme", LeadID: "l-7", Channel: "sms", To: "+1555", LeadName: "Ana"}
	if err := Send(context.Background(), s, sender, args, "op-1"); err == nil {
		t.Fatal("expected unknown error")
	}
	// Provider lost its log: nothing recorded under the key.
	sender.sent = map[string]string{}
	out, err := ReconcileSend(context.Background(), s, sender, args, "op-1")
	if err != nil {
		t.Fatal(err)
	}
	if out != "held" {
		t.Fatalf("reconcile = %q, want held", out)
	}
}
