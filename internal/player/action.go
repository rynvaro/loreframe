package player

import (
	"context"
	"encoding/json"

	"github.com/rynvaro/loreframe/internal/work"
)

// ActivateRequest is one element activation. The client supplies
// pageId, elementId, expectedStateSequence and requestId only: it
// never chooses the action binding or the effects. The server
// resolves both from the pinned definition.
type ActivateRequest struct {
	PageID                string
	ElementID             string
	ExpectedStateSequence int64
	RequestID             string
}

// ActionResult is the committed outcome of one action: the event,
// the committed sequence and the authoritative PageView from the
// committed snapshot. Replayed is true when the result is a replay
// of a recorded outcome rather than a fresh execution.
type ActionResult struct {
	PlaySessionID string       `json:"playSessionId"`
	RequestID     string       `json:"requestId"`
	Sequence      int64        `json:"sequence"`
	Event         *ActionEvent `json:"event"`
	View          *PageView    `json:"view"`
	Replayed      bool         `json:"replayed"`
}

// clone returns an owned copy of the result.
func (r *ActionResult) clone() *ActionResult {
	if r == nil {
		return nil
	}
	out := *r
	out.Event = r.Event.clone()
	out.View = r.View.clone()
	return &out
}

// Activate executes one element activation. Order (D4 section 3):
// resolve the session and acquire its exclusive gate; check the
// session-scoped request record before any mutable precondition
// (an identical completed request replays its recorded outcome, a
// reused ID with different kind or payload conflicts); validate
// expectedStateSequence, current page, element existence and
// interactive kind, visibility, action reference and action
// condition against the pinned definition and authoritative state;
// stage effects on a copied state in authored order; on any failure
// discard all staged state with no sequence increment and no event;
// on success atomically publish the new state, exactly one
// ActionEvent and the committed request record under the session
// lock and increment stateSequence exactly once. The returned
// result and PageView come from the committed snapshot.
//
// A failure of an admitted operation is a confirmed failure: it is
// retained in the request record, so an identical retry replays the
// same failure and an intentional retry uses a new ID. A
// non-admitted busy or capacity response creates no record and may
// be retried with the same ID.
func (s *Service) Activate(ctx context.Context, sessionID string, req ActivateRequest) (*ActionResult, error) {
	if err := validateActivateRequest(req); err != nil {
		return nil, err
	}
	sess, status := s.lookup(sessionID)
	switch status {
	case lookupNotFound:
		return nil, errRequest(CodeSessionNotFound, "session %q does not exist", sessionID)
	case lookupFenced:
		return nil, errRequest(CodeSessionClosed, "session %q is closed for cleanup", sessionID)
	}
	if !sess.gate.TryLock() {
		return nil, errOperation(CodeBusy, "session %q has an operation in flight", sessionID)
	}
	defer sess.gate.Unlock()
	if err := s.expireIfIdle(ctx, sess); err != nil {
		return nil, err
	}
	now := s.cfg.Clock()
	payload := actionPayload(req)

	sess.mu.Lock()
	if sess.closing || sess.cleanupFailed {
		sess.mu.Unlock()
		return nil, errRequest(CodeSessionClosed, "session %q is closed for cleanup", sessionID)
	}
	// The request record check precedes all mutable preconditions.
	if rec, ok := sess.records[req.RequestID]; ok {
		if !rec.done {
			sess.mu.Unlock()
			return nil, errOperation(CodeBusy, "request %q is already in flight", req.RequestID)
		}
		if rec.kind != requestKindAction || rec.payload != payload {
			sess.mu.Unlock()
			return nil, errOperation(CodeIdempotencyConflict, "requestId %q was used with a different operation", req.RequestID)
		}
		if rec.err != nil {
			err := *rec.err
			sess.mu.Unlock()
			return nil, &err
		}
		event := rec.event.clone()
		snapshot := GameState{CurrentPageID: rec.snapshot.CurrentPageID, Values: copyValues(rec.snapshot.Values), StateSequence: rec.snapshot.StateSequence}
		sess.mu.Unlock()
		return s.replayAction(sess, req.RequestID, event, snapshot)
	}
	if len(sess.records) >= s.cfg.MaxRequestRecords {
		sess.mu.Unlock()
		return nil, errOperation(CodeCapacityExceeded, "request record capacity %d reached", s.cfg.MaxRequestRecords)
	}
	sess.records[req.RequestID] = &requestRecord{kind: requestKindAction, payload: payload}
	sess.touch(now)
	before := sess.snapshotState()
	sess.mu.Unlock()

	// Validate and stage on copies. The gate is held, so the
	// committed state cannot change under us; the session mutex
	// is not held during this work.
	result, err := s.executeAction(sess, before, req)
	if err != nil {
		s.recordFailure(sess, req.RequestID, err)
		return nil, err
	}
	return result, nil
}

