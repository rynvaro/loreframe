package agent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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

// creatorRequestOutcome is one retained admitted creator outcome,
// keyed by request ID in the session's request map: the canonical
// fingerprint of the admitted payload, the terminal outcome (or
// failure) it produced, and the admitted input the outcome belongs
// to. Only admitted outcomes are retained: a Run was started for
// them, so an identical retry replays the recorded outcome instead
// of starting another paid Run, and a changed payload under the
// same ID conflicts. Pre-Run rejections are never recorded: they
// admitted nothing and stay retryable with the same ID. The map is
// bounded by the attempt cap: one record per admitted attempt, at
// most MaxCreatorAttemptsPerSession entries per session. The
// outcome is the bounded application outcome (reply, proposal
// reference, diagnostic) — never a copy of the Axiom transcript,
// which the store owns.
type creatorRequestOutcome struct {
	fingerprint string
	input       CreatorMessageInput
	outcome     *CreatorOutcome
	err         error
}

// creatorSession is one creator conversation: its work binding, its
// attempt count, its retained pending outcome, and its lifecycle.
// gate serializes lookup, admission and finalization for the
// session; lastActivity drives idle expiry. The session is removed
// from the registry on close; closed sessions never resurrect.
// requests retains every admitted terminal outcome by request ID
// (finding 1); cleanupFailed fences admission after a cleanup
// failure, admitting only a close retry (finding 2).
type creatorSession struct {
	gate          sync.Mutex
	id            string
	workID        string
	createdAt     time.Time
	lastActivity  time.Time
	attempts      int
	pending       *retainedPending
	requests      map[string]*creatorRequestOutcome
	closed        bool
	cleanupFailed bool
}

// creatorCreationRecord is one retained creator session creation
// retry mapping (D7 §4): the fingerprint of the creation request
// scope and the session it created. It is retained while the
// session is retained and after close, so a retry after response
// loss reports the closed outcome instead of resurrecting the
// session. Eviction ends the deduplication promise for that
// request ID.
type creatorCreationRecord struct {
	fingerprint string
	sessionID   string
}

