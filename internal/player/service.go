package player

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/rynvaro/loreframe/internal/work"
)

// Service is the player runtime: it owns the play session registry,
// session lifecycle, action admission and the dialogue boundary.
// A Service is safe for concurrent use. Sessions are independent:
// one session's operations never block another session's.
//
// Lock discipline. Three locks, one order, never nested the other
// way:
//
//   - createMu serializes session creation (Start), so two Starts
//     with the same request ID cannot both pass the creation
//     replay check. It is the outermost lock: it may be held
//     while taking the service mutex, never the reverse.
//     Creation records are guarded by createMu; the reservation
//     and ID allocation below also read the registry maps, so
//     they take the service mutex while holding createMu.
//   - The service mutex protects the registry maps (sessions,
//     fenced) only. It is never taken while holding a session
//     gate, and the gate is never taken while holding it:
//     lookup releases it before any gate operation.
//   - A session gate serializes that session's operations. The
//     session mutex protects that session's mutable fields and is
//     only held for short critical sections, never across model
//     I/O. Lock order is always gate, then session mutex.
//
// Lifecycle flags (closing, cleanupFailed, closed, uncertain) are
// written only while holding the session gate (and under the
// session mutex, so a reader without the gate sees a consistent
// value). A session removed between registry lookup and gate
// acquisition is detected by rechecking the flags after acquiring
// the gate: a closed session reports session_not_found, a fenced
// one session_closed, an uncertain one outcome_unavailable.
type Service struct {
	mu            sync.Mutex
	createMu      sync.Mutex
	cfg           Config
	reader        RevisionReader
	sessions      map[string]*Session
	fenced        map[string]*Session // cleanup-failed sessions, admission fenced
	creations     map[string]*creationRecord
	creationOrder []string // FIFO creation record order, for bounded eviction
}

// NewService builds a player Service over a revision reader. The
// reader must not be nil.
func NewService(reader RevisionReader, cfg Config) (*Service, error) {
	if reader == nil {
		return nil, errCandidate(CodeExecutionFailed, "revision reader is required")
	}
	return &Service{
		cfg:       cfg.applyDefaults(),
		reader:    reader,
		sessions:  make(map[string]*Session),
		fenced:    make(map[string]*Session),
		creations: make(map[string]*creationRecord),
	}, nil
}

// StartRequest is one session creation request. RequestID is
// required: it keys the bounded process-local creation retry
// record (D7 section 4). An identical retry returns the original
// session; the same ID with a different work or revision
// conflicts.
type StartRequest struct {
	WorkID     string
	RevisionID string
	RequestID  string
}

// StartResult is the outcome of starting play: the new session
// identities and the initial state and view.
type StartResult struct {
	SessionID         string    `json:"sessionId"`
	DialogueSessionID string    `json:"dialogueSessionId"`
	WorkID            string    `json:"workId"`
	RevisionID        string    `json:"revisionId"`
	State             GameState `json:"state"`
	View              *PageView `json:"view"`
}

// creationRecord is one retained session creation retry mapping
// (D7 section 4): the fingerprint of the creation request scope
// and the session it created. It is retained while the session is
// retained and after close, so a retry after response loss
// reports the closed outcome instead of resurrecting the session.
// Eviction ends the deduplication promise for that request ID.
// The dialogue ID is retained alongside the play ID so a replay
// can verify the looked-up session is the one this record
// created: a reused play ID must never resolve to a new session.
type creationRecord struct {
	fingerprint string
	sessionID   string
	dialogueID  string
}

