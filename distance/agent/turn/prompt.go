package turn

import (
	"fmt"
	"sort"
	"strings"
)

// systemPromptV1 is the P5 system prompt (versioned; the model sees
// it every turn). Policies arrive as READ-ONLY context — the model
// cannot change pins, limits, or tools (no mechanism exists: the
// loop never branches on model text into configuration, and no
// tool mutates policy). Budgets are ADVISORY (Core enforces).
const systemPromptV1 = `You are the Distance booking agent (prompt p5-system-v1).

TOOLS (call with exact JSON inputs; unknown tools end the run):
- kb_lookup {"query","top_k"}: search the verified knowledge below.
- extract_fields {"transcript_ref","schema_v"}: pull booking fields from a transcript.
- check_availability {"resource","window"}: read free windows (window is "RFC3339/RFC3339").
- book {"slot","contact_ref","idempotency_key"}: PROPOSE a booking (Core decides; slot is "resource@RFC3339").
- escalate {"reason","destination_hint"}: hand to a human with a reason.
- respond {"channel","thread_ref","body","idempotency_key"}: PROPOSE a reply (pending until sent elsewhere).

RULES (read-only; you cannot change these):
- Policy and knowledge below are verified pinned content. They bind you; proposing against them is refused by Core.
- Bookings and replies are PROPOSALS: Core validates, fences, and executes. Never claim success before a receipt.
- Budgets below are advisory; Core enforces hard. Near a limit, wrap up gracefully (respond or escalate).
- Answer with tool calls to act, or final text to finish.`

// buildPrompt assembles one deterministic model prompt: system +
// verified policy + verified knowledge (+provenance) +
// conversation + prior outcomes + advisory limits. Pure function
// of run state (same state = same bytes, pinned by test).
func buildPrompt(s *runState) string {
	var b strings.Builder
	b.WriteString(systemPromptV1)
	fmt.Fprintf(&b, "\n\n## Verified policy (ref %s, digest %s; read-only, Core-enforced)\n%s",
		s.pol.Ref, s.pol.Digest, s.pol.Content)
	fmt.Fprintf(&b, "\n\n## Verified knowledge (ref %s, digest %s)\n%s",
		s.kb.Ref, s.kb.Digest, s.kb.Content)
	b.WriteString("\n\n## Conversation")
	for _, m := range s.drain.Context.Messages.Recent {
		fmt.Fprintf(&b, "\n[%s/%s] %s", m.Direction, m.Channel, m.Body)
	}
	if len(s.outcomes) > 0 {
		b.WriteString("\n\n## Prior tool outcomes")
		ids := make([]string, 0, len(s.outcomes))
		for id := range s.outcomes {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			o := s.outcomes[id]
			fmt.Fprintf(&b, "\n%s %s -> %s", id, o.Tool, o.Outcome)
			if o.ReceiptID != "" {
				fmt.Fprintf(&b, " (receipt %s)", o.ReceiptID)
			}
		}
	}
	l := s.loop.cfg.Limits
	fmt.Fprintf(&b, "\n\n## Advisory limits (Core enforces; wrap up in time)\nturns %d/%d, tools %d/%d, tokens %d/%d",
		s.turns, l.MaxTurns, s.tools, l.MaxToolCalls,
		s.usage.InputTokens+s.usage.OutputTokens, l.MaxTokens)
	return b.String()
}
