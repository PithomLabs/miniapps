package execb

// Version adoption (AP1-D-04, v3 §20.7 migration procedure).
// AdoptVersion moves ONE execution's intake pin (+ expected
// def-fp) from fromVer to a bound toVer with an operator
// attestation (actor + reason — BOTH required, fail closed).
// New turns resolve the new binding; replay divergence is the
// semantic net (incompatible code fails LOUD at replay —
// adoption never silently reinterprets recorded history).
//
// Mechanical guards (all checked BEFORE any mutation):
//   - pin == fromVer (stale intent refused — the operator acts
//     on current truth, never a guess)
//   - toVer bound HERE (adoption targets local code)
//   - fromVer != toVer (unhold-without-move is OP Redrive's job)
//   - status non-terminal (terminal rows never move — T1's
//     held-only unhold transition enforces the held case too)
//   - return-marker present ⟹ adoptable outright (postlude
//     ran; remaining work is version-agnostic pads — the new
//     postlude is skipped via the same marker)
//   - else: pointer <= len(new.sites) (frontier in range),
//     no records under new-site names at index >= pointer
//     (pads ⟹ return-ran, complete under the pin instead;
//     non-pads ⟹ anomaly), and the recorded prefix complete
//     under marker/journal truth (Load/Tx markers, Effect
//     journal-CONFIRMED, Wait/Sleep priors — adopting over
//     an incomplete prefix would corrupt at replay; refused
//     upfront instead)
//
// Ordering (split-commit, benign windows): T1 unhold FIRST
// (held→pending; fails unless held NOW — a concurrent
// completion aborts BEFORE the intake moves, so the record
// never lies), then intake pin+fp + adoption record in ONE tx.
// Crash between: pin-old + pending → old code runs or holds
// (both safe); re-running adoption completes it (pin==toVer +
// held ⇒ finish the unhold; pin==toVer + unheld ⇒ idempotent
// success). Concurrent adoptions serialize on the intake row
// lock (SELECT FOR UPDATE).
//
// The T1 row version is ALWAYS FacadeProtocolVersion (flow
// versions live only in intake) — T1 AdoptVersion here acts as
// a guarded unhold (+ legacy normalization), never a flow move.

import (
	"context"
	"fmt"
	"strings"

	"github.com/PithomLabs/miniapp-studio/kernel/audit"
	tdurable "github.com/PithomLabs/miniapp-studio/t1/durable"
)

