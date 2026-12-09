// Package dryrun is the Miniapp dry-run harness (WU-DRY): run a
// scenario (ticks, batches, effects) against throwaway memory
// stores, snapshot everything the scenario journaled, receipted,
// audited, and claimed, and diff the snapshot against golden plan
// files. Dry-run performs NO external effects by construction: the
// harness wires memory stores only, and provider clients never
// enter the picture (scenarios inject fakes at their own seams).
//
// Fixture conventions (Miniapp-owned, under fixtures/):
//
//	<scenario>.input.json  — scenario inputs (Miniapp-defined shape)
//	<scenario>.plan.json   — golden Plan from a reviewed run
//
// Workflow: run the scenario via a Harness, Save the plan on the
// first reviewed run, Check it on every later run. A plan diff is
// either an intended behavior change (re-review + re-save) or a
// regression. Golden files are reviewed artifacts, not
// auto-updated outputs: nothing here overwrites a golden except an
// explicit Save call by the developer.
package dryrun

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/PithomLabs/miniapp-studio/kernel/audit"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapp-studio/kernel/journal"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	"github.com/PithomLabs/miniapp-studio/kernel/receipts"
)

// Harness bundles throwaway memory stores for one scenario.
type Harness struct {
	Stores *minirun.Stores
	Audit  *audit.Memory
	Idem   *idempotency.Memory
	Journ  *journal.Memory
	Recept *receipts.Memory
	Cursor *minirun.MemoryCursor
}

// New returns a Harness with fresh memory stores. Authz defaults to
// DenyAll (MemoryStores); scenarios install their test policy.
func New() *Harness {
	auditMem := &audit.Memory{}
	idemMem := idempotency.NewMemory()
	journMem := journal.NewMemory()
	receptMem := receipts.NewMemory()
	cursorMem := minirun.NewMemoryCursor()
	h := &Harness{
		Audit: auditMem, Idem: idemMem, Journ: journMem, Recept: receptMem, Cursor: cursorMem,
		Stores: &minirun.Stores{
			Idempotency: idemMem, Journal: journMem, Receipts: receptMem,
			Audit: auditMem, Cursors: cursorMem,
			TickControls: minirun.NewMemoryTickControl(),
			Authz:        nil, // scenarios must set an explicit policy
		},
	}
	h.Stores.Atomic = minirun.NewMemoryDecider(h.Stores)
	h.Stores.Lifecycle = minirun.NewMemoryLifecycle(h.Stores)
	return h
}

// Plan is the deterministic snapshot of one scenario run: every
// journaled effect (with attempt close-evidence + resolution
// transcript), receipt (with evidence), audit event (with details,
// IN emission order), idempotency claim (with result), and batch
// cursor (offset/status/report). Timestamps are normalized out —
// plans compare BEHAVIOR (states, counts, keys, outcomes,
// payloads), not wall clocks.
type Plan struct {
	Effects     []PlanEffect  `json:"effects"`
	Receipts    []PlanReceipt `json:"receipts"`
	Audit       []PlanAudit   `json:"audit"`
	Idempotency []PlanIdem    `json:"idempotency"`
	Cursors     []PlanCursor  `json:"cursors"`
}

// PlanEffect is one journaled operation with its attempt history.
type PlanEffect struct {
	Key              string        `json:"key"`
	State            string        `json:"state"`
	Attempts         int           `json:"attempts"`
	ResolvedEvidence string        `json:"resolved_evidence,omitempty"`
	History          []PlanAttempt `json:"history,omitempty"`
}

// PlanAttempt is one attempt's open/close evidence.
type PlanAttempt struct {
	Number        int    `json:"number"`
	State         string `json:"state"`
	OpenEvidence  string `json:"open_evidence,omitempty"`
	CloseEvidence string `json:"close_evidence,omitempty"`
}

// PlanReceipt is one recorded receipt with its evidence payload.
type PlanReceipt struct {
	Key      string            `json:"key"`
	Outcome  string            `json:"outcome"`
	Evidence map[string]string `json:"evidence,omitempty"`
	Actor    string            `json:"actor,omitempty"`
	Digest   string            `json:"digest,omitempty"`
}

// PlanAudit is one audit event with details, in emission order
// (NEVER sorted — event order is behavior).
type PlanAudit struct {
	Action        string            `json:"action"`
	Outcome       string            `json:"outcome"`
	Actor         string            `json:"actor"`
	Details       map[string]string `json:"details,omitempty"`
	Object        string            `json:"object,omitempty"`
	CorrelationID string            `json:"correlation_id,omitempty"`
	Provenance    string            `json:"provenance,omitempty"`
}