// validateActivateRequest checks the request fields before any
// session work. The message never echoes untrusted values.
func validateActivateRequest(req ActivateRequest) error {
	if req.RequestID == "" {
		return errRequest(CodeInvalidInput, "requestId is required")
	}
	if req.PageID == "" || req.ElementID == "" {
		return errRequest(CodeInvalidInput, "pageId and elementId are required")
	}
	if req.ExpectedStateSequence < 0 {
		return errRequest(CodeInvalidInput, "expectedStateSequence must not be negative")
	}
	return nil
}

// actionPayload is the normalized request payload used for replay
// identity: page, element and expected sequence.
func actionPayload(req ActivateRequest) string {
	data, _ := json.Marshal([3]any{req.PageID, req.ElementID, req.ExpectedStateSequence})
	return string(data)
}

// recordFailure retains the terminal outcome of a confirmed
// failure. The caller must not hold the session mutex.
func (s *Service) recordFailure(sess *Session, requestID string, err error) {
	re, ok := err.(*RuntimeError)
	if !ok {
		re = errCandidate(CodeExecutionFailed, "%v", err)
	}
	sess.mu.Lock()
	if rec, ok := sess.records[requestID]; ok {
		rec.done = true
		rec.err = &RuntimeError{Code: re.Code, Phase: re.Phase, Message: re.Message}
		sess.recordBytes += rec.recordBytes()
	}
	sess.touch(s.cfg.Clock())
	sess.mu.Unlock()
}

