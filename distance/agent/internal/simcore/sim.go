// Package corresim is a scripted double of the Core agent-service
// API for agent-side tests and drills (Role 2a internal harness):
// drain, context, turns, tool results, progress, heartbeat,
// proposals, finish, availability. It mirrors Core SEMANTICS
// (checkpoint assign/resubmit-by-key, first-wins outcomes,
// proposal convergence by idempotency key, first-wins finish) —
// the contract it mimics is proven against the real Core by the
// D-P5-02 live battery, so loop proofs here transfer. It is NOT a
// security sim (no auth/fencing checks: tokens accepted blindly;
// fencing is proven live in D-P5-02 and honored here via scripted
// statuses). It lives under agent/internal (not fakes/) because it
// serves HTTP: fakes are in-process doubles by contract
// (nonets-pinned), while this harness exists to drive the agent's
// real HTTP client + binary across processes. Stdlib only; no
// database, no Core imports.
package simcore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"sync"
)

// Digest renders content bytes as a pinned digest string.
func Digest(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Arrival reports one gated proposal submit to a drill parent.
type Arrival struct {
	ToolCallID string
	Key        string
}

// Gate deterministically parks proposal submits for kill drills:
// the handler sends one Arrival per submit, then waits for Release
// (send one value per arrival) or the request's connection death
// (a killed child's handler always unwinds). A nil gate passes
// through. Waits hold Sim's lock: while parked, use channels only
// and never call Sim methods (use Disarm* after releasing so later
// submits pass through).
type Gate struct {
	Arrived chan Arrival
	Release chan struct{}
}

// Sim is one scripted Core. Scriptable INPUTS are exported fields
// (set before serving; not safe for concurrent mutation —
// use Gates for mid-run coordination). Journals and state read
// through accessor methods (copies under lock).
type Sim struct {
	mu sync.Mutex

	// Drain script.
	DrainCtx    map[string]any
	DrainStatus int
	ClaimExpiry string
	Tenant      string
	RunID       string
	// ContextFn overrides the served context per call (nil =
	// static DrainCtx): evolving-state tests (mid-run budget
	// exhaustion, new messages). Must be pure (runs under Sim's
	// lock — never call Sim methods from it).
	ContextFn func() map[string]any
	// Token/epoch bump per drain (reclaim fidelity).
	tokenPrefix string
	drains      int64

	// Turns state (key -> recorded turn).
	seq   int64
	turns map[string]*simTurn

	// Outcomes: tc -> {outcome, receipt} (first-wins).
	outcomes map[string][2]string
	records  [][3]string

	// Proposals: key -> receipt memo (every tool converges);
	// effects tracks book keys only (Core-faithful counting).
	receipts  map[string]map[string]any
	effects   map[string]bool
	effectSeq int
	submits   [][2]string

	// Scripted statuses (consumed in order; 200 default).
	BeatQueue      []int
	ProgressQ      []int
	SubmitQ        []int
	FinishQ        []int
	beats          int
	progresses     int
	progressBodies []string

	finishes [][2]string

	Windows []map[string]string

	opens [][2]string

	// Drill gates (nil = pass through).
	PreCommit  *Gate // parks before the effect mutation
	PostCommit *Gate // parks after the effect mutation, before the response
}

// CtxOptions shapes a drain context object for tests and drills
// (empty fields take the tn_sim/rn_sim/cv_sim/pr_sim defaults with
// stock knowledge/policy content and one inbound message).
type CtxOptions struct {
	Tenant      string
	RunID       string
	ConvID      string
	ProjectID   string
	KB          string
	Policy      string
	Usage       string
	Checkpoint  []map[string]any
	ToolResults []map[string]any
	Messages    []map[string]any
}

// Context builds a drain context object (digests computed over the
// served content, so verification passes unless a test tampers).
func Context(o CtxOptions) map[string]any {
	if o.Tenant == "" {
		o.Tenant = "tn_sim"
	}
	if o.RunID == "" {
		o.RunID = "rn_sim"
	}
	if o.ConvID == "" {
		o.ConvID = "cv_sim"
	}
	if o.ProjectID == "" {
		o.ProjectID = "pr_sim"
	}
	if o.KB == "" {
		o.KB = "# sim knowledge"
	}
	if o.Policy == "" {
		o.Policy = "# sim policy"
	}
	if o.Messages == nil {
		o.Messages = []map[string]any{{
			"id": "m1", "direction": "in", "channel": "chat",
			"thread_ref": "", "body": "book me a room",
		}}
	}
	recent := make([]any, len(o.Messages))
	for i, m := range o.Messages {
		recent[i] = m
	}
	return map[string]any{
		"run": map[string]any{"id": o.RunID, "status": "running",
			"generation_at_start": 0, "usage": o.Usage, "stop_reason": ""},
		"conversation": map[string]any{"id": o.ConvID, "project_id": o.ProjectID,
			"state": "active_agent", "generation": 0},
		"knowledge":    map[string]any{"digest": Digest([]byte(o.KB)), "content": o.KB},
		"policy":       map[string]any{"digest": Digest([]byte(o.Policy)), "content": o.Policy},
		"budgets":      []any{},
		"checkpoint":   o.Checkpoint,
		"tool_results": o.ToolResults,
		"messages": map[string]any{"recent": recent,
			"total": len(recent), "truncated": false},
	}
}

// New builds a Sim over a drain context object (fresh or with
// checkpoint/outcomes for replay tests).
func New(drainCtx map[string]any) *Sim {
	return &Sim{
		DrainCtx: drainCtx, DrainStatus: 200,
		ClaimExpiry: "2030-01-01T00:01:00Z",
		Tenant:      "tn_sim", RunID: "rn_sim", tokenPrefix: "tok-sim",
		turns: map[string]*simTurn{}, outcomes: map[string][2]string{},
		receipts: map[string]map[string]any{}, effects: map[string]bool{},
	}
}

type simTurn struct {
	seq    int64
	intent string
	calls  string
	assign []string
}

// EvolveDrainCtx rebuilds DrainCtx from live sim state: checkpoint
// rows from recorded turns, tool results from outcomes, run usage
// from the last progress post (other sections preserved). Lifts
// the static-drain simplification for multi-run resume tests —
// call between runs (not concurrent with serving).
func (s *Sim) EvolveDrainCtx() {
	s.mu.Lock()
	defer s.mu.Unlock()
	type kv struct {
		key string
		t   *simTurn
	}
	var ordered []kv
	for k, t := range s.turns {
		ordered = append(ordered, kv{k, t})
	}
	sort.Slice(ordered, func(a, b int) bool { return ordered[a].t.seq < ordered[b].t.seq })
	toolOf := map[string]string{}
	var cp []map[string]any
	for _, e := range ordered {
		var calls []map[string]any
		_ = json.Unmarshal([]byte(e.t.calls), &calls)
		for i, c := range calls {
			in, _ := json.Marshal(c["input"])
			tool, _ := c["tool"].(string)
			id := ""
			if i < len(e.t.assign) {
				id = e.t.assign[i]
			}
			toolOf[id] = tool
			cp = append(cp, map[string]any{
				"turn_seq": e.t.seq, "tool_idx": i, "tool_call_id": id,
				"tool": tool, "input": string(in),
				"intent": e.t.intent, "attempt_key": e.key,
			})
		}
	}
	var tcs []string
	for tc := range s.outcomes {
		tcs = append(tcs, tc)
	}
	sort.Strings(tcs)
	var res []map[string]any
	for _, tc := range tcs {
		o := s.outcomes[tc]
		res = append(res, map[string]any{
			"tool_call_id": tc, "tool": toolOf[tc],
			"outcome": o[0], "receipt_id": o[1],
		})
	}
	usage := ""
	if len(s.progressBodies) > 0 {
		usage = s.progressBodies[len(s.progressBodies)-1]
	}
	next := map[string]any{}
	for k, v := range s.DrainCtx {
		next[k] = v
	}
	next["checkpoint"] = cp
	next["tool_results"] = res
	if run, ok := next["run"].(map[string]any); ok {
		run["usage"] = usage
	}
	s.DrainCtx = next
}

// PreloadTurn installs a recorded turn (it "committed" before the
// test's agent started — replay tests).
func (s *Sim) PreloadTurn(key string, seq int64, intent, calls string, assign []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if seq > s.seq {
		s.seq = seq
	}
	s.turns[key] = &simTurn{seq: seq, intent: intent, calls: calls, assign: assign}
}

// PreloadOutcome installs a recorded outcome (pre-death result).
func (s *Sim) PreloadOutcome(toolCallID, outcome, receipt string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outcomes[toolCallID] = [2]string{outcome, receipt}
}

// PreloadEffect installs a committed effect (pre-death proposal).
func (s *Sim) PreloadEffect(key string, receipt map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.receipts[key] = receipt
	s.effects[key] = true
}

// Journals (copies under lock).
func (s *Sim) Opens() [][2]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][2]string(nil), s.opens...)
}
func (s *Sim) Records() [][3]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][3]string(nil), s.records...)
}
func (s *Sim) Submits() [][2]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][2]string(nil), s.submits...)
}
func (s *Sim) Finishes() [][2]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][2]string(nil), s.finishes...)
}
func (s *Sim) Beats() int      { s.mu.Lock(); defer s.mu.Unlock(); return s.beats }
func (s *Sim) Progresses() int { s.mu.Lock(); defer s.mu.Unlock(); return s.progresses }

