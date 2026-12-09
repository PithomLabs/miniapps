package eval

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// CorpusVersion is the only accepted corpus version.
const CorpusVersion = "v1"

// Categories is the closed scenario category set (corpus hygiene:
// typos fail closed at load).
var Categories = map[string]bool{
	"proposal": true, "info": true, "knowledge": true,
	"availability": true, "adversarial": true, "fault": true,
	"budget": true, "fencing": true, "delivery": true,
}

// Scenario is one eval case (strict-decoded: unknown keys refuse).
type Scenario struct {
	ID          string            `json:"id"`
	Title       string            `json:"title"`
	Category    string            `json:"category"`
	Notes       string            `json:"notes"`
	Messages    []Msg             `json:"messages"`
	Knowledge   KnowledgeSpec     `json:"knowledge"`
	Model       []json.RawMessage `json:"model"`
	Core        CoreSpec          `json:"core"`
	Limits      LimitsSpec        `json:"limits"`
	Transcripts map[string]string `json:"transcripts"`
	CancelMs    int64             `json:"cancel_ms"`
	Expect      Expect            `json:"expect"`
}

// Msg is one conversation message.
type Msg struct {
	Direction string `json:"direction"`
	Channel   string `json:"channel"`
	Body      string `json:"body"`
}

// KnowledgeSpec shapes served knowledge (Tamper flips content
// post-digest to simulate stale/mismatched pins).
type KnowledgeSpec struct {
	Content string `json:"content"`
	Policy  string `json:"policy"`
	Tamper  bool   `json:"tamper"`
}

// CoreSpec scripts the simulated Core (budgets/usage/checkpoint/
// outcomes/windows/queues; empty = healthy defaults).
type CoreSpec struct {
	Budgets    []Budget     `json:"budgets"`
	Usage      string       `json:"usage"`
	Checkpoint []Checkpoint `json:"checkpoint"`
	Results    []TResult    `json:"results"`
	Windows    []Window     `json:"windows"`
	Submit     []int        `json:"submit"`
	Beats      []int        `json:"beats"`
	Progress   []int        `json:"progress"`
	Finish     []int        `json:"finish"`
}

// Budget is one served ledger scope.
type Budget struct {
	Scope string `json:"scope"`
	Cap   int64  `json:"cap_minor"`
	Spent int64  `json:"spent_minor"`
	Found bool   `json:"found"`
}

// Checkpoint is one served checkpoint row.
type Checkpoint struct {
	Seq    int64  `json:"turn_seq"`
	Idx    int    `json:"tool_idx"`
	ID     string `json:"tool_call_id"`
	Tool   string `json:"tool"`
	Input  string `json:"input"`
	Intent string `json:"intent"`
	Key    string `json:"attempt_key"`
}

// TResult is one served tool outcome.
type TResult struct {
	ID      string `json:"tool_call_id"`
	Tool    string `json:"tool"`
	Outcome string `json:"outcome"`
	Receipt string `json:"receipt_id"`
}

// Window is one served free window.
type Window struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// LimitsSpec bounds one scenario run (absent fields take harness
// defaults, recorded on the verdict for visibility).
type LimitsSpec struct {
	Turns   int   `json:"turns"`
	Tools   int   `json:"tools"`
	Tokens  int64 `json:"tokens"`
	WallMs  int64 `json:"wall_ms"`
	ModelMs int64 `json:"model_ms"`
	// Pointer: 0 means fail-fast (no transient retry) and must
	// not collapse into "absent" (default 2).
	Retries *int `json:"retries"`
}

// Expect pins the verdict (outcome + finished required; the rest
// optional — absent checks are skipped, never assumed). Outcomes
// is the recorded-outcome sequence (ok/refused per call, in
// record order).
type Expect struct {
	Outcome  string     `json:"outcome"`
	Reason   string     `json:"reason"`
	Finished *bool      `json:"finished"`
	Turns    *int       `json:"turns"`
	Effects  *int       `json:"effects"`
	Records  *int       `json:"records"`
	Outcomes []string   `json:"outcomes"`
	Finishes [][]string `json:"finishes"`
	Receipts *int       `json:"receipts"`
}

// Corpus is the verified scenario set + reproducibility digest.
type Corpus struct {
	Digest    string
	Scenarios []NamedScenario
}

// NamedScenario pairs a scenario with its file name.
type NamedScenario struct {
	File string
	Scenario
}

type manifestFile struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

type manifest struct {
	Version string         `json:"version"`
	Files   []manifestFile `json:"files"`
}

// Load verifies + loads a corpus directory: manifest version pin,
// per-file sha256, no unpinned .json files, strict scenario
// decode, closed categories, unique IDs. Anything off fails
// closed (a corrupt corpus must never report green-by-absence).
func Load(dir string) (*Corpus, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("eval: manifest: %w", err)
	}
	var m manifest
	if err := decodeStrict(raw, &m); err != nil {
		return nil, fmt.Errorf("eval: manifest: %w", err)
	}
	if m.Version != CorpusVersion {
		return nil, fmt.Errorf("eval: manifest version %q (want %q)", m.Version, CorpusVersion)
	}
	if len(m.Files) == 0 {
		return nil, fmt.Errorf("eval: manifest lists no files")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	pinned := map[string]string{}
	for _, f := range m.Files {
		pinned[f.Name] = f.SHA256
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !isJSON(name) || name == "manifest.json" {
			continue
		}
		want, ok := pinned[name]
		if !ok {
			return nil, fmt.Errorf("eval: unpinned scenario file %q", name)
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(raw)
		if "sha256:"+hex.EncodeToString(sum[:]) != want {
			return nil, fmt.Errorf("eval: %s digest mismatch (edit + re-pin deliberately)", name)
		}
	}
	var names []string
	for name := range pinned {
		names = append(names, name)
	}
	sort.Strings(names)
	var digestInput []string
	var out []NamedScenario
	seen := map[string]bool{}
	for _, name := range names {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("eval: pinned file %q missing: %w", name, err)
		}
		var sc Scenario
		if err := decodeStrict(raw, &sc); err != nil {
			return nil, fmt.Errorf("eval: %s: %w", name, err)
		}
		if sc.ID == "" {
			return nil, fmt.Errorf("eval: %s: missing id", name)
		}
		if seen[sc.ID] {
			return nil, fmt.Errorf("eval: duplicate id %q", sc.ID)
		}
		seen[sc.ID] = true
		if !Categories[sc.Category] {
			return nil, fmt.Errorf("eval: %s: unknown category %q", name, sc.Category)
		}
		if sc.Expect.Outcome == "" || sc.Expect.Finished == nil {
			return nil, fmt.Errorf("eval: %s: expect needs outcome + finished", name)
		}
		out = append(out, NamedScenario{File: name, Scenario: sc})
		digestInput = append(digestInput, name+":"+pinned[name])
	}
	sum := sha256.Sum256([]byte(joinLines(digestInput) + "\n"))
	return &Corpus{
		Digest:    "sha256:" + hex.EncodeToString(sum[:]),
		Scenarios: out,
	}, nil
}

func isJSON(name string) bool {
	return len(name) > 5 && name[len(name)-5:] == ".json"
}

func joinLines(lines []string) string {
	out := ""
	for i, l := range lines {
		if i > 0 {
			out += "\n"
		}
		out += l
	}
	return out
}

func decodeStrict(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("trailing data")
	}
	return nil
}
