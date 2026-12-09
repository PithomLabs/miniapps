// Package followup implements Golden Path slice B: customer
// follow-up delivery with exactly-once LOGICAL execution. Each
// (tenant, lead, channel) send is one minirun effect: redelivery
// replays the recorded outcome instead of re-sending; ambiguous
// provider outcomes journal UNKNOWN for ReconcileSend (never
// misrecorded FAILED, never blind-retried).
package followup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/journal"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	"github.com/PithomLabs/miniapp-studio/t1/providerkit"
)

// Args describes one follow-up send.
type Args struct {
	Tenant   string
	LeadID   string
	LeadName string
	Channel  string // "sms" | "email"
	To       string
}

// Validate enforces the narrow contract (unknown channels fail
// closed — no silent provider routing).
func (a Args) Validate() error {
	if a.Tenant == "" || a.LeadID == "" || a.To == "" {
		return errors.New("followup: tenant, lead, and destination required")
	}
	if a.Channel != "sms" && a.Channel != "email" {
		return fmt.Errorf("followup: unknown channel %q", a.Channel)
	}
	return nil
}

// Sender delivers one message, returning a provider reference.
// Production senders wrap providerkit clients; tests use fakes.
// Sender is the reconcilable provider contract shared by every
// effect adapter (see providerkit.Sender).
type Sender = providerkit.Sender

func content(a Args) (subject, body string) {
	subject = "Following up from Mom-n-Pop"
	body = "Hi " + a.LeadName + ", just checking in on your estimate request."
	return subject, body
}

// Send delivers the follow-up as one logical effect per (tenant,
// lead, channel): concurrent or repeated deliveries converge on a
// single journaled outcome (K5 idempotency), replayed to losers.
// Confirmed sends journal CONFIRMED; definite provider failures
// journal FAILED; ambiguous outcomes journal UNKNOWN for
// ReconcileSend — never blind retry, never misrecorded failure.
// Actor attributes the run.
//
// "Exactly once" means exactly-once LOGICAL execution: the journal
// admits one outcome per op. Provider-side, safety comes from the
// stable idempotency key every send carries (providers dedupe on
// it); a bare provider without key support can still double-fire
// on UNKNOWN+retry, which reconcile exists to prevent.
func Send(ctx context.Context, s *minirun.Stores, sender Sender, args Args, actor string) error {
	if err := args.Validate(); err != nil {
		return err
	}
	if actor == "" {
		return errors.New("followup: actor required")
	}
	subject, body := content(args)
	to := args.To
	key := ProviderKey(args.Tenant, args.LeadID, args.Channel)
	return minirun.DoEffect(ctx, s, effectSpec(args, actor), func(minirun.AttemptCtx) (string, string, error) {
		ref, err := sender.Issue(ctx, to, subject, body, key)
		if err != nil {
			if providerkit.Ambiguous(err) {
				return journal.StateUnknown,
					"ambiguous provider outcome (reconcile, do not retry blindly): " + err.Error(),
					nil
			}
			return "", "", err
		}
		return journal.StateConfirmed, ref, nil
	})
}

// ProviderKey renders the stable provider idempotency key for one
// follow-up (one key per tenant/lead/channel).
func ProviderKey(tenant, leadID, channel string) string {
	return tenant + "\x00followup\x00" + leadID + "\x00" + channel
}

func effectSpec(args Args, actor string) minirun.EffectSpec {
	return minirun.EffectSpec{
		Op: minirun.Key{
			Tenant:    args.Tenant,
			Namespace: "followup",
			Key:       args.LeadID + "/" + args.Channel,
		},
		Perm: authz.Permission{
			Subject:   actor,
			Object:    args.Tenant + "/followup/" + args.LeadID,
			Operation: "send",
		},
		Actor: actor,
		Lease: time.Minute,
	}
}

// ReconcileSend resolves an UNKNOWN follow-up via the provider.
// Outcomes mirror issuance reconcile: "confirmed" (accepted; later
// Sends replay without resending), "failed" (positively rejected),
// "held" (provider cannot say — no state change), "none" (never
// attempted), "in-progress" (attempt live — left alone).
func ReconcileSend(ctx context.Context, s *minirun.Stores, sender Sender, args Args, actor string) (string, error) {
	if err := args.Validate(); err != nil {
		return "", err
	}
	if actor == "" {
		return "", errors.New("followup: actor required")
	}
	spec := effectSpec(args, actor)
	eff, err := s.Journal.Lookup(ctx, spec.Op)
	if err != nil {
		if errors.Is(err, journal.ErrNoEffect) {
			return "none", nil
		}
		return "", fmt.Errorf("followup: reconcile lookup: %w", err)
	}
	switch eff.State {
	case journal.StateConfirmed:
		return "confirmed", nil
	case journal.StateFailed:
		return "failed", nil
	case journal.StateUnknown:
		// Resolve below.
	case journal.StatePending, journal.StateAttempting:
		return "in-progress", nil
	default:
		return "", fmt.Errorf("followup: send in state %q", eff.State)
	}
	state, pev, err := sender.Query(ctx, ProviderKey(args.Tenant, args.LeadID, args.Channel))
	if err != nil {
		return "", fmt.Errorf("followup: provider query: %w", err)
	}
	if strings.TrimSpace(pev) == "" {
		pev = "provider reported " + string(state)
	}
	switch state {
	case providerkit.DeliveryConfirmed:
		if err := minirun.DoResolve(ctx, s, spec, s.Authz, journal.StateConfirmed, pev); err != nil {
			return "", fmt.Errorf("followup: resolve confirmed: %w", err)
		}
	case providerkit.DeliveryFailed:
		if err := minirun.DoResolve(ctx, s, spec, s.Authz, journal.StateFailed, pev); err != nil {
			return "", fmt.Errorf("followup: resolve failed: %w", err)
		}
	case providerkit.DeliveryUnknown:
		return "held", nil
	default:
		return "", fmt.Errorf("followup: provider reported state %q", state)
	}
	return string(state), nil
}
