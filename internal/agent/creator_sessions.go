package agent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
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
// request it belongs to, the fingerprint of the admitted payload
// (computed once before admission, so a same-ID retry conflicts
// on a changed payload before any reconciliation), and the
// concurrent-Run slot release that finalization must run. At most
// one is retained per session.
type retainedPending struct {
	pending     *pendingCreatorOutcome
	requestID   string
	fingerprint string
	release     func()
}

// pendingFingerprint returns the fingerprint of the pending
// request's admitted payload: the stored fingerprint when the
// pending was created through SendMessage, or a fresh computation
// from the pending request when it was not (a pending retained
// before this field existed). A computation failure is an error,
// never a silent fallback: the conflict check cannot run without
// it.
func (p *retainedPending) pendingFingerprint() (string, error) {
	if p.fingerprint != "" {
		return p.fingerprint, nil
	}
	return work.CreatorProposalFingerprint(p.pending.req.WorkID, p.pending.req.BaseRevisionID, p.pending.req.Input, p.pending.req.Selection)
}

// creatorRequestOutcome is one retained admitted creator outcome,
// keyed by request ID in the session's request map: the canonical
// fingerprint of the admitted payload, and the minimal terminal
// outcome it produced. Only admitted outcomes are retained: a Run
// was started for them, so an identical retry replays the recorded
// outcome instead of starting another paid Run, and a changed
// payload under the same ID conflicts. Pre-Run rejections are never
// recorded: they admitted nothing and stay retryable with the same
// ID. The map is bounded by the attempt cap: one record per admitted
// attempt, at most MaxCreatorAttemptsPerSession entries per session.
//
// The record is minimal on purpose: the full Proposal (candidate,
// operations, diff) is never retained — the durable proposal is the
// authority and is read from the store on replay — and the model's
// acknowledgement of a saved proposal is not retained either (the
// replay returns the durable proposal, no reply). What is retained
// is the fingerprint, the Run identity and status, the outcome
// kind, the bounded answer (for an Answer outcome) or diagnostic
// (for a no-valid-candidate outcome), the durable proposal identity,
// and the terminal error when the Run failed. The admitted input is
// not retained: the incoming input is used for the durable lookup
// after the fingerprint match, which is the same payload.
type creatorRequestOutcome struct {
	fingerprint        string
	ref                domain.RunRef
	runStatus          domain.RunStatus
	kind               CreatorOutcomeKind
	reply              string // Answer reply only; bounded by the publication bound.
	diagnostic         string // NoValidCandidate diagnostic.
	proposalID         string // Durable proposal identity; the proposal itself lives in the store.
	choices            []CreatorAssetChoice
	choiceBaseRevision string
	err                error // Terminal *CreatorError, or nil.
}

// retainedCreatorOutcome is the canonical JSON form of one retained
// creator request outcome, used only to measure the record: the
// same fields the manager retains, nothing else.
type retainedCreatorOutcome struct {
	Fingerprint        string               `json:"fingerprint"`
	SessionID          string               `json:"sessionId"`
	RunID              string               `json:"runId"`
	RunStatus          string               `json:"runStatus"`
	Kind               string               `json:"kind"`
	Reply              string               `json:"reply,omitempty"`
	Diagnostic         string               `json:"diagnostic,omitempty"`
	ProposalID         string               `json:"proposalId,omitempty"`
	Choices            []CreatorAssetChoice `json:"assetChoices,omitempty"`
	ChoiceBaseRevision string               `json:"choiceBaseRevision,omitempty"`
	ErrCode            string               `json:"errorCode,omitempty"`
	ErrMessage         string               `json:"errorMessage,omitempty"`
}

