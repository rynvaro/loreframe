package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/loreframe/internal/admission"
	"github.com/rynvaro/loreframe/internal/work"
)

// CreatorMessageInput is one creator message for a session: the
// exact saved base, the durable request identity and the author's
// instruction. The session is the path session; its work must match
// WorkID. Selection is optional and, when present, names the
// resource the instruction is about.
type CreatorMessageInput struct {
	WorkID         string
	BaseRevisionID string
	RequestID      string
	Input          string
	Selection      *work.CreatorSelection
}

// CreatorSessionInfo is the read-only state of one creator session.
type CreatorSessionInfo struct {
	SessionID    string
	WorkID       string
	Attempts     int
	Pending      bool
	PendingRunID string
	CreatedAt    time.Time
	LastActivity time.Time
}

// retainedPending is one uncertain creator Run retained for a
// single finalization: the pending outcome from the service, the
// request it belongs to, and the concurrent-Run slot release that
// finalization must run. At most one is retained per session.
type retainedPending struct {
	pending   *pendingCreatorOutcome
	requestID string
	release   func()
}

// creatorSession is one creator conversation: its work binding, its
// attempt count, its retained pending outcome, and its lifecycle.
// gate serializes lookup, admission and finalization for the
// session; lastActivity drives idle expiry. The session is removed
// from the registry on close; closed sessions never resurrect.
type creatorSession struct {
	gate         sync.Mutex
	id           string
	workID       string
	createdAt    time.Time
	lastActivity time.Time
	attempts     int
	pending      *retainedPending
	closed       bool
}

// CreatorSessions is the T10 creator admission authority: one
// registry and gate for creator conversations. It owns session
// creation, close and idle expiry; the per-session gate that
// serializes durable replay lookup, Run admission and finalization;
// the 32-attempt cap per conversation; at most one retained pending
// uncertain outcome per session; and the shared gate's Run slot and
// retained-byte accounting for creator Runs. It owns no transcript:
// durable outcomes live in the work store, keyed by the creator
// request fingerprint, so an identical retry after a restart replays
// from the store without a new model call. It never starts a Run
// for a missing session except through the durable replay.
//
// The manager is safe for concurrent use. Session creation is
// serialized by the registry mutex; per-session work is serialized
// by the session gate. The shared gate's mutex is a leaf lock: it
// is never held across a call into another package.
type CreatorSessions struct {
	creator *CreatorService
	runtime *Runtime
	gate    *admission.Gate
	clock   func() time.Time
	idle    time.Duration
	newID   func() (string, error)

	mu       sync.Mutex
	sessions map[string]*creatorSession
}

// NewCreatorSessions builds the manager. creator and runtime and
// gate must be non-nil. clock defaults to time.Now, idle to
// DefaultCreatorIdleTimeout, newID to crypto-random IDs.
func NewCreatorSessions(creator *CreatorService, rt *Runtime, gate *admission.Gate, clock func() time.Time, idle time.Duration, newID func() (string, error)) (*CreatorSessions, error) {
	switch {
	case creator == nil:
		return nil, errors.New("agent: creator sessions require a creator service")
	case rt == nil:
		return nil, errors.New("agent: creator sessions require a runtime")
	case gate == nil:
		return nil, errors.New("agent: creator sessions require an admission gate")
	}
	if clock == nil {
		clock = time.Now
	}
	if idle <= 0 {
		idle = DefaultCreatorIdleTimeout
	}
	if newID == nil {
		newID = newCreatorSessionID
	}
	return &CreatorSessions{
		creator: creator, runtime: rt, gate: gate,
		clock: clock, idle: idle, newID: newID,
		sessions: make(map[string]*creatorSession),
	}, nil
}

// newCreatorSessionID allocates a crypto-random creator session
// identity. It fails closed when the host RNG fails.
func newCreatorSessionID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "creator-" + hex.EncodeToString(b[:]), nil
}

