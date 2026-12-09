package tools

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// kbInput mirrors v1.KBLookupInput (query + top_k≤5). The mirror is
// pinned against v1.DecodeInput by the alignment test.
type kbInput struct {
	Query string `json:"query"`
	TopK  int    `json:"top_k"`
}

// Passage is one retrieved KB passage with its document position
// and deterministic overlap score.
type Passage struct {
	Index int    `json:"index"`
	Text  string `json:"text"`
	Score int    `json:"score"`
}

// KBOutput is the kb_lookup result: ranked passages plus the
// provenance of the content they came from (verified KB digest).
type KBOutput struct {
	Query      string            `json:"query"`
	Passages   []Passage         `json:"passages"`
	Provenance map[string]string `json:"provenance"`
}

// maxTopK mirrors v1.MaxTopK (pinned by the alignment test: the
// agent refuses top_k=6 exactly like v1 does).
const maxTopK = 5

// kbLookup runs agent-local retrieval over the verified KB content:
// split on blank lines, score by query-term overlap (lowercased),
// rank score-desc/document-order-asc, take top_k. Pure +
// deterministic. Zero matches is a valid empty result (not an
// error). No KB loaded refuses (lookup without verified content
// would answer from nothing).
func (r *Runner) kbLookup(raw json.RawMessage) (KBOutput, error) {
	var in kbInput
	if err := decodeStrict(raw, &in); err != nil {
		return KBOutput{}, fmt.Errorf("%w: kb_lookup: %v", ErrBadInput, err)
	}
	if in.Query == "" {
		return KBOutput{}, fmt.Errorf("%w: kb_lookup.query: required", ErrBadInput)
	}
	if in.TopK < 1 || in.TopK > maxTopK {
		return KBOutput{}, fmt.Errorf("%w: kb_lookup.top_k: want 1..%d", ErrBadInput, maxTopK)
	}
	if r.kb == nil {
		return KBOutput{}, fmt.Errorf("%w: kb_lookup: no verified knowledge loaded", ErrRefused)
	}
	terms := strings.Fields(strings.ToLower(in.Query))
	passages := splitPassages(string(r.kb.Content))
	type scored struct {
		idx   int
		text  string
		score int
	}
	var hits []scored
	for i, p := range passages {
		low := strings.ToLower(p)
		score := 0
		for _, t := range terms {
			score += strings.Count(low, t)
		}
		if score > 0 {
			hits = append(hits, scored{i, p, score})
		}
	}
	sort.Slice(hits, func(a, b int) bool {
		if hits[a].score != hits[b].score {
			return hits[a].score > hits[b].score
		}
		return hits[a].idx < hits[b].idx
	})
	out := KBOutput{
		Query:      in.Query,
		Passages:   []Passage{},
		Provenance: map[string]string{"ref": r.kb.Ref, "digest": r.kb.Digest},
	}
	for i := range hits {
		if i >= in.TopK {
			break
		}
		out.Passages = append(out.Passages, Passage{Index: hits[i].idx, Text: hits[i].text, Score: hits[i].score})
	}
	return out, nil
}

// splitPassages cuts content on blank lines (markdown paragraphs);
// empty fragments are dropped, positions index the kept list.
func splitPassages(content string) []string {
	var out []string
	for _, p := range strings.Split(content, "\n\n") {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}
