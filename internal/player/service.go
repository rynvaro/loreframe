package player

import (
	"context"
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
// Lock discipline: the service mutex protects the registry maps
// only; a session gate serializes that session's operations; a
// session mutex protects that session's mutable fields and is only
// held for short critical sections, never across model I/O. Lock
// order is always service mutex, then session gate, then session
// mutex; a session mutex is never held while taking the service
// mutex.
type Service struct {
	mu       sync.Mutex
	cfg      Config
	reader   RevisionReader
	sessions map[string]*Session
	fenced   map[string]*Session // cleanup-failed sessions, admission fenced
}

// NewService builds a player Service over a revision reader. The
// reader must not be nil.
func NewService(reader RevisionReader, cfg Config) (*Service, error) {
	if reader == nil {
		return nil, errCandidate(CodeExecutionFailed, "revision reader is required")
	}
	return &Service{
		cfg:      cfg.applyDefaults(),
		reader:   reader,
		sessions: make(map[string]*Session),
		fenced:   make(map[string]*Session),
	}, nil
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

// Start loads an exact work/revision pair, verifies the definition,
// pins it and publishes a new session. The latest work head never
// changes an active session; a new revision or restart creates a
// new session with fresh defaults. The session is published only
// after initialization succeeds.
func (s *Service) Start(ctx context.Context, workID, revisionID string) (*StartResult, error) {
	if workID == "" || revisionID == "" {
		return nil, errRequest(CodeInvalidInput, "workId and revisionId are required")
	}
	rev, err := s.reader.ReadRevision(ctx, workID, revisionID)
	if err != nil {
		if errors.Is(err, ErrRevisionNotFound) {
			return nil, errRequest(CodeRevisionNotFound, "revision %q of work %q does not exist", revisionID, workID)
		}
		return nil, errCandidate(CodeExecutionFailed, "revision %q of work %q cannot be read: %v", revisionID, workID, err)
	}
	if rev == nil || rev.Definition == nil {
		return nil, errCandidate(CodeExecutionFailed, "revision %q of work %q has no definition", revisionID, workID)
	}
	if err := work.Validate(rev.Definition, s.cfg.Catalog); err != nil {
		return nil, err
	}
	values, err := rev.Definition.DefaultValues()
	if err != nil {
		return nil, errCandidate(CodeExecutionFailed, "revision %q defaults cannot be initialized: %v", revisionID, err)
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
	view, err := BuildPageView(rev.Definition, revisionID, initial.CurrentPageID, initial, s.cfg.Catalog)
	if err != nil {
		return nil, err
	}
	now := s.cfg.Clock()
	sess := &Session{
		id:                s.cfg.NewSessionID(),
		workID:            workID,
		revisionID:        revisionID,
		def:               rev.Definition,
		dialogueSessionID: s.cfg.NewSessionID(),
		state: sessionState{
			currentPageID: initial.CurrentPageID,
			values:        copyValues(initial.Values),
			sequence:      0,
		},
		records:      make(map[string]*requestRecord),
		lastActivity: now,
	}
	s.mu.Lock()
	if len(s.sessions)+len(s.fenced) >= s.cfg.MaxSessions {
		s.mu.Unlock()
		return nil, errRequest(CodeCapacityExceeded, "session capacity %d reached", s.cfg.MaxSessions)
	}
	s.sessions[sess.id] = sess
	s.mu.Unlock()

	return &StartResult{
		SessionID:         sess.id,
		DialogueSessionID: sess.dialogueSessionID,
		WorkID:            workID,
		RevisionID:        revisionID,
		State:             initial,
		View:              view,
	}, nil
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
	// Idle expiry is checked under the gate: an expired session is
	// reclaimed and reported as expired when distinguishable.
	if !sess.gate.TryLock() {
		return s.snapshot(sess, true)
	}
	defer sess.gate.Unlock()
	if err := s.expireIfIdle(ctx, sess); err != nil {
		return nil, err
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
	view, err := BuildPageView(sess.def, sess.revisionID, state.CurrentPageID, state, s.cfg.Catalog)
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
// session_not_found, never resurrecting it.
func (s *Service) Close(ctx context.Context, sessionID string) error {
	if sessionID == "" {
		return errRequest(CodeInvalidInput, "sessionId is required")
	}
	sess, status := s.lookup(sessionID)
	switch status {
	case lookupNotFound:
		return errRequest(CodeSessionNotFound, "session %q does not exist", sessionID)
	case lookupFenced:
		// Retry the fenced cleanup.
		if !sess.gate.TryLock() {
			return errOperation(CodeBusy, "session %q has an operation in flight", sessionID)
		}
		defer sess.gate.Unlock()
		return s.cleanupSession(ctx, sess, true)
	}
	if !sess.gate.TryLock() {
		return errOperation(CodeBusy, "session %q has an operation in flight", sessionID)
	}
	defer sess.gate.Unlock()
	return s.cleanupSession(ctx, sess, false)
}

// cleanupSession runs the session cleanup: fence admission, release
// the dialogue identity, then remove the session on success or
// fence it on failure. The caller must hold the session gate.
// fenced reports whether the session is already in the fenced map.
func (s *Service) cleanupSession(ctx context.Context, sess *Session, fenced bool) error {
	sess.mu.Lock()
	sess.closing = true
	dialogueID := sess.dialogueSessionID
	sess.mu.Unlock()
	if s.cfg.Dialogue != nil {
		if err := s.cfg.Dialogue.CloseSession(ctx, dialogueID); err != nil {
			s.mu.Lock()
			delete(s.sessions, sess.id)
			s.fenced[sess.id] = sess
			s.mu.Unlock()
			sess.mu.Lock()
			sess.closing = false
			sess.cleanupFailed = true
			sess.mu.Unlock()
			return errCandidate(CodeCleanupFailed, "session %q cleanup failed: %v", sess.id, err)
		}
	}
	s.mu.Lock()
	delete(s.sessions, sess.id)
	delete(s.fenced, sess.id)
	s.mu.Unlock()
	return nil
}

// ExpireIdle reclaims idle sessions past the idle deadline and
// retries fenced cleanups. It never expires an active operation:
// a session with an operation in flight is skipped. It returns the
// IDs whose cleanup failed; those sessions stay fenced.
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
		failed = s.expireOne(ctx, sess, now, failed)
		sess.gate.Unlock()
	}
	return failed
}

// expireOne handles one ExpireIdle candidate under its gate. A
// fenced session gets its cleanup retried; an active session past
// its idle deadline is reclaimed. It returns the failed list,
// extended when this session's cleanup failed.
func (s *Service) expireOne(ctx context.Context, sess *Session, now time.Time, failed []string) []string {
	sess.mu.Lock()
	fenced := sess.cleanupFailed
	idle := now.Sub(sess.lastActivity) > s.cfg.IdleTimeout
	sess.mu.Unlock()
	if fenced {
		if err := s.cleanupSession(ctx, sess, true); err != nil {
			return append(failed, sess.id)
		}
		return failed
	}
	if !idle {
		return failed
	}
	if err := s.cleanupSession(ctx, sess, false); err != nil {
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
// session_closed and only a close retry is admitted.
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
// The caller must hold the session gate, so no operation is active
// and the session cannot be expired mid-operation. A reclaimed
// session is reported as expired when distinguishable. When cleanup
// fails the session is fenced instead and the expiry is still
// reported; the cleanup is retried by ExpireIdle or Close.
func (s *Service) expireIfIdle(ctx context.Context, sess *Session) error {
	sess.mu.Lock()
	idle := s.cfg.Clock().Sub(sess.lastActivity) > s.cfg.IdleTimeout
	sess.mu.Unlock()
	if !idle {
		return nil
	}
	// The outcome is expiry either way: cleanup success removes
	// the session, cleanup failure fences it for retry.
	_ = s.cleanupSession(ctx, sess, false)
	return errRequest(CodeSessionExpired, "session %q expired", sess.id)
}