// Create opens one creator session bound to workID and reserves a
// shared retained-session slot for it. A workID is required; the
// work itself is not read here — the first message pins its base
// against the current head.
func (m *CreatorSessions) Create(ctx context.Context, workID string) (string, error) {
	if workID == "" {
		return "", creatorError("invalid_input", "work ID is required", domain.RunRef{}, "")
	}
	id, err := m.newID()
	if err != nil {
		return "", creatorError("execution_failed", "creator session cannot be created", domain.RunRef{}, "")
	}
	if err := m.gate.AdmitSession(id); err != nil {
		return "", creatorError("capacity_exceeded", "shared session capacity reached", domain.RunRef{}, "")
	}
	now := m.clock()
	m.mu.Lock()
	m.sessions[id] = &creatorSession{id: id, workID: workID, createdAt: now, lastActivity: now}
	m.mu.Unlock()
	return id, nil
}

// Get returns the read-only state of one creator session.
func (m *CreatorSessions) Get(sessionID string) (*CreatorSessionInfo, error) {
	m.mu.Lock()
	sess, ok := m.sessions[sessionID]
	m.mu.Unlock()
	if !ok {
		return nil, creatorError("session_not_found", "creator session does not exist", domain.RunRef{}, "")
	}
	sess.gate.Lock()
	defer sess.gate.Unlock()
	info := &CreatorSessionInfo{
		SessionID: sess.id, WorkID: sess.workID, Attempts: sess.attempts,
		CreatedAt: sess.createdAt, LastActivity: sess.lastActivity,
	}
	if sess.pending != nil {
		info.Pending = true
		info.PendingRunID = sess.pending.pending.ref.RunID
	}
	return info, nil
}

