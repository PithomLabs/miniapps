package agentapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/PithomLabs/miniapps/distance/db/store"
)

// Claim credentials and fencing verification shared by every run
// endpoint. Bearer format: hex(epochBE64 || rand256) — 80 lowercase
// hex chars. Epoch bits are integrity-checked by equality with the
// stored epoch (flips fail closed); secrecy lives in the 256-bit
// rand. Only hashes are stored; tokens are never logged.

var (
	// ErrBadCredential covers missing/malformed bearers (401).
	ErrBadCredential = errors.New("agentapi: bad credential")
	// ErrFenced covers failed fencing: dead/foreign claim, stale
	// generation, inactive conversation (403, typed detail).
	ErrFenced = errors.New("agentapi: fenced")
)

// splitBearer parses + validates bearer shape (not authenticity).
func splitBearer(bearer string) (epoch int64, rand []byte, err error) {
	raw, err := hex.DecodeString(strings.TrimSpace(bearer))
	if err != nil || len(raw) != 40 {
		return 0, nil, ErrBadCredential
	}
	epoch = int64(binary.BigEndian.Uint64(raw[:8]))
	if epoch < 1 {
		return 0, nil, ErrBadCredential
	}
	return epoch, raw[8:], nil
}

// MintClaimToken mints one bearer token for an epoch (crypto/rand;
// the caller stores only its hash).
func MintClaimToken(rand []byte, epoch int64) string {
	buf := make([]byte, 40)
	binary.BigEndian.PutUint64(buf[:8], uint64(epoch))
	copy(buf[8:], rand)
	return hex.EncodeToString(buf)
}

// bearerToken extracts an epoch + rand from an Authorization header
// (`Bearer <80hex>`). Anything else is a 401 with no further detail.
func bearerToken(r *http.Request) (int64, []byte, error) {
	raw, ok := bearerRaw(r)
	if !ok {
		return 0, nil, ErrBadCredential
	}
	return splitBearer(raw)
}

// bearerRaw extracts the raw bearer string (unvalidated shape).
func bearerRaw(r *http.Request) (string, bool) {
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return "", false
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	return raw, true
}

// verifyBootstrap compares a drain credential against the configured
// hash (constant time). The bootstrap token authorizes drain+claim
// only; everything else needs claim tokens.
func verifyBootstrap(configuredHash, presented []byte) error {
	sum := sha256.Sum256(presented)
	if subtle.ConstantTimeCompare(configuredHash, sum[:]) != 1 {
		return ErrBadCredential
	}
	return nil
}

// runAccess is the verified per-request run context: claim + run +
// conversation, all mutually consistent at check time.
type runAccess struct {
	Claim *store.AgentClaim
	Run   *store.AgentRun
	Conv  *store.Conversation
}

// verifyFresh checks claim + generation + state on unlocked reads
// (read endpoints: context, availability). TOCTOU note: a takeover
// landing between check and serve leaks at most one current-tenant
// read to a just-fenced agent; nothing is written, and the next
// mutating op refuses. Writes always use verifyLocked instead.
func verifyFresh(ctx context.Context, s *store.Store, tenantID, runID string, epoch int64, rand []byte) (*runAccess, error) {
	c, err := s.GetClaim(ctx, tenantID, runID)
	if err != nil {
		return nil, ErrFenced
	}
	if c.Epoch != epoch ||
		subtle.ConstantTimeCompare(c.TokenHash, store.HashClaimToken(rand)) != 1 ||
		!time.Now().UTC().Before(c.ExpiresAt) {
		return nil, ErrFenced
	}
	return verifyRunFencing(ctx, s, tenantID, runID, c)
}

// verifyLocked checks claim + generation + state with conversation,
// run, and claim rows locked in global order (call on a tx-bound
// store, before the mutation in the same tx). Takeover serializes on
// the conversation lock, so a mutating op can never commit against a
// stale generation; the run lock serializes per-run sequences; the
// claim lock serializes against concurrent renew/reclaim. Lock order
// matches ClaimRun exactly (conv → run → claim): never reorder one
// without the other.
func verifyLocked(ctx context.Context, s *store.Store, tenantID, runID string, epoch int64, rand []byte) (*runAccess, error) {
	probe, err := s.GetAgentRun(ctx, tenantID, runID)
	if err != nil {
		return nil, ErrFenced
	}
	conv, err := s.LockConversation(ctx, tenantID, probe.ConversationID)
	if err != nil {
		return nil, ErrFenced
	}
	rn, err := s.LockAgentRun(ctx, tenantID, runID)
	if err != nil {
		return nil, ErrFenced
	}
	c, err := s.LockClaim(ctx, tenantID, runID)
	if err != nil {
		return nil, ErrFenced
	}
	if c.Epoch != epoch ||
		subtle.ConstantTimeCompare(c.TokenHash, store.HashClaimToken(rand)) != 1 ||
		!time.Now().UTC().Before(c.ExpiresAt) {
		return nil, ErrFenced
	}
	return checkFencing(c, rn, conv)
}

// verifyClaimOnly checks token + epoch + expiry under lock WITHOUT
// generation/state gating, for history-append endpoints
// (tool-results, events) that record already-authorized facts and are
// structurally incapable of new business actions (no effect, job,
// ledger, or transition writes). Epoch fencing still kills
// duplicate/superseded agents; expiry still bounds the window.
func verifyClaimOnly(ctx context.Context, s *store.Store, tenantID, runID string, epoch int64, rand []byte) (*runAccess, error) {
	c, err := s.LockClaim(ctx, tenantID, runID)
	if err != nil {
		return nil, ErrFenced
	}
	if c.Epoch != epoch ||
		subtle.ConstantTimeCompare(c.TokenHash, store.HashClaimToken(rand)) != 1 ||
		!time.Now().UTC().Before(c.ExpiresAt) {
		return nil, ErrFenced
	}
	rn, err := s.GetAgentRun(ctx, tenantID, runID)
	if err != nil {
		return nil, ErrFenced
	}
	conv, err := s.GetConversation(ctx, tenantID, rn.ConversationID)
	if err != nil {
		return nil, ErrFenced
	}
	return &runAccess{Claim: c, Run: rn, Conv: conv}, nil
}

func verifyRunFencing(ctx context.Context, s *store.Store, tenantID, runID string, c *store.AgentClaim) (*runAccess, error) {
	rn, err := s.GetAgentRun(ctx, tenantID, runID)
	if err != nil {
		return nil, ErrFenced
	}
	conv, err := s.GetConversation(ctx, tenantID, rn.ConversationID)
	if err != nil {
		return nil, ErrFenced
	}
	return checkFencing(c, rn, conv)
}

func checkFencing(c *store.AgentClaim, rn *store.AgentRun, conv *store.Conversation) (*runAccess, error) {
	if rn.GenerationAtStart != conv.Generation || conv.State != store.ConvActiveAgent {
		return nil, ErrFenced
	}
	return &runAccess{Claim: c, Run: rn, Conv: conv}, nil
}
