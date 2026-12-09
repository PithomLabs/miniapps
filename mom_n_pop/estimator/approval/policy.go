package approval

import (
	"github.com/PithomLabs/miniapp-studio/t1/policy"
)

// DecisionFacts carries one approval decision for policy evaluation.
// All fields are app-owned meaning; the policy only aggregates.
type DecisionFacts struct {
	Tenant         string // caller tenant (session/identity)
	ApprovalTenant string // request tenant (stored at Submit)
	Asker          string // principal that requested approval
	Decider        string // principal attempting to decide
	Approved       bool   // requested verdict
}

// DefaultPolicy is the reference separation-of-duties policy: the
// requester cannot decide their own request, unknown deciders and
// cross-tenant decisions are refused, everything else is allowed.
// Deployments override roles by composing their own Policy
// (see Flow Config.Policy) — rules here are the safe default, not
// the platform's authorization truth.
func DefaultPolicy() policy.Policy[DecisionFacts] {
	return policy.New(
		policy.Rule[DecisionFacts]{Name: "tenant-match", Decide: func(f DecisionFacts) policy.Verdict {
			if f.Tenant != f.ApprovalTenant {
				return policy.Deny("cross-tenant decision refused")
			}
			return policy.Skip()
		}},
		policy.Rule[DecisionFacts]{Name: "known-decider", Decide: func(f DecisionFacts) policy.Verdict {
			if f.Decider == "" {
				return policy.Deny("unknown decider refused")
			}
			return policy.Skip()
		}},
		policy.Rule[DecisionFacts]{Name: "separation-of-duties", Decide: func(f DecisionFacts) policy.Verdict {
			if f.Decider != "" && f.Decider == f.Asker {
				return policy.Deny("requester cannot decide their own request")
			}
			return policy.Skip()
		}},
		policy.Rule[DecisionFacts]{Name: "eligible-decider", Decide: func(f DecisionFacts) policy.Verdict {
			return policy.Allow("eligible decider")
		}},
	)
}
