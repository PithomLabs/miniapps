package turn

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/PithomLabs/miniapps/distance/agent/client"
	"github.com/PithomLabs/miniapps/distance/agent/knowledge"
	"github.com/PithomLabs/miniapps/distance/agent/model"
	"github.com/PithomLabs/miniapps/distance/agent/tools"
)

// Outcomes (report + entrypoint exit-code mapping).
const (
	OutcomeDone    = "done"    // model completed
	OutcomeStopped = "stopped" // limit/policy stop (Reason set)
	OutcomeFenced  = "fenced"  // fencing won (do not retry this run)
	OutcomeError   = "error"   // failure (supervisor decides retry)
	OutcomeNoWork  = "no_work" // drain empty (idle)
)

// Stop reasons (OutcomeStopped detail).
const (
	ReasonMaxTurns        = "max_turns"
	ReasonMaxTools        = "max_tool_calls"
	ReasonMaxTokens       = "max_tokens"
	ReasonWallTime        = "wall_time"
	ReasonModelRefused    = "model_refused"
	ReasonModelError      = "model_error"
	ReasonCanceled        = "canceled"
	ReasonBudgetExhausted = "budget_exhausted"
)

// Limits bounds one Run (all REQUIRED — unbounded runs do not
// exist). Replay + new work count together (a reclaim with more
// open turns than MaxTurns makes bounded progress and stops; the
// next reclaim continues). MaxTokens is a loop-safety circuit
// breaker on CLAIMED model metering, NOT ledger enforcement
// (D-P5-07 owns budget-vs-ledger truth).
type Limits struct {
	MaxTurns     int
	MaxToolCalls int
	MaxTokens    int64
	MaxWallTime  time.Duration
	// ModelTimeout bounds one model call (transient on expiry:
	// bounded retry like an outage).
	ModelTimeout time.Duration
	// MaxRetries bounds transient retries per call (model
	// rate-limit/outage, seam unavailability). 0 = fail fast.
	MaxRetries int
	// RetryBaseDelay is the backoff base (doubled per attempt;
	// model RetryAfter honored when longer). 0 = 100ms.
	RetryBaseDelay time.Duration
}

// Config wires one Loop.
type Config struct {
	Client    *client.Client
	Model     model.Provider
	Tenant    string
	ClaimedBy string
	ModelRef  string
	// Transcripts supplies extract_fields text by ref (caller
	// owned; refs never fetched).
	Transcripts map[string]string
	Limits      Limits
	// HeartbeatInterval overrides the derived claim-renewal
	// cadence (0 = TTL/4 clamped to [5s, 30s]).
	HeartbeatInterval time.Duration
	Now               func() time.Time
}

// Report is the run's outcome (IDs + counts + reasons ONLY —
// never prompt, message, or input content, pinned by test).
// Finished is true only when the terminal state durably recorded
// (an unfinished done/stopped run redrains later and self-heals:
// replay finds all-complete turns, the model sees full history,
// and the finish retries — bounded to ~one model turn, never
// silent, never duplicating). Turns counts CHECKPOINTED turns
// (the MaxTurns limit semantic); text-only completions do not
// checkpoint — ModelCalls counts every model iteration.
type Report struct {
	RunID      string   `json:"run_id"`
	Outcome    string   `json:"outcome"`
	Reason     string   `json:"reason"`
	Finished   bool     `json:"finished"`
	Turns      int      `json:"turns"`
	ToolCalls  int      `json:"tool_calls"`
	ModelCalls int64    `json:"model_calls"`
	TokensIn   int64    `json:"tokens_in"`
	TokensOut  int64    `json:"tokens_out"`
	Receipts   []string `json:"receipts"`
	ModelRef   string   `json:"model_ref"`
}

// persistentError marks failures that will NOT heal by reclaim
// (corrupt pins/usage, checkpoint fork, broken bindings): the run
// finishes as stopped with the reason class instead of poison-
// looping through redrains. Transient failures (transport,
// timeouts, outages) stay unfinished so reclaim retries them.
type persistentError struct {
	reason string
	err    error
}

func (e *persistentError) Error() string { return e.err.Error() }
func (e *persistentError) Unwrap() error { return e.err }

// finishIntent is one terminal recording (outcome done|stopped).
type finishIntent struct {
	outcome string
	reason  string
}

// Loop runs one claimed run to done/stopped/fenced/error.
type Loop struct {
	cfg Config
	now func() time.Time
}

