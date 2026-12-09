package budgets

// Limits is the P5-consumed agent-behavior policy: turn, model-call,
// tool-call, repeat-signature, and response-size envelopes. Pure data
// + pure assessment (no I/O): P4 proves the policy evaluates; P5
// wires enforcement into the agent runtime. A negative limit means
// unbounded; zero blocks everything of that kind.
type Limits struct {
	Turns         int
	ModelCalls    int
	ToolCalls     int
	RepeatSig     int
	ResponseBytes int64
}

// Usage reports one run's consumption in Limits units.
type Usage struct {
	Turns         int
	ModelCalls    int
	ToolCalls     int
	RepeatSig     int
	ResponseBytes int64
}

// Assess returns ok=false with the violated envelope name when usage
// exceeds any non-negative limit. Pure: same input, same verdict.
func (l Limits) Assess(u Usage) (bool, string) {
	checks := []struct {
		name  string
		limit int64
		used  int64
	}{
		{"turns", int64(l.Turns), int64(u.Turns)},
		{"model_calls", int64(l.ModelCalls), int64(u.ModelCalls)},
		{"tool_calls", int64(l.ToolCalls), int64(u.ToolCalls)},
		{"repeat_signature", int64(l.RepeatSig), int64(u.RepeatSig)},
		{"response_bytes", l.ResponseBytes, u.ResponseBytes},
	}
	for _, c := range checks {
		if c.limit >= 0 && c.used > c.limit {
			return false, c.name
		}
	}
	return true, ""
}