// PlanIdem is one idempotency claim with its recorded result.
type PlanIdem struct {
	Key        string `json:"key"`
	Completed  bool   `json:"completed"`
	Failed     bool   `json:"failed"`
	Result     string `json:"result,omitempty"`
	ErrText    string `json:"err_text,omitempty"`
	Generation int64  `json:"generation"`
}

// PlanCursor is one batch cursor's durable position.
type PlanCursor struct {
	Key         string `json:"key"`
	Offset      int    `json:"offset"`
	Status      string `json:"status"`
	Report      string `json:"report"`
	Version     int64  `json:"version"`
	ItemsDigest string `json:"items_digest"`
}

// qkey renders key segments unambiguously: each segment %q-quoted
// (a segment containing "/" can never alias a segment boundary).
func qkey(segments ...string) string {
	q := make([]string, len(segments))
	for i, s := range segments {
		q[i] = fmt.Sprintf("%q", s)
	}
	return strings.Join(q, "/")
}

// Snapshot captures the harness's current plan.
func (h *Harness) Snapshot() Plan {
	var p Plan
	for _, e := range h.Journ.Snapshot() {
		pe := PlanEffect{
			Key:              qkey(e.Key.Tenant, e.Key.Namespace, e.Key.Key),
			State:            e.Effect.State,
			Attempts:         e.Effect.Attempts,
			ResolvedEvidence: e.Effect.ResolvedEvidence,
		}
		for _, a := range e.Attempts {
			pe.History = append(pe.History, PlanAttempt{
				Number: a.Number, State: a.State,
				OpenEvidence: a.OpenEvidence, CloseEvidence: a.CloseEvidence,
			})
		}
		p.Effects = append(p.Effects, pe)
	}
	for _, r := range h.Recept.Snapshot() {
		p.Receipts = append(p.Receipts, PlanReceipt{
			Key:      fmt.Sprintf("%s#%d", qkey(r.Key.Tenant, r.Key.Namespace, r.Key.Op), r.Key.Attempt),
			Outcome:  r.Receipt.Outcome,
			Evidence: r.Receipt.Evidence,
			Actor:    r.Receipt.Actor,
			Digest:   r.Receipt.Digest,
		})
	}
	for _, e := range h.Audit.Events() {
		p.Audit = append(p.Audit, PlanAudit{
			Action: e.Action, Outcome: e.Outcome, Actor: e.Actor,
			Details: e.Details, Object: e.Object,
			CorrelationID: e.CorrelationID, Provenance: e.Provenance,
		})
	}
	for _, s := range h.Idem.Snapshot() {
		p.Idempotency = append(p.Idempotency, PlanIdem{
			Key:       qkey(s.Key.Tenant, s.Key.Namespace, s.Key.Key),
			Completed: s.Completed, Failed: s.Failed,
			Result: string(s.Result), ErrText: s.ErrText,
			Generation: s.Generation,
		})
	}
	for _, c := range h.Cursor.Snapshot() {
		p.Cursors = append(p.Cursors, PlanCursor{
			Key:    qkey(c.Key.Tenant, c.Key.Namespace, c.Key.Batch),
			Offset: c.Cursor.Offset, Status: c.Cursor.Status,
			Report: string(c.Cursor.Report), Version: c.Cursor.Version,
			ItemsDigest: c.Cursor.ItemsDigest,
		})
	}
	sort.Slice(p.Effects, func(i, j int) bool { return p.Effects[i].Key < p.Effects[j].Key })
	sort.Slice(p.Receipts, func(i, j int) bool { return p.Receipts[i].Key < p.Receipts[j].Key })
	// Audit stays in emission order (order is behavior — sorting
	// would blind the golden to reorderings).
	sort.Slice(p.Idempotency, func(i, j int) bool { return p.Idempotency[i].Key < p.Idempotency[j].Key })
	sort.Slice(p.Cursors, func(i, j int) bool { return p.Cursors[i].Key < p.Cursors[j].Key })
	return p
}

// Save writes the plan as canonical JSON golden bytes.
func (p Plan) Save(path string) error {
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0644)
}

// Check compares the plan against a golden file. A nil return means
// byte-identical behavior; otherwise the error carries both blobs
// for review (re-review + re-save if intended, fix if not).
func (p Plan) Check(path string) error {
	want, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("dryrun: read golden %s: %w", path, err)
	}
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if string(raw) != string(want) {
		return fmt.Errorf("dryrun: plan drift from %s:\n--- golden ---\n%s\n--- actual ---\n%s", path, want, raw)
	}
	return nil
}

// Ctx is a convenience background context for scenarios.
func Ctx() context.Context { return context.Background() }