// SendMessage runs one creator message on a session to its outcome.
// The session gate serializes the whole admission — durable replay
// lookup, Run admission and finalization — so a concurrent duplicate
// cannot start a second Run for the same request.
//
// Order: the session must exist (a missing session replays only
// through the durable store, never starts a Run); a retained
// pending outcome is reconciled first (a same-request retry returns
// its final outcome; any other request waits for it); the durable
// replay returns the saved proposal without counting an attempt;
// the 32-attempt cap rejects before any model call; the Run slot
// and reservation are acquired before the service runs; a terminal
// outcome settles the reservation with the measured retained bytes
// and releases the slot; a pre-Run rejection refunds both; an
// uncertain outcome retains the pending outcome with its slot and
// reservation until a terminal reconciliation.
func (m *CreatorSessions) SendMessage(ctx context.Context, sessionID string, in CreatorMessageInput) (*CreatorOutcome, error) {
	req := CreatorMessageRequest{
		SessionID: sessionID, WorkID: in.WorkID, BaseRevisionID: in.BaseRevisionID,
		RequestID: in.RequestID, Input: in.Input, Selection: in.Selection,
	}
	m.mu.Lock()
	sess, ok := m.sessions[sessionID]
	m.mu.Unlock()
	if !ok {
		// A missing session replays only through the durable
		// store: the store is the authority, not the
		// process-local session. Anything else is a missing
		// session, never a fresh Run.
		if prop, err := m.creator.ReplayProposal(ctx, req); err != nil {
			return nil, err
		} else if prop != nil {
			return &CreatorOutcome{
				Ref:       domain.RunRef{SessionID: prop.SourceSessionID, RunID: prop.SourceRunID},
				RunStatus: domain.RunStatusCompleted,
				Kind:      CreatorOutcomeProposalSaved,
				Proposal:  prop,
			}, nil
		}
		return nil, creatorError("session_not_found", "creator session does not exist", domain.RunRef{}, "")
	}
	sess.gate.Lock()
	defer sess.gate.Unlock()
	if sess.closed {
		return nil, creatorError("session_not_found", "creator session does not exist", domain.RunRef{}, "")
	}
	if sess.workID != in.WorkID {
		return nil, creatorError("invalid_input", "creator session belongs to another work", domain.RunRef{}, "")
	}
	// A retained pending outcome is reconciled first. A
	// same-request retry returns its final outcome; any other
	// request waits for it to resolve.
	if sess.pending != nil {
		pendingReq := sess.pending.requestID
		out, err := m.reconcilePendingLocked(ctx, sess)
		if err != nil {
			return nil, err
		}
		if out != nil && pendingReq == in.RequestID {
			return out, nil
		}
	}
	// The durable replay returns the saved proposal without
	// counting an attempt or admitting a Run. The service
	// repeats this check inside SendMessageRetained; it cannot
	// find a proposal this check missed — the session gate
	// serializes all messages for the session, so no Run for
	// this request can save between the two checks.
	if prop, err := m.creator.ReplayProposal(ctx, req); err != nil {
		return nil, err
	} else if prop != nil {
		return &CreatorOutcome{
			Ref:       domain.RunRef{SessionID: prop.SourceSessionID, RunID: prop.SourceRunID},
			RunStatus: domain.RunStatusCompleted,
			Kind:      CreatorOutcomeProposalSaved,
			Proposal:  prop,
		}, nil
	}
	if sess.attempts >= MaxCreatorAttemptsPerSession {
		return nil, creatorError("capacity_exceeded", "creator attempt capacity reached", domain.RunRef{}, "")
	}
	release, ok := m.gate.TryAcquireRun()
	if !ok {
		return nil, creatorError("capacity_exceeded", "concurrent run capacity reached", domain.RunRef{}, "")
	}
	if err := m.gate.ReserveRun(sessionID); err != nil {
		release()
		return nil, creatorError("capacity_exceeded", "retained byte capacity reached", domain.RunRef{}, "")
	}
	outcome, pending, err := m.creator.SendMessageRetained(ctx, req)
	if pending != nil {
		// Uncertain: the Run was admitted and may still commit.
		// Retain the pending outcome with its slot and
		// reservation until a terminal reconciliation. The
		// attempt counts: the Run was admitted.
		sess.attempts++
		sess.pending = &retainedPending{pending: pending, requestID: in.RequestID, release: release}
		sess.touch(m.clock())
		return nil, err
	}
	// Terminal or pre-Run: release the slot now. A Run identity
	// means a Run was admitted and reached a terminal outcome:
	// count the attempt and settle the reservation with the
	// measured retained bytes. No identity means no Run was
	// admitted: refund the reservation.
	release()
	admitted := false
	if outcome != nil && outcome.Ref.RunID != "" {
		admitted = true
	}
	if !admitted {
		if cerr, ok := err.(*CreatorError); ok && cerr.RunRef.RunID != "" {
			admitted = true
		}
	}
	if admitted {
		sess.attempts++
		m.settle(sessionID, runIDOf(outcome, err))
	} else {
		m.gate.RefundRun(sessionID)
	}
	sess.touch(m.clock())
	return outcome, err
}

// runIDOf returns the Run identity of a terminal creator outcome
// or error, or "" when no Run was admitted.
func runIDOf(outcome *CreatorOutcome, err error) string {
	if outcome != nil && outcome.Ref.RunID != "" {
		return outcome.Ref.RunID
	}
	if cerr, ok := err.(*CreatorError); ok {
		return cerr.RunRef.RunID
	}
	return ""
}

// reconcilePendingLocked finalizes the session's retained pending
// outcome. It returns (nil, nil) when there is no pending. When
// the pending resolves, it clears it, settles the reservation with
// the measured retained bytes, releases the slot, and returns the
// outcome. When it is still uncertain, it returns the
// outcome_unavailable error and the pending stays retained. The
// caller must hold the session gate.
func (m *CreatorSessions) reconcilePendingLocked(ctx context.Context, sess *creatorSession) (*CreatorOutcome, error) {
	if sess.pending == nil {
		return nil, nil
	}
	pending := sess.pending
	outcome, err := m.creator.ReconcilePending(ctx, pending.pending)
	if err != nil {
		return nil, err
	}
	sess.pending = nil
	pending.release()
	m.settle(sess.id, pending.pending.ref.RunID)
	sess.touch(m.clock())
	return outcome, nil
}