// creatorCreationFingerprint is the deterministic fingerprint of
// a creator creation request scope: the kind plus the exact work
// the session is bound to. Creator creation pins no revision —
// the first message pins its base against the current head — so
// the work ID is the whole scope. The same request ID with a
// different fingerprint is a conflict, not a replay.
func creatorCreationFingerprint(workID string) (string, error) {
	data, err := json.Marshal(struct {
		Kind   string `json:"kind"`
		WorkID string `json:"workId"`
	}{Kind: "creator", WorkID: workID})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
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
// serialized by the creation mutex; per-session work is serialized
// by the session gate. The shared gate's mutex is a leaf lock: it
// is never held across a call into another package.
type CreatorSessions struct {
	creator *CreatorService
	runtime *Runtime
	gate    *admission.Gate
	clock   func() time.Time
	idle    time.Duration
	newID   func() (string, error)

	mu            sync.Mutex
	createMu      sync.Mutex
	sessions      map[string]*creatorSession
	creations     map[string]*creatorCreationRecord
	creationOrder []string // FIFO creation record order, for bounded eviction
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
		sessions:  make(map[string]*creatorSession),
		creations: make(map[string]*creatorCreationRecord),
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
// shared retained-session slot for it. A workID and a request ID
// are required; the work itself is not read here — the first
// message pins its base against the current head.
//
// Creation is idempotent within the bounded process-local record
// (D7 §4): the same request ID with the same work replays the
// original session ID, and after the session is closed it reports
// session_closed instead of resurrecting it. The same ID with a
// different work conflicts. Creation idempotency is only
// guaranteed while the record is retained; once the bound evicts
// a removed session's record there is no deduplication promise,
// and any newly admitted creation uses a fresh non-reused session
// ID. A request ID is required: without one the retry cannot be
// recognized.
func (m *CreatorSessions) Create(ctx context.Context, workID, requestID string) (string, error) {
	if workID == "" {
		return "", creatorError("invalid_input", "work ID is required", domain.RunRef{}, "")
	}
	if requestID == "" {
		return "", creatorError("invalid_input", "request ID is required", domain.RunRef{}, "")
	}
	if len(requestID) > work.MaxRequestIDLength {
		return "", creatorError("invalid_input", "request ID is over the length limit", domain.RunRef{}, "")
	}
	// Serialize creation: two Creates with the same request ID
	// must not both pass the replay check.
	m.createMu.Lock()
	defer m.createMu.Unlock()
	fingerprint, err := creatorCreationFingerprint(workID)
	if err != nil {
		return "", creatorError("execution_failed", "creator session cannot be created", domain.RunRef{}, "")
	}
	if rec, ok := m.creations[requestID]; ok {
		if rec.fingerprint != fingerprint {
			return "", creatorError("idempotency_conflict", "request ID was used with a different work", domain.RunRef{}, "")
		}
		return m.replayCreation(rec)
	}
	// Reserve a creation retry record slot before publishing: a
	// live session's record is never evicted, so when every slot
	// belongs to a retained session the creation is rejected and
	// nothing is published. The reservation is held under
	// createMu until storeCreation below, so no other Create can
	// consume the slot in between. Reserving evicts nothing, so
	// a creation that fails after this point leaves other
	// requests' records untouched.
	if !m.reserveCreationSlot() {
		return "", creatorError("capacity_exceeded", "creation record capacity reached", domain.RunRef{}, "")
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
	m.sessions[id] = &creatorSession{id: id, workID: workID, createdAt: now, lastActivity: now, requests: make(map[string]*creatorRequestOutcome)}
	m.mu.Unlock()
	m.storeCreation(requestID, fingerprint, id)
	return id, nil
}

// replayCreation returns the original session ID of a creation
// request. A session that is gone reports session_closed rather
// than resurrecting: the record is retained after close exactly
// so the retry learns the session is closed. The session gate
// recheck covers a session closing concurrently with the replay.
func (m *CreatorSessions) replayCreation(rec *creatorCreationRecord) (string, error) {
	m.mu.Lock()
	sess, ok := m.sessions[rec.sessionID]
	m.mu.Unlock()
	if !ok {
		return "", creatorError("session_closed", "creator session is closed", domain.RunRef{}, "")
	}
	if !sess.gate.TryLock() {
		// The session is running a paid Run: a creation replay
		// does not wait for it (Create holds createMu while
		// replaying), it reports session_busy instead.
		return "", creatorError("session_busy", "creator session has an operation in flight", domain.RunRef{}, "")
	}
	closed := sess.closed
	cleanupFailed := sess.cleanupFailed
	sess.gate.Unlock()
	if closed || cleanupFailed {
		return "", creatorError("session_closed", "creator session is closed", domain.RunRef{}, "")
	}
	return rec.sessionID, nil
}

// reserveCreationSlot reports whether a slot is available for a
// new creation record: room below the bound, or a dead record
// that storeCreation may evict. It evicts nothing itself, so a
// creation that fails after reserving leaves other requests'
// records untouched. The caller must hold createMu. The slot
// stays reserved until the caller stores the record: creation
// runs under createMu, so no other Create can consume it, and a
// dead record stays dead — sessions leave the map only through
// close or expiry, never re-enter it.
func (m *CreatorSessions) reserveCreationSlot() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.creationOrder) < DefaultCreatorMaxCreationRecords {
		return true
	}
	for _, id := range m.creationOrder {
		rec := m.creations[id]
		if _, ok := m.sessions[rec.sessionID]; ok {
			continue
		}
		return true
	}
	return false
}

// storeCreation retains a creation retry record in the slot
// reserved by reserveCreationSlot, evicting one removed
// session's record when the bound is reached. The caller must
// hold createMu, must have reserved a slot, and must call it
// only after the session is published, so a failed creation
// never leaves a record behind. A live session's record is never
// evicted. Eviction ends the deduplication promise for that
// request ID (D7 §4).
func (m *CreatorSessions) storeCreation(requestID, fingerprint, sessionID string) {
	if _, ok := m.creations[requestID]; ok {
		return
	}
	if len(m.creationOrder) >= DefaultCreatorMaxCreationRecords {
		m.mu.Lock()
		for i, id := range m.creationOrder {
			rec := m.creations[id]
			if _, ok := m.sessions[rec.sessionID]; ok {
				continue
			}
			m.creationOrder = append(m.creationOrder[:i], m.creationOrder[i+1:]...)
			delete(m.creations, id)
			break
		}
		m.mu.Unlock()
	}
	m.creations[requestID] = &creatorCreationRecord{fingerprint: fingerprint, sessionID: sessionID}
	m.creationOrder = append(m.creationOrder, requestID)
}

// Get returns the read-only state of one creator session.
func (m *CreatorSessions) Get(sessionID string) (*CreatorSessionInfo, error) {
	m.mu.Lock()
	sess, ok := m.sessions[sessionID]
	m.mu.Unlock()
	if !ok {
		return nil, creatorError("session_not_found", "creator session does not exist", domain.RunRef{}, "")
	}
	if !sess.gate.TryLock() {
		// A read during an in-flight operation does not wait for a
		// paid Run: the caller is a competing request (D7 409 busy).
		return nil, creatorError("session_busy", "creator session has an operation in flight", domain.RunRef{}, "")
	}
	defer sess.gate.Unlock()
	if sess.cleanupFailed {
		return nil, creatorError("session_closed", "creator session is closed for cleanup", domain.RunRef{}, "")
	}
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
// The session gate serializes the whole admission — recorded
// outcome replay, pending reconciliation, durable replay lookup,
// Run admission and finalization — so a concurrent duplicate
// cannot start a second Run for the same request. Competing
// messages do not wait for a Run in flight: the gate is tried,
// not held, and a competing request reports session_busy (D7 409
// busy).
//
// Order: the session must exist (a missing session replays only
// through the durable store, never starts a Run); a recorded
// outcome for this request ID replays (or conflicts on a changed
// payload) before the pending fence; a retained pending outcome
// is reconciled next (a same-request retry returns its recorded
// outcome; any other request records it and continues); the
// durable replay returns the saved proposal without counting an
// attempt; the 32-attempt cap rejects before any model call; the
// Run slot and reservation are acquired before the service runs;
// a terminal outcome settles the reservation with the measured
// retained bytes, releases the slot, and is recorded by request
// identity; a pre-Run rejection refunds both and is not
// recorded; an uncertain outcome retains the pending outcome
// with its slot and reservation until a terminal reconciliation.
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
	if !sess.gate.TryLock() {
		// A competing message does not wait for the Run in
		// flight: it reports session_busy (D7 409 busy).
		return nil, creatorError("session_busy", "creator session has an operation in flight", domain.RunRef{}, "")
	}
	defer sess.gate.Unlock()
	if sess.closed {
		return nil, creatorError("session_not_found", "creator session does not exist", domain.RunRef{}, "")
	}
	if sess.cleanupFailed {
		return nil, creatorError("session_closed", "creator session is closed for cleanup", domain.RunRef{}, "")
	}
	if sess.workID != in.WorkID {
		return nil, creatorError("invalid_input", "creator session belongs to another work", domain.RunRef{}, "")
	}
	// A recorded outcome for this request ID replays (or
	// conflicts on a changed payload) before the pending fence:
	// an unrelated already-recorded outcome is not blocked by
	// another request's unresolved Run.
	if out, err, ok := m.replayRequestOutcome(ctx, sess, in); ok {
		return out, err
	}
	// A retained pending outcome is reconciled next. A
	// same-request retry returns its recorded outcome; any other
	// request records it and continues with its own Run.
	if sess.pending != nil {
		pendingReq := sess.pending.requestID
		out, err, cleared := m.reconcilePendingLocked(ctx, sess)
		if !cleared {
			return nil, err
		}
		if pendingReq == in.RequestID {
			// The reconciled outcome is recorded by request
			// identity; replay it (or conflict on a changed
			// payload). The fallback returns the reconciled
			// outcome itself if recording was impossible.
			if out2, err2, ok := m.replayRequestOutcome(ctx, sess, in); ok {
				return out2, err2
			}
			return out, err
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
	// Refresh the host-retained level (trace capture) before
	// reserving: trace bytes do not fit inside the per-Run
	// reservation, so the quota check must see them.
	m.gate.SetHostRetained(sessionID, m.runtime.MeasureHostRetained(sessionID))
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
		// The admitted outcome is retained by request identity:
		// an identical retry replays it, a changed payload
		// conflicts. A pre-Run rejection is not recorded.
		m.recordRequestOutcome(sess, in, outcome, err)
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

// recordRequestOutcome retains one admitted terminal outcome (or
// failure) by request identity, under the session's request map.
// The caller must hold the session gate. A fingerprint error
// leaves nothing recorded: the outcome is returned normally and a
// retry admits a fresh Run instead of replaying it.
func (m *CreatorSessions) recordRequestOutcome(sess *creatorSession, in CreatorMessageInput, outcome *CreatorOutcome, err error) {
	fingerprint, ferr := work.CreatorProposalFingerprint(in.WorkID, in.BaseRevisionID, in.Input, in.Selection)
	if ferr != nil {
		return
	}
	if sess.requests == nil {
		sess.requests = make(map[string]*creatorRequestOutcome)
	}
	// One record per admitted attempt; the attempt cap bounds the
	// map (at most MaxCreatorAttemptsPerSession entries).
	sess.requests[in.RequestID] = &creatorRequestOutcome{
		fingerprint: fingerprint, input: in, outcome: outcome, err: err,
	}
}

// replayRequestOutcome returns a recorded outcome for this request
// ID, or reports not found. A changed payload under the same ID
// conflicts instead of starting another Run. A recorded proposal
// outcome refreshes its proposal status from the durable store
// (the current status, as a durable replay would report) while
// keeping the recorded reply; a refresh failure keeps the
// recorded proposal. The caller must hold the session gate.
func (m *CreatorSessions) replayRequestOutcome(ctx context.Context, sess *creatorSession, in CreatorMessageInput) (*CreatorOutcome, error, bool) {
	rec, ok := sess.requests[in.RequestID]
	if !ok {
		return nil, nil, false
	}
	fingerprint, err := work.CreatorProposalFingerprint(in.WorkID, in.BaseRevisionID, in.Input, in.Selection)
	if err != nil {
		return nil, creatorError("execution_failed", "creator request cannot be fingerprinted", domain.RunRef{}, ""), true
	}
	if rec.fingerprint != fingerprint {
		return nil, creatorError("idempotency_conflict", "request ID was used with a different creator message", domain.RunRef{}, ""), true
	}
	out := rec.outcome
	if out != nil && out.Proposal != nil {
		if prop, err := m.creator.ReplayProposal(ctx, CreatorMessageRequest{
			SessionID: sess.id, WorkID: in.WorkID, BaseRevisionID: in.BaseRevisionID,
			RequestID: in.RequestID, Input: rec.input.Input, Selection: rec.input.Selection,
		}); err == nil && prop != nil {
			refreshed := *out
			refreshed.Proposal = prop
			out = &refreshed
		}
	}
	if out != nil && out.Kind == CreatorOutcomeProposalSaved {
		// A proposal replay returns the saved proposal with its
		// current status and no reply, like the durable replay:
		// the proposal is the retained artifact, and the
		// model's acknowledgement text is not retained. An
		// answer replay keeps its reply: the reply is the
		// outcome.
		replayed := *out
		replayed.Reply = ""
		out = &replayed
	}
	return out, rec.err, true
}

// reconcilePendingLocked finalizes the session's retained pending
// outcome. It returns (nil, nil, false) when there is no pending.
// Only an uncertain outcome keeps the pending retained: the Run
// may still commit, so nothing is settled or released, and the
// outcome_unavailable error is returned with cleared=false. A
// terminal outcome — confirmed success OR failure (a verified
// Failed/Cancelled Run, or a known storage failure) — clears the
// pending, settles the reservation with the measured retained
// bytes, releases the slot, records the original request's
// outcome by request identity, and returns it with cleared=true.
// The caller must hold the session gate.
func (m *CreatorSessions) reconcilePendingLocked(ctx context.Context, sess *creatorSession) (*CreatorOutcome, error, bool) {
	if sess.pending == nil {
		return nil, nil, false
	}
	pending := sess.pending
	// Reconciliation is a local store read on a bounded context:
	// the caller's context may be unbounded (an HTTP request) or
	// already cancelled, and a settlement must not hang.
	rctx, cancel := context.WithTimeout(ctx, DefaultCreatorReconcileTimeout)
	defer cancel()
	outcome, err := m.creator.ReconcilePending(rctx, pending.pending)
	if err != nil && isCreatorError(err, "outcome_unavailable") {
		return nil, err, false
	}
	sess.pending = nil
	pending.release()
	m.settle(sess.id, pending.pending.ref.RunID)
	m.recordRequestOutcome(sess, CreatorMessageInput{
		WorkID: pending.pending.req.WorkID, BaseRevisionID: pending.pending.req.BaseRevisionID,
		RequestID: pending.requestID, Input: pending.pending.req.Input, Selection: pending.pending.req.Selection,
	}, outcome, err)
	sess.touch(m.clock())
	return outcome, err, true
}

// settle closes one reservation with the measured retained bytes
// of the terminal Run. A measurement failure keeps the reservation
// (settle with zero): the Run's bytes are unknown, so the
// conservative estimate stands. The measurement runs on a
// bounded context, never the caller's unbounded one.
func (m *CreatorSessions) settle(sessionID, runID string) {
	if runID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), DefaultCreatorReconcileTimeout)
	defer cancel()
	measured, err := m.runtime.MeasureRetained(ctx, domain.RunRef{SessionID: sessionID, RunID: runID})
	if err != nil {
		// The Run's bytes are unknown, so the conservative
		// estimate stands — and the session admits nothing
		// further: its totals no longer reflect reality.
		measured = 0
		m.gate.FlagMeasurementFailed(sessionID)
	}
	m.gate.SettleRun(sessionID, measured)
	// Refresh the host-retained level: the Run's traces were
	// captured while it ran.
	m.gate.SetHostRetained(sessionID, m.runtime.MeasureHostRetained(sessionID))
}

// Close ends one creator session. A retained pending outcome is
// reconciled first: a still-uncertain Run keeps the session
// fenced; a terminal outcome (confirmed success or failure) lets
// the close proceed. A busy Axiom session (an active Run the host
// does not own) also keeps it fenced for retry. A missing session
// reports session_not_found; a successful close removes the
// session and releases its shared slot. A cleanup failure fences
// admission (session_closed for new operations) and only a close
// retry is admitted. Close does not wait for a Run in flight: a
// competing close reports session_busy.
func (m *CreatorSessions) Close(ctx context.Context, sessionID string) error {
	m.mu.Lock()
	sess, ok := m.sessions[sessionID]
	m.mu.Unlock()
	if !ok {
		return creatorError("session_not_found", "creator session does not exist", domain.RunRef{}, "")
	}
	if !sess.gate.TryLock() {
		return creatorError("session_busy", "creator session has an operation in flight", domain.RunRef{}, "")
	}
	defer sess.gate.Unlock()
	if sess.closed {
		return creatorError("session_not_found", "creator session does not exist", domain.RunRef{}, "")
	}
	if sess.pending != nil {
		if _, err, cleared := m.reconcilePendingLocked(ctx, sess); !cleared {
			return err
		}
	}
	return m.closeLocked(ctx, sess)
}

// closeLocked deletes the Axiom session, removes the session from
// the registry and releases its shared slot. The caller must hold
// the session gate; the pending outcome must already be resolved.
// A cleanup failure fences admission: the session stays
// registered with its shared slot, cleanupFailed is set, and
// closeLocked reports cleanup_failed (D7 section 8) — new
// operations and creation replays report session_closed until a
// close retry succeeds.
func (m *CreatorSessions) closeLocked(ctx context.Context, sess *creatorSession) error {
	if err := m.runtime.DeleteIdleSession(ctx, sess.id); err != nil {
		if IsSessionBusy(err) {
			return creatorError("session_busy", "creator session has an active run", domain.RunRef{}, "")
		}
		sess.cleanupFailed = true
		return creatorError("cleanup_failed", "creator session cleanup failed", domain.RunRef{}, "")
	}
	sess.closed = true
	sess.cleanupFailed = false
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
		if _, _, cleared := m.reconcilePendingLocked(ctx, sess); !cleared {
			return failed
		}
	}
	// A fenced session gets its cleanup retried regardless of
	// idle: the fence exists to retry the cleanup, not to wait.
	if !sess.cleanupFailed && now.Sub(sess.lastActivity) <= m.idle {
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