// recordBytes measures one retained creator outcome as canonical
// JSON of everything it retains. It is the host byte count the
// admission gate folds into the Run's settle measurement: the
// record is part of that Run's retained footprint, covered by the
// Run's reservation (see the settle comment). A failed marshal
// never counts zero: the summed field lengths are used instead.
func (r *creatorRequestOutcome) recordBytes() int64 {
	if r == nil {
		return 0
	}
	rec := retainedCreatorOutcome{
		Fingerprint: r.fingerprint,
		SessionID:   r.ref.SessionID,
		RunID:       r.ref.RunID,
		RunStatus:   string(r.runStatus),
		Kind:        string(r.kind),
		Reply:       r.reply,
		Diagnostic:  r.diagnostic,
		ProposalID:  r.proposalID,
		Choices:     r.choices, ChoiceBaseRevision: r.choiceBaseRevision,
	}
	if cerr, ok := r.err.(*CreatorError); ok {
		rec.ErrCode = cerr.Code
		rec.ErrMessage = cerr.Message
	} else if r.err != nil {
		rec.ErrMessage = r.err.Error()
	}
	if data, err := json.Marshal(rec); err == nil {
		return int64(len(data))
	}
	n := len(rec.Fingerprint) + len(rec.SessionID) + len(rec.RunID) + len(rec.RunStatus) +
		len(rec.Kind) + len(rec.Reply) + len(rec.Diagnostic) + len(rec.ProposalID) +
		len(rec.ErrCode) + len(rec.ErrMessage) + len(rec.ChoiceBaseRevision) + maxChoiceWireBytes + 64
	return int64(n)
}