// executeAction validates preconditions, stages effects and
// commits one action. It runs under the session gate but without
// the session mutex; the committed state is read from the before
// snapshot and published wholesale under the mutex.
func (s *Service) executeAction(sess *Session, before GameState, req ActivateRequest) (*ActionResult, error) {
	def := sess.def
	if req.ExpectedStateSequence != before.StateSequence {
		return nil, errOperation(CodeStaleState, "expected state sequence %d, current is %d", req.ExpectedStateSequence, before.StateSequence)
	}
	if req.PageID != before.CurrentPageID {
		return nil, errOperation(CodeInvalidElement, "page %q is not the current page", req.PageID)
	}
	page, ok := def.Pages[req.PageID]
	if !ok {
		return nil, errOperation(CodeInvalidElement, "page %q does not exist", req.PageID)
	}
	var element *work.Element
	for i := range page.Elements {
		if page.Elements[i].ID == req.ElementID {
			element = &page.Elements[i]
			break
		}
	}
	if element == nil {
		return nil, errOperation(CodeInvalidElement, "element %q does not exist on page %q", req.ElementID, req.PageID)
	}
	if !isInteractive(element.Kind) {
		return nil, errOperation(CodeInvalidElement, "element %q is not interactive", req.ElementID)
	}
	visible, err := elementVisible(def, element, before.Values)
	if err != nil {
		return nil, err
	}
	if !visible {
		return nil, errOperation(CodeActionNotAllowed, "element %q is not visible", req.ElementID)
	}
	action, ok := def.Actions[element.ActionID]
	if !ok {
		return nil, errOperation(CodeInvalidAction, "action %q does not exist", element.ActionID)
	}
	enabled, err := work.Evaluate(action.When, def.Variables, before.Values)
	if err != nil {
		return nil, errCandidate(CodeExecutionFailed, "action %q condition cannot be evaluated: %v", element.ActionID, err)
	}
	if !enabled {
		return nil, errOperation(CodeActionNotAllowed, "action %q is not allowed in the current state", element.ActionID)
	}

	// Resource limits precede staging: a session that already
	// holds the maximum successful actions cannot commit another.
	sess.mu.Lock()
	actionCount := sess.actionCount
	eventCount := len(sess.events)
	retainedEventBytes := sess.eventBytes
	sess.mu.Unlock()
	if actionCount >= s.cfg.MaxActionsPerSession {
		return nil, errOperation(CodeCapacityExceeded, "action capacity %d reached", s.cfg.MaxActionsPerSession)
	}
	if eventCount >= s.cfg.MaxEventsPerSession {
		return nil, errOperation(CodeCapacityExceeded, "event capacity %d reached", s.cfg.MaxEventsPerSession)
	}

	staged := &stagedState{
		currentPageID: before.CurrentPageID,
		values:        copyValues(before.Values),
	}
	if err := applyEffects(def, staged, action.Effects); err != nil {
		return nil, err
	}
	sequence := before.StateSequence + 1
	event := buildEvent(sess.id, sequence, req.PageID, req.ElementID, element.ActionID, req.RequestID, before.CurrentPageID, staged, before.Values)
	if retainedEventBytes+eventBytes(event) > s.cfg.MaxSessionEventBytes {
		return nil, errOperation(CodeCapacityExceeded, "event byte capacity %d reached", s.cfg.MaxSessionEventBytes)
	}
	committed := GameState{
		CurrentPageID: staged.currentPageID,
		Values:        copyValues(staged.values),
		StateSequence: sequence,
	}
	if data, err := json.Marshal(committed.Values); err == nil {
		sess.mu.Lock()
		recordBytes := sess.recordBytes
		sess.mu.Unlock()
		if recordBytes+eventBytes(event)+len(data) > s.cfg.MaxSessionRecordBytes {
			return nil, errOperation(CodeCapacityExceeded, "request record byte capacity %d reached", s.cfg.MaxSessionRecordBytes)
		}
	}

	// Project the committed snapshot before publishing it: a
	// snapshot that cannot be projected is a failed action, not a
	// committed action without a view. The view is derived from
	// exactly the snapshot the commit will publish.
	view, err := BuildPageView(def, sess.revisionID, committed.CurrentPageID, committed, s.cfg.Catalog)
	if err != nil {
		return nil, err
	}

	// Commit atomically under the session lock: new state, one
	// event, the committed request record, exactly one sequence
	// increment.
	sess.mu.Lock()
	sess.state = sessionState{currentPageID: committed.CurrentPageID, values: copyValues(committed.Values), sequence: committed.StateSequence}
	sess.events = append(sess.events, event.clone())
	sess.eventBytes += eventBytes(event)
	sess.actionCount++
	if rec, ok := sess.records[req.RequestID]; ok {
		rec.done = true
		rec.event = event.clone()
		rec.snapshot = committed
		sess.recordBytes += rec.recordBytes()
	}
	sess.touch(s.cfg.Clock())
	sess.mu.Unlock()

	return &ActionResult{
		PlaySessionID: sess.id,
		RequestID:     req.RequestID,
		Sequence:      committed.StateSequence,
		Event:         event.clone(),
		View:          view,
	}, nil
}

// replayAction rebuilds a recorded successful action result from
// its retained snapshot. The PageView is rebuilt from the snapshot,
// so the replayed view is the view of the committed state, not of
// the current state.
func (s *Service) replayAction(sess *Session, requestID string, event *ActionEvent, snapshot GameState) (*ActionResult, error) {
	view, err := BuildPageView(sess.def, sess.revisionID, snapshot.CurrentPageID, snapshot, s.cfg.Catalog)
	if err != nil {
		return nil, errCandidate(CodeOutcomeUnavailable, "recorded action cannot be projected: %v", err)
	}
	return &ActionResult{
		PlaySessionID: sess.id,
		RequestID:     requestID,
		Sequence:      snapshot.StateSequence,
		Event:         event,
		View:          view,
		Replayed:      true,
	}, nil
}
