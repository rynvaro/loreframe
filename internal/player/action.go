package player

import (
	"context"
	"encoding/json"
	"unicode/utf8"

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
	// expireIfIdle returns nil with the gate held, or an error
	// with the gate released.
	if err := s.expireIfIdle(ctx, sess); err != nil {
		return nil, err
	}
	defer sess.gate.Unlock()
	now := s.cfg.Clock()
	payload := actionPayload(req)
	// A recorded outcome for this request ID replays (or
	// conflicts) before the unresolved fence: an unrelated
	// already-recorded outcome is not blocked by another
	// request's unresolved Run. An uncertain record is left for
	// the reconciliation below.
	if res, err, handled := s.lookupActionRecord(sess, req, payload); handled {
		return res, err
	}
	// An uncertain session fences new operations. Attempt to
	// resolve the fenced outcome first (T10), like SendMessage.
	if err := s.reconcileIfUncertain(sess); err != nil {
		return nil, err
	}

	// The reconciliation above may have resolved the fenced
	// record: look it up again before admitting a new action.
	if res, err, handled := s.lookupActionRecord(sess, req, payload); handled {
		return res, err
	}
	sess.mu.Lock()
	// An uncertain session is fenced against new operations, but
	// the record lookup above still replays recorded outcomes.
	if sess.uncertain {
		runID := sess.uncertainRunID
		sess.mu.Unlock()
		return nil, uncertainFenceError(sess, runID)
	}
	if len(sess.records) >= s.cfg.MaxRequestRecords {
		sess.mu.Unlock()
		return nil, errOperation(CodeCapacityExceeded, "request record capacity %d reached", s.cfg.MaxRequestRecords)
	}
	// Reserve capacity for a safe terminal outcome before
	// admission: if even a minimal recorded failure does not fit,
	// reject without creating a record. The rejection is
	// non-admitted and retryable with the same ID.
	if sess.recordBytes+minimalOutcomeBytes(requestKindAction, req.RequestID, payload) > s.cfg.MaxSessionRecordBytes {
		sess.mu.Unlock()
		return nil, errOperation(CodeCapacityExceeded, "request record byte capacity %d reached", s.cfg.MaxSessionRecordBytes)
	}
	sess.records[req.RequestID] = &requestRecord{kind: requestKindAction, requestID: req.RequestID, payload: payload}
	sess.touch(now)
	before := sess.snapshotState()
	sess.mu.Unlock()

	// Validate and stage on copies. The gate is held, so the
	// committed state cannot change under us; the session mutex
	// is not held during this work.
	result, err := s.executeAction(sess, before, req)
	if err != nil {
		return nil, s.recordFailure(sess, req.RequestID, err)
	}
	return result, nil
}