// creationFingerprint is the deterministic fingerprint of a
// creation request scope: the kind plus the exact work/revision
// pair. The same request ID with a different fingerprint is a
// conflict, not a replay.
func creationFingerprint(workID, revisionID string) (string, error) {
	data, err := json.Marshal(struct {
		Kind       string `json:"kind"`
		WorkID     string `json:"workId"`
		RevisionID string `json:"revisionId"`
	}{Kind: "play", WorkID: workID, RevisionID: revisionID})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// Start loads an exact work/revision pair, verifies the definition,
// pins it and publishes a new session. The latest work head never
// changes an active session; a new revision or restart creates a
// new session with fresh defaults. The session is published only
// after initialization succeeds.
//
// Creation is idempotent within the bounded process-local record:
// the same RequestID with the same work/revision scope replays the
// original session identities and initial view, and after the
// session is closed it reports session_closed instead of
// resurrecting it. The same ID with a different scope conflicts.
func (s *Service) Start(ctx context.Context, req StartRequest) (*StartResult, error) {
	if req.WorkID == "" || req.RevisionID == "" {
		return nil, errRequest(CodeInvalidInput, "workId and revisionId are required")
	}
	if req.RequestID == "" {
		return nil, errRequest(CodeInvalidInput, "requestId is required")
	}
	if len(req.RequestID) > MaxRequestIDLength {
		return nil, errRequest(CodeInvalidInput, "requestId is over the %d byte limit", MaxRequestIDLength)
	}
	// Serialize creation: two Starts with the same request ID
	// must not both pass the replay check.
	s.createMu.Lock()
	defer s.createMu.Unlock()
	fingerprint, err := creationFingerprint(req.WorkID, req.RevisionID)
	if err != nil {
		return nil, errCandidate(CodeExecutionFailed, "creation request cannot be fingerprinted: %v", err)
	}
	if rec, ok := s.creations[req.RequestID]; ok {
		if rec.fingerprint != fingerprint {
			return nil, errOperation(CodeIdempotencyConflict, "requestId %q was used with a different work or revision", req.RequestID)
		}
		return s.replayCreation(ctx, rec)
	}
	rev, err := s.reader.ReadRevision(ctx, req.WorkID, req.RevisionID)
	if err != nil {
		if errors.Is(err, ErrRevisionNotFound) {
			return nil, errRequest(CodeRevisionNotFound, "revision %q of work %q does not exist", req.RevisionID, req.WorkID)
		}
		return nil, errCandidate(CodeExecutionFailed, "revision %q of work %q cannot be read: %v", req.RevisionID, req.WorkID, err)
	}
	if rev == nil || rev.Definition == nil {
		return nil, errCandidate(CodeExecutionFailed, "revision %q of work %q has no definition", req.RevisionID, req.WorkID)
	}
	// The reader must return the exact requested identity. A
	// mismatched revision is a composition failure, not a
	// playable session. The pinned definition is treated as
	// immutable from here on: the service never mutates it, all
	// mutable state is staged on copies.
	if rev.WorkID != req.WorkID || rev.RevisionID != req.RevisionID {
		return nil, errCandidate(CodeExecutionFailed, "revision reader returned a different work/revision identity")
	}
	if err := work.Validate(rev.Definition, work.CatalogForWork(s.cfg.Catalog, req.WorkID)); err != nil {
		return nil, err
	}
	values, err := rev.Definition.DefaultValues()
	if err != nil {
		return nil, errCandidate(CodeExecutionFailed, "revision %q defaults cannot be initialized: %v", req.RevisionID, err)
	}
	initial := GameState{
		CurrentPageID: rev.Definition.EntryPageID,
		Values:        values,
		StateSequence: 0,
	}
	// Build the initial view before publishing: a definition whose
	// initial view cannot be projected is not a usable session,
	// so Start fails here instead of publishing a session that
	// can never render.
	view, err := BuildPageView(rev.Definition, req.RevisionID, initial.CurrentPageID, initial, work.CatalogForWork(s.cfg.Catalog, req.WorkID))
	if err != nil {
		return nil, err
	}
	// Reserve a creation retry record slot before publishing: a
	// live session's record is never evicted, so when every slot
	// belongs to a retained session the creation is rejected and
	// nothing is published. The reservation is held under
	// createMu until storeCreation below, so no other Start can
	// consume the slot in between. Reserving evicts nothing, so
	// a creation that fails after this point leaves other
	// requests' records untouched.
	if !s.reserveCreationSlot() {
		return nil, errRequest(CodeCapacityExceeded, "creation record capacity %d reached", s.cfg.MaxCreationRecords)
	}
	now := s.cfg.Clock()
	s.mu.Lock()
	if len(s.sessions)+len(s.fenced) >= s.cfg.MaxSessions {
		s.mu.Unlock()
		return nil, errRequest(CodeCapacityExceeded, "session capacity %d reached", s.cfg.MaxSessions)
	}
	playID, dialogueID, err := s.allocateSessionIDsLocked()
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	// Reserve a shared retained-session slot (T10): the D7
	// section 9 total spans creator and player conversations.
	// The slot is keyed by the dialogue session identity — the
	// model session the gate's Run reservations charge against —
	// so one conversation holds exactly one slot however it is
	// addressed. The gate mutex is a leaf lock — it is never held
	// across a call into another package — so taking it under the
	// service mutex cannot deadlock. A failure here publishes
	// nothing and stores no creation record.
	if s.cfg.Admission != nil {
		if err := s.cfg.Admission.AdmitSession(dialogueID); err != nil {
			s.mu.Unlock()
			return nil, errRequest(CodeCapacityExceeded, "shared session capacity reached")
		}
	}
	sess := &Session{
		id:                playID,
		workID:            req.WorkID,
		revisionID:        req.RevisionID,
		def:               rev.Definition,
		dialogueSessionID: dialogueID,
		state: sessionState{
			currentPageID: initial.CurrentPageID,
			values:        copyValues(initial.Values),
			sequence:      0,
		},
		records:      make(map[string]*requestRecord),
		lastActivity: now,
	}
	s.sessions[playID] = sess
	s.mu.Unlock()
	s.storeCreation(req.RequestID, fingerprint, playID, dialogueID)

	return &StartResult{
		SessionID:         playID,
		DialogueSessionID: dialogueID,
		WorkID:            req.WorkID,
		RevisionID:        req.RevisionID,
		State:             initial,
		View:              view,
	}, nil
}

// replayCreation returns the original outcome of a creation
// request: the original session identities and the initial view
// rebuilt from the pinned definition. A session that is gone or
// fenced reports session_closed rather than resurrecting. The
// lifecycle is rechecked coherently with cleanup and idle expiry:
// a closing session reports session_closed, an uncertain one
// outcome_unavailable, and an idle session is expired first, so a
// creation replay never returns a usable view of a session no
// operation may use. The looked-up session's dialogue identity
// must match the record: a reused play ID never resolves to a new
// session. A competing operation in flight returns busy; the
// caller may retry the same request ID.
func (s *Service) replayCreation(ctx context.Context, rec *creationRecord) (*StartResult, error) {
	sess, status := s.lookup(rec.sessionID)
	switch status {
	case lookupNotFound, lookupFenced:
		return nil, errRequest(CodeSessionClosed, "session %q is closed", rec.sessionID)
	}
	if sess.dialogueSessionID != rec.dialogueID {
		return nil, errRequest(CodeSessionClosed, "session %q is closed", rec.sessionID)
	}
	if !sess.gate.TryLock() {
		// Busy: distinguish a cleanup in flight (or a fenced,
		// closed or uncertain session) from a plain in-flight
		// operation, using the lifecycle flags under the session
		// mutex. Only a live session with an operation in flight
		// reports busy.
		closed, fenced, uncertain := sess.lifecycleState()
		if closed {
			return nil, errRequest(CodeSessionNotFound, "session %q does not exist", sess.id)
		}
		if fenced || sess.isClosing() {
			return nil, errRequest(CodeSessionClosed, "session %q is closed for cleanup", sess.id)
		}
		if uncertain {
			return nil, uncertainFenceError(sess, sess.uncertainRun())
		}
		return nil, errOperation(CodeBusy, "session %q has an operation in flight", sess.id)
	}
	// expireIfIdle returns nil with the gate held, or an error
	// with the gate released (cleanup ran or the session was
	// already closed/fenced). An uncertain session is never
	// expired: it returns nil and is fenced by the check below.
	if err := s.expireIfIdle(ctx, sess); err != nil {
		return nil, err
	}
	defer sess.gate.Unlock()
	// An uncertain session fences the replay. Attempt to resolve
	// the fenced outcome first (T10), like Inspect.
	if err := s.reconcileIfUncertain(sess); err != nil {
		return nil, err
	}
	if _, _, uncertain := sess.lifecycleState(); uncertain {
		return nil, uncertainFenceError(sess, sess.uncertainRun())
	}
	values, err := sess.def.DefaultValues()
	if err != nil {
		return nil, errCandidate(CodeExecutionFailed, "revision defaults cannot be initialized: %v", err)
	}
	initial := GameState{
		CurrentPageID: sess.def.EntryPageID,
		Values:        values,
		StateSequence: 0,
	}
	view, err := BuildPageView(sess.def, sess.revisionID, initial.CurrentPageID, initial, work.CatalogForWork(s.cfg.Catalog, sess.workID))
	if err != nil {
		return nil, err
	}
	return &StartResult{
		SessionID:         sess.id,
		DialogueSessionID: sess.dialogueSessionID,
		WorkID:            sess.workID,
		RevisionID:        sess.revisionID,
		State:             initial,
		View:              view,
	}, nil
}

// reserveCreationSlot reports whether a slot is available for a
// new creation record: room below the bound, or a dead record
// that storeCreation may evict. It evicts nothing itself, so a
// creation that fails after reserving leaves other requests'
// records untouched. The caller must hold createMu. The slot
// stays reserved until the caller stores the record: creation
// runs under createMu, so no other Start can consume it, and a
// dead record stays dead — sessions leave the maps only through
// close or expiry, never re-enter them.
func (s *Service) reserveCreationSlot() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.creationOrder) < s.cfg.MaxCreationRecords {
		return true
	}
	for _, id := range s.creationOrder {
		rec := s.creations[id]
		if _, ok := s.sessions[rec.sessionID]; ok {
			continue
		}
		if _, ok := s.fenced[rec.sessionID]; ok {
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
// never leaves a record behind. A live, fenced or uncertain
// session's record is never evicted. Eviction ends the
// deduplication promise for that request ID (D7 section 4).
func (s *Service) storeCreation(requestID, fingerprint, sessionID, dialogueID string) {
	if _, ok := s.creations[requestID]; ok {
		return
	}
	if len(s.creationOrder) >= s.cfg.MaxCreationRecords {
		s.mu.Lock()
		for i, id := range s.creationOrder {
			rec := s.creations[id]
			if _, ok := s.sessions[rec.sessionID]; ok {
				continue
			}
			if _, ok := s.fenced[rec.sessionID]; ok {
				continue
			}
			s.creationOrder = append(s.creationOrder[:i], s.creationOrder[i+1:]...)
			delete(s.creations, id)
			break
		}
		s.mu.Unlock()
	}
	s.creations[requestID] = &creationRecord{fingerprint: fingerprint, sessionID: sessionID, dialogueID: dialogueID}
	s.creationOrder = append(s.creationOrder, requestID)
}

// maxSessionIDAttempts bounds ID regeneration on collision. A
// collision after this many attempts is an execution failure,
// never a silent reuse.
const maxSessionIDAttempts = 8

// allocateSessionIDsLocked allocates a fresh play ID and dialogue
// ID that are non-empty, distinct and unused. The caller must hold
// the service mutex and createMu (creation records are read too).
// Each candidate is checked against every retained session's play
// ID and dialogue identity in both registry maps, and against the
// play and dialogue IDs held in retained creation records, so no
// identity is ever reused while any record retains it — including
// cross-kind collisions, where a new play ID equals an existing
// dialogue ID or vice versa.
func (s *Service) allocateSessionIDsLocked() (playID, dialogueID string, err error) {
	for i := 0; i < maxSessionIDAttempts; i++ {
		play, err := s.cfg.NewSessionID()
		if err != nil {
			return "", "", errCandidate(CodeExecutionFailed, "session ID cannot be allocated: %v", err)
		}
		dlg, err := s.cfg.NewSessionID()
		if err != nil {
			return "", "", errCandidate(CodeExecutionFailed, "session ID cannot be allocated: %v", err)
		}
		if play == "" || dlg == "" || play == dlg {
			continue
		}
		if s.sessionIDInUseLocked(play) || s.sessionIDInUseLocked(dlg) {
			continue
		}
		return play, dlg, nil
	}
	return "", "", errCandidate(CodeExecutionFailed, "session ID cannot be allocated without collision")
}

// sessionIDInUseLocked reports whether id is already in use as a
// play or dialogue identity: a key or dialogue identity of any
// retained session in either registry map, or a play or dialogue
// ID held in any retained creation record. The caller must hold
// the service mutex and createMu.
func (s *Service) sessionIDInUseLocked(id string) bool {
	if _, ok := s.sessions[id]; ok {
		return true
	}
	if _, ok := s.fenced[id]; ok {
		return true
	}
	for _, sess := range s.sessions {
		if sess.dialogueSessionID == id {
			return true
		}
	}
	for _, sess := range s.fenced {
		if sess.dialogueSessionID == id {
			return true
		}
	}
	for _, rec := range s.creations {
		if rec.sessionID == id || rec.dialogueID == id {
			return true
		}
	}
	return false
}

// SessionSnapshot is a coherent committed snapshot of one session
// for read-only inspection. Busy reports that an operation is in
// flight; the snapshot itself is still the committed state.
type SessionSnapshot struct {
	SessionID         string    `json:"sessionId"`
	WorkID            string    `json:"workId"`
	RevisionID        string    `json:"revisionId"`
	DialogueSessionID string    `json:"dialogueSessionId"`
	State             GameState `json:"state"`
	View              *PageView `json:"view"`
	Busy              bool      `json:"busy"`
	ActionCount       int       `json:"actionCount"`
	TurnCount         int       `json:"turnCount"`
	EventCount        int       `json:"eventCount"`
}

// Inspect returns a coherent committed snapshot of one session. A
// competing operation is reported as busy rather than blocking;
// the snapshot is still returned. Inspect does not reset idleness.
// A closing, fenced, closed or uncertain session never returns an
// active view: closing/fenced report session_closed, a removed one
// session_not_found, an uncertain one outcome_unavailable.
func (s *Service) Inspect(ctx context.Context, sessionID string) (*SessionSnapshot, error) {
	if sessionID == "" {
		return nil, errRequest(CodeInvalidInput, "sessionId is required")
	}
	sess, status := s.lookup(sessionID)
	switch status {
	case lookupNotFound:
		return nil, errRequest(CodeSessionNotFound, "session %q does not exist", sessionID)
	case lookupFenced:
		return nil, errRequest(CodeSessionClosed, "session %q is closed for cleanup", sessionID)
	}
	if !sess.gate.TryLock() {
		// Busy: distinguish a cleanup in flight (or a fenced,
		// closed or uncertain session) from a plain in-flight
		// operation, using the lifecycle flags under the session
		// mutex. Only a live session with an operation in flight
		// returns a busy view.
		closed, fenced, uncertain := sess.lifecycleState()
		if closed {
			return nil, errRequest(CodeSessionNotFound, "session %q does not exist", sessionID)
		}
		if fenced || sess.isClosing() {
			return nil, errRequest(CodeSessionClosed, "session %q is closed for cleanup", sessionID)
		}
		if uncertain {
			return nil, uncertainFenceError(sess, sess.uncertainRun())
		}
		return s.snapshot(sess, true)
	}
	// expireIfIdle returns nil with the gate held, or an error
	// with the gate released (cleanup ran or the session was
	// already closed/fenced).
	if err := s.expireIfIdle(ctx, sess); err != nil {
		return nil, err
	}
	defer sess.gate.Unlock()
	// An uncertain session fences new operations. Attempt to
	// resolve the fenced outcome first (T10), like SendMessage.
	if err := s.reconcileIfUncertain(sess); err != nil {
		return nil, err
	}
	if _, _, uncertain := sess.lifecycleState(); uncertain {
		return nil, uncertainFenceError(sess, sess.uncertainRun())
	}
	return s.snapshot(sess, false)
}

// snapshot builds a coherent snapshot of a session. The caller must
// hold the session gate or know no operation is in flight; the
// snapshot is taken under the session mutex either way. busy is
// reported as given by the caller.
func (s *Service) snapshot(sess *Session, busy bool) (*SessionSnapshot, error) {
	sess.mu.Lock()
	state := sess.snapshotState()
	actionCount := sess.actionCount
	turnCount := sess.turnCount
	eventCount := len(sess.events)
	sess.mu.Unlock()
	view, err := BuildPageView(sess.def, sess.revisionID, state.CurrentPageID, state, work.CatalogForWork(s.cfg.Catalog, sess.workID))
	if err != nil {
		return nil, err
	}
	return &SessionSnapshot{
		SessionID:         sess.id,
		WorkID:            sess.workID,
		RevisionID:        sess.revisionID,
		DialogueSessionID: sess.dialogueSessionID,
		State:             state,
		View:              view,
		Busy:              busy,
		ActionCount:       actionCount,
		TurnCount:         turnCount,
		EventCount:        eventCount,
	}, nil
}

// Close ends one session explicitly. A close while an operation is
// active returns busy without changing admission, so the caller can
// retry. On cleanup failure admission stays fenced, the cleanup
// record is retained and only a close retry is admitted. A
// successful close removes the session; later operations report
// session_not_found, never resurrecting it. A session with an
// unreconciled dialogue outcome is reconciled first (T10); a
// still-active or unverifiable Run returns outcome_unavailable
// and cleanup waits.
func (s *Service) Close(ctx context.Context, sessionID string) error {
	if sessionID == "" {
		return errRequest(CodeInvalidInput, "sessionId is required")
	}
	sess, status := s.lookup(sessionID)
	if status == lookupNotFound {
		return errRequest(CodeSessionNotFound, "session %q does not exist", sessionID)
	}
	if !sess.gate.TryLock() {
		return errOperation(CodeBusy, "session %q has an operation in flight", sessionID)
	}
	// Recheck the lifecycle flags: a concurrent close may have
	// removed or fenced the session between lookup and gate
	// acquisition. Never clean a successfully removed session
	// twice, and never clean an uncertain session whose Run is
	// still active.
	closed, _, uncertain := sess.lifecycleState()
	if closed {
		sess.gate.Unlock()
		return errRequest(CodeSessionNotFound, "session %q does not exist", sessionID)
	}
	if uncertain {
		if err := s.reconcileIfUncertain(sess); err != nil {
			sess.gate.Unlock()
			return err
		}
	}
	return s.closeLocked(ctx, sess)
}

// closeLocked runs the full cleanup for a session whose gate is
// held by the caller. It runs the fence and dialogue release under
// the gate, releases the gate, then updates the registry maps. The
// caller must not hold the gate after this returns.
func (s *Service) closeLocked(ctx context.Context, sess *Session) error {
	err := s.cleanupSession(ctx, sess)
	sess.gate.Unlock()
	s.finishCleanup(sess, err != nil)
	return err
}

// cleanupSession runs the session cleanup fence and dialogue
// release: it fences admission, releases the dialogue identity,
// and records the outcome in the session flags. The caller must
// hold the session gate. It never touches the registry maps: the
// caller runs finishCleanup after releasing the gate. On failure
// admission stays fenced and the cleanup record is retained for
// retry; on success the session is flagged closed and never
// resurrected.
func (s *Service) cleanupSession(ctx context.Context, sess *Session) error {
	sess.mu.Lock()
	sess.closing = true
	dialogueID := sess.dialogueSessionID
	sess.mu.Unlock()
	if s.cfg.Dialogue != nil {
		if err := s.cfg.Dialogue.CloseSession(ctx, dialogueID); err != nil {
			sess.mu.Lock()
			sess.cleanupFailed = true
			sess.mu.Unlock()
			return errCandidate(CodeCleanupFailed, "session %q cleanup failed: %v", sess.id, err)
		}
	}
	sess.mu.Lock()
	sess.closed = true
	sess.cleanupFailed = false
	sess.mu.Unlock()
	return nil
}

// finishCleanup updates the registry maps after a cleanup. It runs
// without the session gate: the session flags already record the
// outcome, so a concurrent operation that acquires the gate first
// sees the flags and refuses. A failed cleanup moves the session
// to fenced only if it is still listed; a concurrent successful
// retry may already have removed it, and must not be re-fenced.
// A successful cleanup releases the shared retained-session slot
// (T10); a fenced session keeps its slot until it is removed.
func (s *Service) finishCleanup(sess *Session, failed bool) {
	s.mu.Lock()
	if failed {
		if _, ok := s.sessions[sess.id]; ok {
			delete(s.sessions, sess.id)
			s.fenced[sess.id] = sess
		}
	} else {
		delete(s.sessions, sess.id)
		delete(s.fenced, sess.id)
	}
	s.mu.Unlock()
	if !failed && s.cfg.Admission != nil {
		s.cfg.Admission.ReleaseSession(sess.dialogueSessionID)
	}
}

// ExpireIdle reclaims idle sessions past the idle deadline and
// retries fenced cleanups. It never expires an active operation:
// a session with an operation in flight is skipped. Uncertain
// sessions are reconciled first (T10): a terminal Run clears the
// fence and the session becomes expirable, while a still-active or
// unverifiable Run keeps the fence and the session is skipped. It
// returns the IDs whose cleanup failed; those sessions stay fenced.
func (s *Service) ExpireIdle(ctx context.Context) []string {
	now := s.cfg.Clock()
	s.mu.Lock()
	candidates := make([]*Session, 0, len(s.sessions)+len(s.fenced))
	for _, sess := range s.sessions {
		candidates = append(candidates, sess)
	}
	for _, sess := range s.fenced {
		candidates = append(candidates, sess)
	}
	s.mu.Unlock()
	var failed []string
	for _, sess := range candidates {
		if !sess.gate.TryLock() {
			continue
		}
		// expireOne always releases the gate before returning.
		failed = s.expireOne(ctx, sess, now, failed)
	}
	return failed
}

// expireOne handles one ExpireIdle candidate. The gate is held on
// entry and released on every path. A removed session is skipped
// (its cleanup already ran); a fenced session gets its cleanup
// retried; an idle live session is reclaimed. A cleanup failure is
// reported in the failed list.
func (s *Service) expireOne(ctx context.Context, sess *Session, now time.Time, failed []string) []string {
	closed, fenced, uncertain := sess.lifecycleState()
	if closed {
		sess.gate.Unlock()
		return failed
	}
	if uncertain {
		// Attempt T10 reconciliation first: a terminal Run
		// clears the fence and the session becomes expirable.
		// A still-active or unverifiable Run keeps the fence
		// and the session is skipped.
		if err := s.reconcileIfUncertain(sess); err != nil {
			sess.gate.Unlock()
			return failed
		}
	}
	sess.mu.Lock()
	idle := now.Sub(sess.lastActivity) > s.cfg.IdleTimeout
	sess.mu.Unlock()
	if !fenced && !idle {
		sess.gate.Unlock()
		return failed
	}
	if err := s.closeLocked(ctx, sess); err != nil {
		return append(failed, sess.id)
	}
	return failed
}

// lookupStatus is the outcome of a registry lookup.
type lookupStatus int

const (
	lookupOK lookupStatus = iota
	lookupNotFound
	lookupFenced
)

// lookup finds a session by ID without taking its gate. A session
// whose cleanup failed is reported as fenced; its operations return
// session_closed and only a close retry is admitted. The returned
// pointer may be stale: a concurrent close can remove the session
// after lookup returns, so callers must recheck the lifecycle
// flags after acquiring the gate.
func (s *Service) lookup(sessionID string) (*Session, lookupStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.fenced[sessionID]; ok {
		return sess, lookupFenced
	}
	if sess, ok := s.sessions[sessionID]; ok {
		return sess, lookupOK
	}
	return nil, lookupNotFound
}

// expireIfIdle reclaims a session that is past its idle deadline.
// The caller must hold the session gate.
//
// It returns nil with the gate still held when the session is live
// and not idle. On every error path the gate is released before
// returning: a stale pointer reports session_not_found instead of
// being expired, a fenced session reports session_closed, and an
// idle session runs the full cleanup and reports session_expired
// on success or cleanup_failed on failure (the session stays
// fenced, retryable via Close). An uncertain session is never
// expired: it returns nil and the caller fences it via the
// lifecycle check.
func (s *Service) expireIfIdle(ctx context.Context, sess *Session) error {
	closed, fenced, uncertain := sess.lifecycleState()
	if closed {
		sess.gate.Unlock()
		return errRequest(CodeSessionNotFound, "session %q does not exist", sess.id)
	}
	if fenced || sess.isClosing() {
		sess.gate.Unlock()
		return errRequest(CodeSessionClosed, "session %q is closed for cleanup", sess.id)
	}
	if uncertain {
		return nil
	}
	sess.mu.Lock()
	idle := s.cfg.Clock().Sub(sess.lastActivity) > s.cfg.IdleTimeout
	sess.mu.Unlock()
	if !idle {
		return nil
	}
	if err := s.closeLocked(ctx, sess); err != nil {
		return err
	}
	return errRequest(CodeSessionExpired, "session %q expired", sess.id)
}