// New validates config (fail-closed on missing wiring or
// unbounded limits) and builds the Loop.
func New(cfg Config) (*Loop, error) {
	if cfg.Client == nil || cfg.Model == nil {
		return nil, errors.New("turn: client + model required")
	}
	if cfg.Tenant == "" {
		return nil, errors.New("turn: tenant required")
	}
	l := cfg.Limits
	if l.MaxTurns < 1 || l.MaxToolCalls < 1 || l.MaxTokens < 1 || l.MaxWallTime <= 0 || l.ModelTimeout <= 0 {
		return nil, errors.New("turn: turns/tools/tokens/wall/model-timeout bounds required")
	}
	if l.MaxRetries < 0 {
		return nil, errors.New("turn: retries must be >= 0")
	}
	now := cfg.Now
	if now == nil {
		// Fresh closure (NOT the time.Now().UTC method value,
		// which binds one instant and freezes time — found red
		// by the wall-time test).
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Loop{cfg: cfg, now: now}, nil
}

// Run drains one run and loops it to a terminal report. The error
// return is non-nil ONLY for OutcomeError (failure); done, stopped,
// fenced, and no_work all return (report, nil) — fenced is control
// flow (never retry the run), not a crash.
func (l *Loop) Run(ctx context.Context) (Report, error) {
	drain, err := l.cfg.Client.Drain(ctx, l.cfg.Tenant, l.cfg.ClaimedBy)
	if err != nil {
		if errors.Is(err, client.ErrNoWork) {
			return Report{Outcome: OutcomeNoWork, ModelRef: l.cfg.ModelRef}, nil
		}
		return Report{Outcome: OutcomeError, Reason: "drain", ModelRef: l.cfg.ModelRef},
			fmt.Errorf("turn: drain: %w", err)
	}
	return l.runClaimed(ctx, drain)
}

// runClaimed loops one claimed run (drain already done — testable
// without the drain round trip).
func (l *Loop) runClaimed(ctx context.Context, drain client.DrainResult) (Report, error) {
	rep := Report{RunID: drain.RunID, ModelRef: l.cfg.ModelRef, Receipts: []string{}}
	// Pre-loop failures are persistent (same drain data would
	// poison every reclaim): finish as stopped, report error.
	failPersistent := func(reason string, err error) (Report, error) {
		rep.Outcome, rep.Reason = OutcomeError, reason
		rerr := &persistentError{reason: reason, err: err}
		if ferr := l.finishWithRetry(ctx, drain, &finishIntent{outcome: "stopped", reason: reason}); ferr == nil {
			rep.Finished = true
		} else if isFenced(ferr) {
			rep.Outcome, rep.Reason = OutcomeFenced, "fenced"
			return rep, nil
		}
		return rep, rerr
	}
	claimExp, err := time.Parse(time.RFC3339, drain.ExpiresAt)
	if err != nil {
		return failPersistent("claim-expiry", fmt.Errorf("turn: claim expiry %q: %w", drain.ExpiresAt, err))
	}
	cx := drain.Context
	// Pins derive from the served digests (ref = canonical
	// corpus:v1:<hex> form): the SECURITY property is content
	// hashing to the pin; refs are provenance cosmetics, and Core
	// cross-checks the real refs at proposal time.
	kb, err := knowledge.Load(
		knowledge.Served{Ref: pinRef(cx.Knowledge.Digest), Digest: cx.Knowledge.Digest, Content: []byte(cx.Knowledge.Content)},
		knowledge.Pins{
			Policy:    knowledge.Pin{Ref: pinRef(cx.Policy.Digest), Digest: cx.Policy.Digest},
			Knowledge: knowledge.Pin{Ref: pinRef(cx.Knowledge.Digest), Digest: cx.Knowledge.Digest},
		})
	if err != nil {
		return failPersistent("knowledge", fmt.Errorf("turn: knowledge: %w", err))
	}
	pol, err := knowledge.Load(
		knowledge.Served{Ref: pinRef(cx.Policy.Digest), Digest: cx.Policy.Digest, Content: []byte(cx.Policy.Content)},
		knowledge.Pins{
			Policy:    knowledge.Pin{Ref: pinRef(cx.Policy.Digest), Digest: cx.Policy.Digest},
			Knowledge: knowledge.Pin{Ref: pinRef(cx.Knowledge.Digest), Digest: cx.Knowledge.Digest},
		})
	if err != nil {
		return failPersistent("policy", fmt.Errorf("turn: policy: %w", err))
	}
	seams := &client.CoreSeams{Client: l.cfg.Client, Tenant: drain.Tenant, RunID: drain.RunID, Token: drain.Token}
	runner, err := tools.New(tools.Config{
		Bindings: tools.Bindings{
			Tenant: drain.Tenant, Project: cx.Conversation.ProjectID,
			RunID: drain.RunID, ConversationID: drain.ConversationID,
			Generation:   cx.Run.GenerationAtStart,
			PolicyDigest: cx.Policy.Digest, KnowledgeDigest: cx.Knowledge.Digest,
			ClaimExpiresAt: claimExp,
		},
		KB: &kb, Transcripts: l.cfg.Transcripts, Reader: seams, Writer: seams, Now: l.now,
	})
	if err != nil {
		return failPersistent("bindings", fmt.Errorf("turn: bindings: %w", err))
	}
	st := &runState{
		loop: l, drain: drain, cx: drain.Context, kb: kb, pol: pol, runner: runner,
		usage: client.UsageReport{}, receipts: map[string]bool{},
		outcomes: map[string]recordedOutcome{},
		start:    l.now(),
	}
	// Seed claimed usage + recovered receipts/outcomes from Core
	// truth (a reclaim continues the dead agent's counters —
	// per-process-only accounting would leak the budget).
	if err := st.seedFromContext(cx); err != nil {
		return failPersistent("usage-seed", err)
	}
	runCtx, cancel := context.WithTimeout(ctx, l.cfg.Limits.MaxWallTime)
	defer cancel()
	beatErr := make(chan error, 1)
	go func() {
		beatErr <- client.Beat(runCtx, l.beatInterval(claimExp), func(c context.Context) error {
			_, err := l.cfg.Client.Heartbeat(c, drain.Token, drain.Tenant, drain.RunID)
			return err
		})
		// A failed renewal cancels in-flight model/tool work at
		// once (the owner rule); on clean shutdown this is a
		// no-op (cancel is idempotent, channel is drained below).
		cancel()
	}()
	outcome, reason, rerr, fin := st.run(runCtx, beatErr)
	cancel()
	select {
	case <-beatErr:
	default:
	} // best-effort join (classify may have consumed it; buffered send never leaks)
	rep.Outcome, rep.Reason = outcome, reason
	rep.Turns, rep.ToolCalls = st.turns, st.tools
	rep.ModelCalls = st.usage.ModelCalls
	rep.TokensIn, rep.TokensOut = st.usage.InputTokens, st.usage.OutputTokens
	for rc := range st.receipts {
		rep.Receipts = append(rep.Receipts, rc)
	}
	if fin != nil {
		// Terminal bookkeeping runs on the PARENT ctx (the run
		// ctx may be wall-dead — finishing is post-loop work
		// with its own budget, not more loop).
		ferr := l.finishWithRetry(ctx, drain, fin)
		switch {
		case ferr == nil:
			rep.Finished = true
		case isFenced(ferr):
			rep.Outcome, rep.Reason = OutcomeFenced, "fenced"
			rerr = nil
		default:
			// Bookkeeping failed: an unrecorded completion is NOT
			// done (OutcomeDone ⟺ durably finished), so a
			// done/stopped outcome degrades to error/finish
			// (loud; redrain heals it); an error outcome keeps
			// its root-cause error instead.
			if rerr == nil && (outcome == OutcomeDone || outcome == OutcomeStopped) {
				rerr = fmt.Errorf("turn: finish: %w", ferr)
				rep.Outcome, rep.Reason = OutcomeError, "finish"
			}
		}
	}
	if rerr != nil {
		return rep, rerr
	}
	return rep, nil
}

// finishWithRetry records the terminal state (bounded transient
// retry; fencing returns at once — a stale agent must not touch
// another generation's run, not even to close it).
func (l *Loop) finishWithRetry(ctx context.Context, drain client.DrainResult, fin *finishIntent) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	lim := l.cfg.Limits
	delay := lim.RetryBaseDelay
	if delay <= 0 {
		delay = 100 * time.Millisecond
	}
	var err error
	for attempt := 0; ; attempt++ {
		_, err = l.cfg.Client.Finish(ctx, drain.Token, drain.Tenant, drain.RunID, fin.outcome, fin.reason)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil || isFenced(err) || attempt >= lim.MaxRetries {
			return err
		}
		if !errors.Is(err, client.ErrUnavailable) {
			return err
		}
		if serr := sleepOrDone(ctx, delay); serr != nil {
			return serr
		}
		delay *= 2
	}
}

// pinRef derives the canonical blob ref from a pinned digest
// (corpus:v1:<hex>); malformed digests yield "" and the loader
// refuses downstream (fail-closed, never guessed).
func pinRef(digest string) string {
	hexpart, ok := strings.CutPrefix(digest, "sha256:")
	if !ok || len(hexpart) != 64 {
		return ""
	}
	for _, c := range hexpart {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return ""
		}
	}
	return "corpus:v1:" + hexpart
}

func (l *Loop) beatInterval(claimExp time.Time) time.Duration {
	if l.cfg.HeartbeatInterval > 0 {
		return l.cfg.HeartbeatInterval
	}
	ttl := time.Until(claimExp)
	iv := ttl / 4
	if iv < 5*time.Second {
		return 5 * time.Second
	}
	if iv > 30*time.Second {
		return 30 * time.Second
	}
	return iv
}