// validateActivateRequest checks the request fields before any
// session work. Request and target IDs are bounded: they are
// retained in request records, so an unbounded ID would defeat
// the retained record byte budget. The message never echoes
// untrusted values.
func validateActivateRequest(req ActivateRequest) error {
	if req.RequestID == "" {
		return errRequest(CodeInvalidInput, "requestId is required")
	}
	if len(req.RequestID) > MaxRequestIDLength {
		return errRequest(CodeInvalidInput, "requestId is over the %d byte limit", MaxRequestIDLength)
	}
	if req.PageID == "" || req.ElementID == "" {
		return errRequest(CodeInvalidInput, "pageId and elementId are required")
	}
	if len(req.PageID) > MaxTargetIDLength || len(req.ElementID) > MaxTargetIDLength {
		return errRequest(CodeInvalidInput, "pageId and elementId are over the %d byte limit", MaxTargetIDLength)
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

// finalizeFailure stores the terminal failure outcome of an
// admitted request and returns the bounded diagnostic that is also
// replayed: the first response and a same-ID retry return the same
// code, phase and message. The caller must not hold the session
// mutex. The retained message is bounded: it is truncated to fit
// the remaining record byte budget (the admission reservation
// guarantees a minimal failure fits), so a recorded failure can
// never push the session over its budget. The uncertain flag is
// set before the message is fitted, so the measured size includes
// it. When uncertain is true the record is marked uncertain and
// the session is fenced until T10 reconciliation. An uncertain
// dialogue record also retains whether its Run was admitted by
// the turn itself (UncertainOwn on the error and the record): the
// first response, the replay and the fence all carry the same
// distinction.
func (s *Service) finalizeFailure(sess *Session, requestID string, re *RuntimeError, uncertain bool) *RuntimeError {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if rec, ok := sess.records[requestID]; ok {
		rec.done = true
		rec.err = &RuntimeError{Code: re.Code, Phase: re.Phase, Message: re.Message, RunID: re.RunID, SessionID: re.SessionID, UncertainOwn: re.UncertainOwn}
		rec.uncertain = uncertain
		if rec.kind == requestKindDialogue {
			// The retained error carries the Run identity with
			// it, so an uncertain or over-budget dialogue outcome
			// keeps the exact Run T10 must reconcile. The
			// admission correlation (sequence, character, page)
			// is set on the record by the dialogue caller before
			// this call. The uncertain-own flag travels with
			// the Run identity so the retained record, the
			// replay and the fence agree on whether the Run
			// belongs to this turn.
			rec.dialogueRunID = re.RunID
			rec.uncertainOwn = re.UncertainOwn
		}
		rec.err.Message = fitRetainedMessage(rec, sess.recordBytes, s.cfg.MaxSessionRecordBytes)
		sess.recordBytes += rec.recordBytes()
		if uncertain {
			sess.uncertain = true
			sess.uncertainRunID = rec.dialogueRunID
			sess.uncertainOwn = rec.uncertainOwn
			sess.uncertainRequestID = requestID
		}
		sess.touch(s.cfg.Clock())
		bounded := *rec.err
		return &bounded
	}
	sess.touch(s.cfg.Clock())
	bounded := *re
	return &bounded
}

// recordFailure retains the terminal outcome of a confirmed
// failure and returns the bounded diagnostic that is also replayed
// on a same-ID retry. The caller must not hold the session mutex.
func (s *Service) recordFailure(sess *Session, requestID string, err error) *RuntimeError {
	re, ok := err.(*RuntimeError)
	if !ok {
		re = errCandidate(CodeExecutionFailed, "%v", err)
	}
	return s.finalizeFailure(sess, requestID, re, false)
}

// fitRetainedMessage returns the longest rune-boundary prefix of
// rec.err.Message (plus a marker when truncated) such that the
// done record fits within the remaining session record byte
// budget. The message is first capped at
// MaxRecordedFailureMessageBytes. The admission reservation
// guarantees the empty message fits, so the result always fits.
func fitRetainedMessage(rec *requestRecord, usedBytes, limit int) string {
	msg := rec.err.Message
	if len(msg) > MaxRecordedFailureMessageBytes {
		msg = truncateRunes(msg, MaxRecordedFailureMessageBytes)
	}
	rec.err.Message = msg
	if usedBytes+rec.recordBytes() <= limit {
		return msg
	}
	const marker = "…(truncated)"
	// Binary search the longest fitting prefix, in runes. The
	// empty message fits by the reservation argument, so lo == 0
	// always has a fitting result.
	runes := []rune(msg)
	lo, hi := 0, len(runes)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		rec.err.Message = string(runes[:mid]) + marker
		if usedBytes+rec.recordBytes() <= limit {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	if lo == 0 {
		return ""
	}
	return string(runes[:lo]) + marker
}

// truncateRunes shortens s to at most n bytes on a rune boundary.
func truncateRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	out := s[:n]
	for len(out) > 0 {
		if utf8.ValidString(out) {
			return out
		}
		out = out[:len(out)-1]
	}
	return ""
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
	// The full success outcome must fit the retained record byte
	// budget, measured exactly like the record that will retain
	// it. A success that does not fit is a capacity failure: the
	// admitted failure record fits by the reservation at
	// admission, so the budget is never exceeded.
	prospective := &requestRecord{kind: requestKindAction, requestID: req.RequestID, payload: actionPayload(req), done: true, event: event, snapshot: committed}
	if _, err := prospective.retainedJSON(); err != nil {
		return nil, errCandidate(CodeExecutionFailed, "committed outcome cannot be serialized: %v", err)
	}
	sess.mu.Lock()
	recordBytes := sess.recordBytes
	sess.mu.Unlock()
	if recordBytes+prospective.recordBytes() > s.cfg.MaxSessionRecordBytes {
		return nil, errOperation(CodeCapacityExceeded, "request record byte capacity %d reached", s.cfg.MaxSessionRecordBytes)
	}

	// Project the committed snapshot before publishing it: a
	// snapshot that cannot be projected is a failed action, not a
	// committed action without a view. The view is derived from
	// exactly the snapshot the commit will publish.
	view, err := BuildPageView(def, sess.revisionID, committed.CurrentPageID, committed, work.CatalogForWork(s.cfg.Catalog, sess.workID))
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

// lookupActionRecord replays or conflicts a recorded action
// outcome for one request ID, before any mutable precondition.
// It returns handled=false when no record exists (the caller
// admits a new action) or when the record is uncertain: the
// fenced request's own retry must reconcile, not replay the
// uncertain error. A record still in flight reports busy; a kind
// or payload mismatch reports an idempotency conflict; a recorded
// error is returned as a copy; otherwise the recorded action
// replays with its committed snapshot. The caller must hold the
// session gate; the helper takes the session mutex itself.
func (s *Service) lookupActionRecord(sess *Session, req ActivateRequest, payload string) (*ActionResult, error, bool) {
	sess.mu.Lock()
	rec, ok := sess.records[req.RequestID]
	if !ok {
		sess.mu.Unlock()
		return nil, nil, false
	}
	if rec.uncertain {
		// The fenced request's own retry reconciles first;
		// a replay here would return the uncertain error
		// instead of the terminal outcome.
		sess.mu.Unlock()
		return nil, nil, false
	}
	if !rec.done {
		sess.mu.Unlock()
		return nil, errOperation(CodeBusy, "request %q is already in flight", req.RequestID), true
	}
	if rec.kind != requestKindAction || rec.payload != payload {
		sess.mu.Unlock()
		return nil, errOperation(CodeIdempotencyConflict, "requestId %q was used with a different operation", req.RequestID), true
	}
	if rec.err != nil {
		err := *rec.err
		sess.mu.Unlock()
		return nil, &err, true
	}
	event := rec.event.clone()
	snapshot := GameState{CurrentPageID: rec.snapshot.CurrentPageID, Values: copyValues(rec.snapshot.Values), StateSequence: rec.snapshot.StateSequence}
	sess.mu.Unlock()
	res, err := s.replayAction(sess, req.RequestID, event, snapshot)
	return res, err, true
}

// replayAction rebuilds a recorded successful action result from
// its retained snapshot. The PageView is rebuilt from the snapshot,
// so the replayed view is the view of the committed state, not of
// the current state.
func (s *Service) replayAction(sess *Session, requestID string, event *ActionEvent, snapshot GameState) (*ActionResult, error) {
	view, err := BuildPageView(sess.def, sess.revisionID, snapshot.CurrentPageID, snapshot, work.CatalogForWork(s.cfg.Catalog, sess.workID))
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