// settle closes one reservation with the measured retained bytes
// of the terminal Run. A measurement failure keeps the reservation
// (settle with zero): the Run's bytes are unknown, so the
// conservative estimate stands.
func (m *CreatorSessions) settle(sessionID, runID string) {
	if runID == "" {
		return
	}
	measured, err := m.runtime.MeasureRetained(context.Background(), domain.RunRef{SessionID: sessionID, RunID: runID})
	if err != nil {
		measured = 0
	}
	m.gate.SettleRun(sessionID, measured)
}

// Close ends one creator session. A retained pending outcome is
// reconciled first: a still-uncertain Run keeps the session
// fenced. A busy Axiom session (an active Run the host does not
// own) also keeps it fenced for retry. A missing session reports
// session_not_found; a successful close removes the session and
// releases its shared slot.
func (m *CreatorSessions) Close(ctx context.Context, sessionID string) error {
	m.mu.Lock()
	sess, ok := m.sessions[sessionID]
	m.mu.Unlock()
	if !ok {
		return creatorError("session_not_found", "creator session does not exist", domain.RunRef{}, "")
	}
	sess.gate.Lock()
	defer sess.gate.Unlock()
	if sess.closed {
		return creatorError("session_not_found", "creator session does not exist", domain.RunRef{}, "")
	}
	if sess.pending != nil {
		if _, err := m.reconcilePendingLocked(ctx, sess); err != nil {
			return err
		}
	}
	return m.closeLocked(ctx, sess)
}

// closeLocked deletes the Axiom session, removes the session from
// the registry and releases its shared slot. The caller must hold
// the session gate; the pending outcome must already be resolved.
func (m *CreatorSessions) closeLocked(ctx context.Context, sess *creatorSession) error {
	if err := m.runtime.DeleteIdleSession(ctx, sess.id); err != nil {
		if IsSessionBusy(err) {
			return creatorError("session_busy", "creator session has an active run", domain.RunRef{}, "")
		}
		return creatorError("execution_failed", "creator session cannot be closed", domain.RunRef{}, "")
	}
	sess.closed = true
	m.mu.Lock()
	delete(m.sessions, sess.id)
	m.mu.Unlock()
	m.gate.ReleaseSession(sess.id)
	return nil
}

// ExpireIdle reclaims creator sessions past the idle deadline. A
// retained pending outcome is reconciled first; a still-uncertain
// Run skips the session. It returns the IDs whose close failed;
// those sessions stay registered.
func (m *CreatorSessions) ExpireIdle(ctx context.Context) []string {
	now := m.clock()
	m.mu.Lock()
	candidates := make([]*creatorSession, 0, len(m.sessions))
	for _, sess := range m.sessions {
		candidates = append(candidates, sess)
	}
	m.mu.Unlock()
	var failed []string
	for _, sess := range candidates {
		if !sess.gate.TryLock() {
			continue
		}
		failed = m.expireOne(ctx, sess, now, failed)
	}
	return failed
}

// expireOne handles one ExpireIdle candidate. The gate is held on
// entry and released on every path.
func (m *CreatorSessions) expireOne(ctx context.Context, sess *creatorSession, now time.Time, failed []string) []string {
	defer sess.gate.Unlock()
	if sess.closed {
		return failed
	}
	if sess.pending != nil {
		if _, err := m.reconcilePendingLocked(ctx, sess); err != nil {
			return failed
		}
	}
	if now.Sub(sess.lastActivity) <= m.idle {
		return failed
	}
	if err := m.closeLocked(ctx, sess); err != nil {
		return append(failed, sess.id)
	}
	return failed
}

func (s *creatorSession) touch(now time.Time) {
	s.lastActivity = now
}
