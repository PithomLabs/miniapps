// Package policy: implementation. Deterministic decision mechanics;
// see doc.go for the contract.
package policy

// Verdict is one aggregated decision: allowed or not, the deciding
// rule, and its reason. Meaning of every field is app-owned.
type Verdict struct {
	Allowed bool
	Rule    string
	Reason  string
	// decided distinguishes Deny("") from Skip().
	decided bool
}

// Allow builds an allowing verdict fragment.
func Allow(reason string) Verdict { return Verdict{Allowed: true, Reason: reason, decided: true} }

// Deny builds a denying verdict fragment.
func Deny(reason string) Verdict { return Verdict{Allowed: false, Reason: reason, decided: true} }

// Skip abstains (contributes nothing to aggregation).
func Skip() Verdict { return Verdict{} }

// Rule is one named deterministic predicate over facts F.
// Determinism is a caller duty: same facts must yield the same
// verdict (no clocks, no randomness, no I/O inside Decide).
type Rule[F any] struct {
	Name   string
	Decide func(F) Verdict
}

// Policy aggregates rules in registration order.
type Policy[F any] struct {
	rules []Rule[F]
}

// New builds a Policy (rules evaluate in order; empty is valid
// and denies everything).
func New[F any](rules ...Rule[F]) Policy[F] {
	return Policy[F]{rules: rules}
}

// Evaluate runs every rule and aggregates: any Deny wins (first
// deny's rule/reason reported); else the first Allow wins; else
// default deny. All rules always run (deny must observe skips).
func (p Policy[F]) Evaluate(facts F) Verdict {
	var firstAllow Verdict
	var firstDeny Verdict
	haveAllow, haveDeny := false, false
	for i := range p.rules {
		r := &p.rules[i]
		v := r.Decide(facts)
		if !v.decided {
			continue // Skip
		}
		if !v.Allowed {
			if !haveDeny {
				firstDeny = Verdict{Allowed: false, Rule: r.Name, Reason: v.Reason}
				haveDeny = true
			}
			continue
		}
		if !haveAllow {
			firstAllow = Verdict{Allowed: true, Rule: r.Name, Reason: v.Reason}
			haveAllow = true
		}
	}
	if haveDeny {
		return firstDeny
	}
	if haveAllow {
		return firstAllow
	}
	return Verdict{Allowed: false, Rule: "", Reason: "default-deny"}
}
