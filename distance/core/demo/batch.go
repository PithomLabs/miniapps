package demo

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/PithomLabs/miniapp-studio/sdk"
)

// ImportStartInput starts one import run (RunTag namespaces the run;
// same tag restarts converge to the original run).
type ImportStartInput struct {
	RunTag string `json:"run_tag"`
}

// ImportStarted names the started batch run.
type ImportStarted struct {
	Key string `json:"key"`
}

// ImportBatchInput is the Batch Start input (tag propagated from
// the starter Command).
type ImportBatchInput struct {
	Tag string `json:"tag"`
}

// ImportBatchQuery is the source query (the fixed fixture takes no
// filter — the type exists because the Source contract is generic).
type ImportBatchQuery struct{}

// SampleRecord is one fixture record (stable demo-global ID).
type SampleRecord struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// sampleFixture is the fixed deterministic source: exactly three
// synthetic records with stable IDs (prompt7 §C, no more).
var sampleFixture = []SampleRecord{
	{ID: "rec-001", Title: "Sample: leaky faucet"},
	{ID: "rec-002", Title: "Sample: sparking outlet"},
	{ID: "rec-003", Title: "Sample: cracked window"},
}

// ImportStartKey derives starter Command keys (same-file rule).
func ImportStartKey(in ImportStartInput) string { return "import-start:" + in.RunTag }

// ImportBatchKey derives Batch run keys (same tag = same run).
func ImportBatchKey(in ImportBatchInput) string { return "import-samples:" + in.Tag }

// ImportStartSpec is the request.import-start declaration.
var ImportStartSpec = sdk.Spec[ImportStartInput]{
	Permission: "request.import-start",
	LogicalKey: ImportStartKey,
}

// ImportSpec is the request.import-samples declaration (Class C:
// LogicalKey + positive Version, engine-enforced).
var ImportSpec = sdk.Spec[ImportBatchInput]{
	Permission: "request.import",
	LogicalKey: ImportBatchKey,
	Version:    1,
}

// ImportStartHandler starts one import batch run (tx-scoped,
// mirroring the A→B continuation: same atomicity story).
func ImportStartHandler(w sdk.Writer, in ImportStartInput) (ImportStarted, error) {
	if in.RunTag == "" {
		return ImportStarted{}, fmt.Errorf("demo: import needs a run tag")
	}
	key, err := sdk.Start(w, "batch", ImportRef, ImportBatchInput{Tag: in.RunTag})
	if err != nil {
		return ImportStarted{}, err
	}
	return ImportStarted{Key: key}, nil
}

// ImportItemHandler stores one record via a tracked Tx site
// (first-wins upsert by stable id — re-entry never rewrites,
// proven by created_at pins, not by reading code).
func ImportItemHandler(item sdk.Item, rec sdk.Record[SampleRecord]) error {
	_, err := sdk.Tx(item, "store", func(w sdk.Writer) (string, error) {
		tn, err := tenantOf(w.Context())
		if err != nil {
			return "", err
		}
		_, err = w.DB().Exec(w.Context(),
			`INSERT INTO service_requests (id, tenant_id, title, status)
			VALUES ($1, $2, $3, 'imported') ON CONFLICT (id) DO NOTHING`,
			rec.ID, tn, rec.Value.Title)
		if err != nil {
			return "", err
		}
		return rec.ID, nil
	})
	return err
}

// sampleSource is the fixed 3-record Batch source (in-memory,
// immutable — the paging below proves the cursor contract with a
// 2+1 split rather than a single trivial page).
type sampleSource struct{}

func (sampleSource) Name() string { return "demo-samples" }

func (sampleSource) Declaration() sdk.SourceDeclaration {
	return sdk.SourceDeclaration{
		Name:              "demo-samples",
		Schema:            "demo-samples/v1",
		RecordIdentity:    "stable rec-NNN ids",
		CursorFormat:      "v1",
		SnapshotSemantics: "fixed in-memory fixture (immutable across restarts)",
	}
}

// Read serves pages of two (cursor "v1:<offset>"; empty starts at 0).
func (sampleSource) Read(_ any, _ sdk.SourceContext, _ ImportBatchQuery, cursor sdk.Cursor) (sdk.Page[SampleRecord], error) {
	off := 0
	if len(cursor) > 0 {
		rest, ok := strings.CutPrefix(string(cursor), "v1:")
		if !ok {
			return sdk.Page[SampleRecord]{}, fmt.Errorf("demo: bad batch cursor %q", cursor)
		}
		n, err := strconv.Atoi(rest)
		if err != nil || n < 0 || n > len(sampleFixture) {
			return sdk.Page[SampleRecord]{}, fmt.Errorf("demo: bad batch cursor %q", cursor)
		}
		off = n
	}
	end := off + 2
	if end > len(sampleFixture) {
		end = len(sampleFixture)
	}
	var out sdk.Page[SampleRecord]
	for _, r := range sampleFixture[off:end] {
		out.Records = append(out.Records, sdk.Record[SampleRecord]{ID: r.ID, Value: r})
	}
	if end >= len(sampleFixture) {
		out.Done = true
	} else {
		out.Next = sdk.Cursor("v1:" + strconv.Itoa(end))
	}
	return out, nil
}

// Refs for host wiring (typed operation references).
var (
	ImportStartRef = sdk.Command[ImportStartInput, ImportStarted](App, "request.import-start", ImportStartSpec, ImportStartHandler)
	ImportRef      = sdk.Batch[ImportBatchInput](App, "request.import-samples", ImportSpec, sampleSource{}, ImportItemHandler)
)

// ImportQueryOf maps Start input to the (empty) source query.
func ImportQueryOf(in ImportBatchInput) ImportBatchQuery { return ImportBatchQuery{} }