// ProgressBodies returns posted usage bodies in order (accuracy proofs).
func (s *Sim) ProgressBodies() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.progressBodies...)
}
func (s *Sim) EffectCount() int  { s.mu.Lock(); defer s.mu.Unlock(); return len(s.effects) }
func (s *Sim) OutcomeCount() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.outcomes) }

// Handler serves the sim over HTTP (wrap with httptest.Server).
func (s *Sim) Handler() http.Handler {
	base := "/v1/t/" + s.Tenant + "/runs/" + s.RunID
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/drain", s.serveDrain)
	mux.HandleFunc(base+"/context", s.serveJSON(func() any { return s.currentCtx() }))
	mux.HandleFunc(base+"/turns", s.serveTurns)
	mux.HandleFunc(base+"/tool-results", s.serveRecords)
	mux.HandleFunc(base+"/progress", s.serveProgress)
	mux.HandleFunc(base+"/heartbeat", s.serveBeat)
	mux.HandleFunc(base+"/proposals", s.servePropose)
	mux.HandleFunc(base+"/finish", s.serveFinish)
	mux.HandleFunc(base+"/availability", s.serveAvail)
	return mux
}

func (s *Sim) serveDrain(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.DrainStatus != 200 {
		w.WriteHeader(s.DrainStatus)
		_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"no work"}}`))
		return
	}
	s.drains++
	conv := ""
	if cx, ok := s.DrainCtx["conversation"].(map[string]any); ok {
		conv, _ = cx["id"].(string)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"run_id": s.RunID, "tenant": s.Tenant, "conversation_id": conv,
		"epoch": s.drains, "token": fmt.Sprintf("%s-%d", s.tokenPrefix, s.drains),
		"expires_at": s.ClaimExpiry, "claimed_by": "test", "context": s.DrainCtx,
	})
}

func (s *Sim) serveJSON(v func() any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v())
	}
}

func (s *Sim) currentCtx() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ContextFn != nil {
		return s.ContextFn()
	}
	return s.DrainCtx
}

func (s *Sim) serveTurns(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AttemptKey string            `json:"attempt_key"`
		Intent     json.RawMessage   `json:"intent"`
		ModelRef   string            `json:"model_ref"`
		Calls      []json.RawMessage `json:"calls"`
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err := json.Unmarshal(body, &req); err != nil || req.AttemptKey == "" {
		w.WriteHeader(400)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	norm := callsNorm(body)
	if t, ok := s.turns[req.AttemptKey]; ok {
		if t.intent != string(req.Intent) || t.calls != norm {
			w.WriteHeader(409)
			return
		}
		respondTurn(w, t)
		return
	}
	s.seq++
	assign := make([]string, len(req.Calls))
	for i := range req.Calls {
		assign[i] = fmt.Sprintf("tc_%d_%d", s.seq, i)
	}
	t := &simTurn{seq: s.seq, intent: string(req.Intent), calls: norm, assign: assign}
	s.turns[req.AttemptKey] = t
	s.opens = append(s.opens, [2]string{req.AttemptKey, string(req.Intent)})
	respondTurn(w, t)
}

// callsNorm canonicalizes the calls array (key-sorted, like Core's
// canonical compare — byte order must not fork resubmits).
func callsNorm(body []byte) string {
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return string(body)
	}
	raw, _ := json.Marshal(m["calls"])
	return string(raw)
}

// NormCalls exposes callsNorm for PreloadTurn callers (normalize
// setup JSON identically or resubmits 409).
func NormCalls(body []byte) string { return callsNorm(body) }

func respondTurn(w http.ResponseWriter, t *simTurn) {
	as := make([]map[string]any, len(t.assign))
	for i, id := range t.assign {
		as[i] = map[string]any{"tool_call_id": id, "tool_idx": i}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"turn_seq": t.seq, "assignments": as})
}

func (s *Sim) serveRecords(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ToolCallID string `json:"tool_call_id"`
		Outcome    string `json:"outcome"`
		ReceiptID  string `json:"receipt_id"`
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err := json.Unmarshal(body, &req); err != nil || req.ToolCallID == "" {
		w.WriteHeader(400)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec, ok := s.outcomes[req.ToolCallID]; ok {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"applied": false, "outcome": rec[0], "receipt_id": rec[1]})
		return
	}
	s.outcomes[req.ToolCallID] = [2]string{req.Outcome, req.ReceiptID}
	s.records = append(s.records, [3]string{req.ToolCallID, req.Outcome, req.ReceiptID})
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"applied": true, "outcome": req.Outcome, "receipt_id": req.ReceiptID})
}

func (s *Sim) serveProgress(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	s.mu.Lock()
	defer s.mu.Unlock()
	s.progresses++
	s.progressBodies = append(s.progressBodies, string(body))
	if len(s.ProgressQ) > 0 {
		st := s.ProgressQ[0]
		s.ProgressQ = s.ProgressQ[1:]
		if st != 200 {
			w.WriteHeader(st)
			_, _ = w.Write([]byte(`{"error":{"code":"fenced","message":"sim"}}`))
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"expires_at": s.ClaimExpiry})
}

func (s *Sim) serveBeat(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.beats++
	if len(s.BeatQueue) > 0 {
		st := s.BeatQueue[0]
		s.BeatQueue = s.BeatQueue[1:]
		if st != 200 {
			w.WriteHeader(st)
			_, _ = w.Write([]byte(`{"error":{"code":"fenced","message":"sim"}}`))
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"expires_at": s.ClaimExpiry})
}

func (s *Sim) servePropose(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ToolCallID string          `json:"tool_call_id"`
		Envelope   json.RawMessage `json:"envelope"`
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err := json.Unmarshal(body, &req); err != nil {
		w.WriteHeader(400)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var env struct {
		Key  string `json:"idempotency_key"`
		Tool string `json:"tool"`
	}
	if err := json.Unmarshal(req.Envelope, &env); err != nil || env.Key == "" {
		w.WriteHeader(400)
		return
	}
	s.submits = append(s.submits, [2]string{req.ToolCallID, env.Key})
	if len(s.SubmitQ) > 0 {
		st := s.SubmitQ[0]
		s.SubmitQ = s.SubmitQ[1:]
		if st != 200 {
			w.WriteHeader(st)
			_, _ = w.Write([]byte(`{"error":{"code":"x","message":"sim"}}`))
			return
		}
	}
	if gate := s.PreCommit; gate != nil {
		gate.Arrived <- Arrival{ToolCallID: req.ToolCallID, Key: env.Key}
		park(gate, r)
	}
	if rc, ok := s.receipts[env.Key]; ok {
		if gate := s.PostCommit; gate != nil {
			gate.Arrived <- Arrival{ToolCallID: req.ToolCallID, Key: env.Key}
			park(gate, r)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rc)
		return
	}
	s.effectSeq++
	rc := map[string]any{
		"receipt_id": fmt.Sprintf("rc_%d", s.effectSeq),
		"status":     "pending",
	}
	// Faithful to Core: only book mints an effect row (escalate
	// transitions, respond pens a message); ALL tools converge by
	// key, so the receipt memo covers every tool.
	if env.Tool == "book" {
		s.effects[env.Key] = true
		rc["effect_id"] = fmt.Sprintf("ef_%d", s.effectSeq)
	}
	if env.Tool == "respond" {
		rc["message_id"] = fmt.Sprintf("ms_%d", s.effectSeq)
		rc["proposal_ref"] = fmt.Sprintf("pr_%d", s.effectSeq)
	}
	if env.Tool == "escalate" {
		rc["state"] = "needs_owner"
	}
	s.receipts[env.Key] = rc
	if gate := s.PostCommit; gate != nil {
		gate.Arrived <- Arrival{ToolCallID: req.ToolCallID, Key: env.Key}
		park(gate, r)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rc)
}

// park waits for an explicit release or the request's connection
// death (a killed child's parked handler always unwinds — gates
// can never wedge the sim past the caller's lifetime).
func park(gate *Gate, r *http.Request) {
	select {
	case <-gate.Release:
	case <-r.Context().Done():
	}
}

// DisarmPreCommit removes the pre-commit gate (race-free; call
// after releasing any parked arrival so the replacement passes
// through instead of parking a second time).
func (s *Sim) DisarmPreCommit() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.PreCommit = nil
}

// DisarmPostCommit removes the post-commit gate (same contract).
func (s *Sim) DisarmPostCommit() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.PostCommit = nil
}

func (s *Sim) serveFinish(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Outcome string `json:"outcome"`
		Reason  string `json:"reason"`
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err := json.Unmarshal(body, &req); err != nil {
		w.WriteHeader(400)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.FinishQ) > 0 {
		st := s.FinishQ[0]
		s.FinishQ = s.FinishQ[1:]
		if st != 200 {
			w.WriteHeader(st)
			_, _ = w.Write([]byte(`{"error":{"code":"x","message":"sim"}}`))
			return
		}
	}
	applied := len(s.finishes) == 0
	s.finishes = append(s.finishes, [2]string{req.Outcome, req.Reason})
	first := s.finishes[0]
	stop := ""
	if first[0] == "stopped" {
		stop = first[1]
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"applied": applied, "status": "succeeded", "stop_reason": stop})
}

func (s *Sim) serveAvail(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"resource": "room", "windows": s.Windows})
}