// AdoptVersion migrates one execution's pin (see package doc for
// the full contract). Resumable + idempotent (see above).
func (h *Host) AdoptVersion(ctx context.Context, tenant, op, key string, fromVer, toVer int, actor, reason string) error {
	if actor == "" || reason == "" {
		return fmt.Errorf("execb: adoption needs actor + reason (unattested migration refused)")
	}
	newB, ok := h.flowVersion(op, toVer)
	if !ok {
		return fmt.Errorf("execb: adoption target %q v%d not bound here", op, toVer)
	}
	if fromVer == toVer {
		return fmt.Errorf("execb: adoption from v%d to v%d is a no-op (use operator redrive to unhold)", fromVer, toVer)
	}
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var pin int
	var recordedFp string
	if err := tx.QueryRow(ctx, `SELECT callee_version, callee_def_fp FROM miniapp_job_intake
WHERE tenant_id = $1 AND operation = $2 AND logical_key = $3 FOR UPDATE`,
		tenant, op, key).Scan(&pin, &recordedFp); err != nil {
		return fmt.Errorf("execb: adoption: no intake for %s/%s: %w", op, key, err)
	}
	wf, err := h.flowstore.GetWorkflow(ctx, tenant, key)
	if err != nil {
		return fmt.Errorf("execb: adoption: %w", err)
	}
	// Resume path: a previous attempt moved the pin but not the
	// row (crash between unhold and intake, or vice versa).
	// Ensure-semantics: pin == toVer ⟹ the intent already
	// holds (finish a pending unhold, else succeed idempotently
	// — safe retry, even on terminal rows: completed work
	// under the target pin needs no move).
	if pin == toVer {
		if wf.Status == tdurable.StatusHeld {
			if err := h.unholdForAdopt(ctx, tenant, key, actor); err != nil {
				return err
			}
		}
		h.auditAdopt(ctx, tenant, op, key, fromVer, toVer, actor, "resume-complete: "+reason)
		return tx.Commit(ctx)
	}
	if pin != fromVer {
		return fmt.Errorf("execb: adoption stale intent (pin is v%d, operator said v%d)", pin, fromVer)
	}
	if wf.Status.Terminal() {
		return fmt.Errorf("execb: adoption refused (workflow %s is terminal)", wf.Status)
	}
	// Return-marker present ⟹ the postlude ran; remaining work
	// is version-agnostic pads (the new postlude is skipped via
	// the same marker — see runFlowReturn) ⟹ adoptable without
	// frontier checks.
	if _, found, err := readMarker(ctx, h.pool, flowStepID(tenant, op, key, returnSiteName)); err != nil {
		return err
	} else if found {
		// Fall through to the pin move (frontier moot).
	} else if err := h.adoptionFrontierOK(ctx, tenant, op, key, newB, wf); err != nil {
		return err
	}
	// T1 unhold FIRST (guarded: fails unless held NOW — a
	// concurrent completion aborts before the intake moves).
	if wf.Status == tdurable.StatusHeld {
		if err := h.unholdForAdopt(ctx, tenant, key, actor); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE miniapp_job_intake
SET callee_version = $4, callee_def_fp = $5
WHERE tenant_id = $1 AND operation = $2 AND logical_key = $3`,
		tenant, op, key, toVer, newB.manifest.Fingerprint); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO miniapp_version_adoptions
(tenant_id, operation, logical_key, from_version, to_version, from_fp, to_fp, actor, reason)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		tenant, op, key, fromVer, toVer, recordedFp, newB.manifest.Fingerprint, actor, reason); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	h.auditAdopt(ctx, tenant, op, key, fromVer, toVer, actor, reason)
	return nil
}

// unholdForAdopt releases a held row via the highest-level T1
// API (Runtime.AdoptVersion — guarded held-only transition +
// audit; its def-coupling guards are vacuous under facade
// routing but future-proof). The version arg re-stamps the
// facade protocol, normalizing any legacy row version.
func (h *Host) unholdForAdopt(ctx context.Context, tenant, id, actor string) error {
	if h.flowrt == nil {
		return fmt.Errorf("execb: adoption needs the bound flow runtime (unhold unavailable)")
	}
	if err := h.flowrt.AdoptVersion(ctx, tenant, id, FacadeProtocolVersion, actor); err != nil {
		return fmt.Errorf("execb: adoption unhold: %w", err)
	}
	return nil
}

// adoptionFrontierOK enforces the record-shape guards (pointer in
// range, return unrecorded, frontier unrecorded, prefix complete
// under marker/journal truth).
func (h *Host) adoptionFrontierOK(ctx context.Context, tenant, op, key string, newB boundFlow, wf tdurable.Workflow) error {
	pointer := int(wf.NextStep)
	if pointer > len(newB.sites) {
		return fmt.Errorf("execb: adoption refused (pointer %d past v%d length %d — execution outruns the target)",
			pointer, newB.spec.version, len(newB.sites))
	}
	steps, err := h.flowstore.ListSteps(ctx, tenant, key)
	if err != nil {
		return err
	}
	prior := map[string][]byte{}
	for _, r := range steps {
		if r.Status == "completed" {
			prior[r.Name] = r.Result
		}
	}
	// NOTE: no priors["return"] check — T1 record names alias
	// under mixed-length defs, and the marker-first ordering
	// gives the invariant T1-"return"-record ⟹ marker present,
	// so the return-marker gate above subsumes it (a "return"
	// record without a marker is impossible — and if one ever
	// appeared, the frontier/prefix checks below still hold).
	newIdx := map[string]int{}
	for i, s := range newB.sites {
		newIdx[s.Name] = i
	}
	for name, raw := range prior {
		if name == "return" {
			continue
		}
		if i, ok := newIdx[name]; ok && i >= pointer {
			if isPadRecord(raw) {
				return fmt.Errorf("execb: adoption refused (%q is padding past the pin's return — return ran; let it complete under its pin)", name)
			}
			return fmt.Errorf("execb: adoption refused (anomalous record under %q at/after the frontier)", name)
		}
	}
	// Prefix completeness under verb truth (markers/journal/
	// priors — the same authorities replay trusts).
	fc := &flowStepCtx{ctx: ctx, op: op, b: newB, tenant: tenant, key: key, prior: prior}
	for j := 0; j < pointer && j < len(newB.sites); j++ {
		rec, err := h.siteRecorded(ctx, fc, newB.sites[j])
		if err != nil {
			return err
		}
		if !rec {
			return fmt.Errorf("execb: adoption refused (site %q behind the pointer is unrecorded — replay would corrupt)", newB.sites[j].Name)
		}
	}
	return nil
}

func (h *Host) auditAdopt(ctx context.Context, tenant, op, key string, fromVer, toVer int, actor, reason string) {
	if h.flowaudit == nil {
		return
	}
	_ = h.flowaudit.Append(ctx, audit.Event{Tenant: tenant, Actor: actor,
		Action: "flow.adopt-version", Outcome: "adopted", Object: key,
		Details: map[string]string{"op": op,
			"from": fmt.Sprint(fromVer), "to": fmt.Sprint(toVer), "reason": reason}})
}

// isPadRecord reports framed padding (adoption-guard readable).
func isPadRecord(raw []byte) bool {
	return strings.HasPrefix(string(raw), padFrame)
}