// newCreatorRequestOutcome builds the minimal retained record for
// one admitted terminal outcome (or failure) from the fingerprint
// computed before admission. The caller must have computed the
// fingerprint already; this function never computes one, so a
// record is never silently lost to a fingerprint failure.
func newCreatorRequestOutcome(fingerprint string, outcome *CreatorOutcome, err error) *creatorRequestOutcome {
	rec := &creatorRequestOutcome{fingerprint: fingerprint, err: err}
	if outcome != nil {
		rec.ref = outcome.Ref
		rec.runStatus = outcome.RunStatus
		rec.kind = outcome.Kind
		rec.diagnostic = outcome.Diagnostic
		if outcome.Kind == CreatorOutcomeProposalSaved {
			// The durable proposal is the artifact: retain
			// only its identity. The acknowledgement is not
			// retained — the replay returns the durable
			// proposal, no reply.
			if outcome.Proposal != nil {
				rec.proposalID = outcome.Proposal.ID
			}
		} else if outcome.Kind == CreatorOutcomeAnswer {
			// Only a completed answer is replayed with its
			// reply text. A no-valid-candidate outcome is a 422
			// error envelope with the diagnostic only, so its
			// record keeps ref/status/diagnostic and no reply,
			// however large the model's text was.
			rec.reply = outcome.Reply
			rec.choices = slices.Clone(outcome.AssetChoices)
			if len(rec.choices) > 0 {
				rec.choiceBaseRevision = outcome.choiceBaseRevision
			}
		}
	} else if cerr, ok := err.(*CreatorError); ok {
		rec.ref = cerr.RunRef
		rec.runStatus = cerr.RunStatus
	}
	return rec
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
	activity      creatorActivitySlot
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
	if sess.closed {
		// A close that won the race after the map lookup must
		// report session_not_found, not the state of a closed
		// session.
		return nil, creatorError("session_not_found", "creator session does not exist", domain.RunRef{}, "")
	}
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
		// A SendMessage that captured the session just before a
		// successful close still attempts the durable replay: a
		// saved proposal replays even though the session is
		// gone. Anything else is a missing session.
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
	if sess.cleanupFailed {
		return nil, creatorError("session_closed", "creator session is closed for cleanup", domain.RunRef{}, "")
	}
	if sess.workID != in.WorkID {
		return nil, creatorError("invalid_input", "creator session belongs to another work", domain.RunRef{}, "")
	}
	// The fingerprint of the admitted payload is computed once,
	// before any admission, and reused for the replay, the
	// pending conflict check and the record. A fingerprint
	// failure is reported, never a silently lost record: no Run
	// is admitted on this path, so nothing is recorded.
	fingerprint, ferr := work.CreatorProposalFingerprint(in.WorkID, in.BaseRevisionID, in.Input, in.Selection)
	if ferr != nil {
		return nil, creatorError("execution_failed", "creator request cannot be fingerprinted", domain.RunRef{}, "")
	}
	// A recorded outcome for this request ID replays (or
	// conflicts on a changed payload) before the pending fence:
	// an unrelated already-recorded outcome is not blocked by
	// another request's unresolved Run.
	if out, err, ok := m.replayRequestOutcome(ctx, sess, in, fingerprint); ok {
		return out, err
	}
	// A pending same-ID request with a changed payload conflicts
	// even while the Run is unresolved, before any
	// reconciliation: the conflict is about the admitted request
	// identity, not the Run's eventual outcome. The pending Run
	// is untouched by the conflict.
	if sess.pending != nil && sess.pending.requestID == in.RequestID {
		pendingFP, err := sess.pending.pendingFingerprint()
		if err != nil {
			return nil, creatorError("execution_failed", "creator request cannot be fingerprinted", domain.RunRef{}, "")
		}
		if pendingFP != fingerprint {
			return nil, creatorError("idempotency_conflict", "request ID was used with a different creator message", domain.RunRef{}, "")
		}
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
			if out2, err2, ok := m.replayRequestOutcome(ctx, sess, in, fingerprint); ok {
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
	if req.Selection != nil && req.Selection.AnswerRunID != "" {
		if !sess.offeredAsset(req.BaseRevisionID, req.Selection) {
			return nil, unavailableAssetChoice()
		}
		req.verifiedAssetChoice = true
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
	req.activity = &sess.activity
	outcome, pending, err := m.creator.SendMessageRetained(ctx, req)
	sess.activity.finish(in.RequestID, outcome, pending != nil, err)
	if pending != nil {
		// Uncertain: the Run was admitted and may still commit.
		// Retain the pending outcome with its slot and
		// reservation until a terminal reconciliation. The
		// attempt counts: the Run was admitted. The admitted
		// payload's fingerprint is retained with the pending,
		// so a same-ID retry conflicts on a changed payload
		// before any reconciliation.
		sess.attempts++
		sess.pending = &retainedPending{pending: pending, requestID: in.RequestID, fingerprint: fingerprint, release: release}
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
		// The admitted outcome is retained by request identity:
		// an identical retry replays it, a changed payload
		// conflicts. A pre-Run rejection is not recorded. The
		// record is built from the fingerprint computed before
		// admission, and its bytes are folded into the settle
		// measurement: the record is part of this Run's retained
		// footprint, covered by the Run's reservation.
		rec := newCreatorRequestOutcome(fingerprint, outcome, err)
		m.settle(sessionID, runIDOf(outcome, err), rec.recordBytes())
		m.recordRequestOutcome(sess, in.RequestID, rec)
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
// The caller must hold the session gate. The record is already
// built from the fingerprint computed before admission, so this
// function cannot lose it to a fingerprint failure.
func (m *CreatorSessions) recordRequestOutcome(sess *creatorSession, requestID string, rec *creatorRequestOutcome) {
	if sess.requests == nil {
		sess.requests = make(map[string]*creatorRequestOutcome)
	}
	// One record per admitted attempt; the attempt cap bounds the
	// map (at most MaxCreatorAttemptsPerSession entries).
	sess.requests[requestID] = rec
}

// replayRequestOutcome returns a recorded outcome for this request
// ID, or reports not found. A changed payload under the same ID
// conflicts instead of starting another Run. The fingerprint is
// the one computed once before admission, not recomputed here. A
// recorded proposal outcome reads its proposal from the durable
// store: the store is the authority, so a lookup failure is a
// typed error and a missing proposal is outcome_unavailable —
// never the stale cached status as authoritative. The incoming
// input is used for the lookup: the fingerprint match makes it
// the same payload the record was admitted with. The caller must
// hold the session gate.
func (m *CreatorSessions) replayRequestOutcome(ctx context.Context, sess *creatorSession, in CreatorMessageInput, fingerprint string) (*CreatorOutcome, error, bool) {
	rec, ok := sess.requests[in.RequestID]
	if !ok {
		return nil, nil, false
	}
	if rec.fingerprint != fingerprint {
		return nil, creatorError("idempotency_conflict", "request ID was used with a different creator message", domain.RunRef{}, ""), true
	}
	out := &CreatorOutcome{
		Ref: rec.ref, RunStatus: rec.runStatus, Kind: rec.kind,
		Reply: rec.reply, Diagnostic: rec.diagnostic,
		AssetChoices: slices.Clone(rec.choices), choiceBaseRevision: rec.choiceBaseRevision,
	}
	if rec.kind == CreatorOutcomeProposalSaved {
		// The durable proposal is the authority: read it from
		// the store. A lookup failure surfaces as a typed
		// error; a missing proposal means the durable record is
		// gone and the outcome cannot be replayed. The replay
		// returns the saved proposal with its current status
		// and no reply, like the durable replay: the proposal
		// is the retained artifact, and the model's
		// acknowledgement text is not retained.
		prop, err := m.creator.ReplayProposal(ctx, CreatorMessageRequest{
			SessionID: sess.id, WorkID: in.WorkID, BaseRevisionID: in.BaseRevisionID,
			RequestID: in.RequestID, Input: in.Input, Selection: in.Selection,
		})
		if err != nil {
			return nil, err, true
		}
		if prop == nil {
			return nil, creatorError("outcome_unavailable", "creator proposal outcome cannot be replayed", rec.ref, rec.runStatus), true
		}
		out.Proposal = prop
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
	// The reconciled outcome is recorded under the pending
	// request's admitted fingerprint — computed once before that
	// request's admission — and its bytes are folded into the
	// settle measurement like any admitted outcome's.
	fingerprint, ferr := pending.pendingFingerprint()
	if ferr != nil {
		return nil, creatorError("execution_failed", "creator request cannot be fingerprinted", domain.RunRef{}, ""), true
	}
	rec := newCreatorRequestOutcome(fingerprint, outcome, err)
	m.settle(sess.id, pending.pending.ref.RunID, rec.recordBytes())
	m.recordRequestOutcome(sess, pending.requestID, rec)
	sess.activity.finish(pending.requestID, outcome, false, err)
	sess.touch(m.clock())
	return outcome, err, true
}

// settle closes one reservation with the measured retained bytes
// of the terminal Run plus the host outcome record's bytes. The
// record is part of the Run's retained footprint, not an extra
// level on top of the reservation: the per-Run reservation
// (4 MiB) is also the host allowance for that Run's outcome
// record. The reservation covers it in practice — the enforced
// per-Run caps sum to about 2.02 MiB of Run retention and a
// record holds at most a 1 MiB bounded answer plus identity, so
// a near-cap Run (1.58 MiB measured) plus its record (~0.9 MiB)
// stays inside — and any excess over the reservation is charged
// by SettleRun, so the session and global totals still reflect
// the actual bytes and further admissions stop. Counting the
// record in the host level instead would double-count it and
// break the 32-attempt contract: 32 reservations exactly fill
// the 128 MiB session quota, so any per-attempt byte on top of
// the reservations would reject the 32nd small attempt. A
// measurement failure keeps the reservation (settle with zero):
// the Run's bytes are unknown, so the conservative estimate
// stands. The measurement runs on a bounded context, never the
// caller's unbounded one.
func (m *CreatorSessions) settle(sessionID, runID string, recordBytes int64) {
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
	// The host outcome record is part of this Run's retained
	// footprint: fold its bytes into the measured value, so the
	// reservation must cover the Run plus its record and any
	// excess is charged.
	m.gate.SettleRun(sessionID, measured+recordBytes)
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
		sess.activity.close()
		return creatorError("cleanup_failed", "creator session cleanup failed", domain.RunRef{}, "")
	}
	sess.closed = true
	sess.activity.close()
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
