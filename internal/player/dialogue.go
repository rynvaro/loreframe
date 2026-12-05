package player

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/rynvaro/loreframe/internal/work"
)

// TurnSnapshot is the immutable input to one admitted dialogue
// turn: the play session and revision identity, the dialogue
// character, the committed gameplay facts at admission and the raw
// player input. Values and Events are owned copies; later gameplay
// never mutates a captured snapshot. The same snapshot is used
// across model invocations for the admitted turn. No gameplay
// mutation tools are exposed through the character path.
//
// DialogueSessionID is the stable host dialogue identity: the same
// value is passed to SendTurn (via this snapshot) and to
// CloseSession, and it never changes across navigation. It is the
// play session's dialogue identity, not a model-chosen value.
type TurnSnapshot struct {
	PlaySessionID     string
	DialogueSessionID string
	WorkID            string
	RevisionID        string
	CharacterID       string
	CurrentPageID     string
	StateSequence     int64
	Values            map[string]any
	Events            []ActionEvent
	Input             string
}

// clone returns an owned copy of the snapshot.
func (s *TurnSnapshot) clone() *TurnSnapshot {
	if s == nil {
		return nil
	}
	out := *s
	out.Values = copyValues(s.Values)
	out.Events = make([]ActionEvent, len(s.Events))
	for i := range s.Events {
		out.Events[i] = *s.Events[i].clone()
	}
	return &out
}

// DialogueReply is the provider reply for one dialogue turn. It is
// display text only; it never carries gameplay mutations. RunID is
// correlation metadata, not display text: the Axiom Run that
// produced the reply, within the turn's dialogue session. It lets
// the player and later reconciliation correlate the reply with its
// committed history; replays carry the original RunID.
type DialogueReply struct {
	Text  string `json:"text"`
	RunID string `json:"runId,omitempty"`
}

// DialogueHistoryMessage is one committed dialogue message in
// publication order: a user input or a published assistant reply.
// It is the feed's view of committed dialogue; it carries no
// uncommitted or uncertain state. Role is "user" or "assistant".
type DialogueHistoryMessage struct {
	MessageID string `json:"messageId"`
	RunID     string `json:"runId,omitempty"`
	Role      string `json:"role"`
	Text      string `json:"text"`
}

// ReconciledTurn is the terminal outcome of reconciling one fenced
// uncertain dialogue turn. Exactly one of Reply and Err is set for
// an own-admitted Run that reached a terminal outcome; both are
// nil when the Run is foreign or unknown and the turn stays
// unanswered. Terminal is true only when the Run is verifiably
// terminal and the outcome is final; a still-active Run, or any
// outcome that cannot be verified, reports Terminal=false and the
// fence stays raised.
type ReconciledTurn struct {
	Terminal bool
	Reply    *DialogueReply
	Err      *RuntimeError
}

// DialogueReconciler resolves a fenced uncertain dialogue outcome
// against stored Axiom state. The implementation reads the stored
// Run and its session history; it never starts a Run. sessionID is
// the dialogue session identity (the player's dialogue ID); runID
// is the uncertain Run's identity; own is true only when the Run
// was admitted by this host's SendTurn.
type DialogueReconciler interface {
	ReconcileTurn(ctx context.Context, sessionID, runID string, own bool) (*ReconciledTurn, error)
}

// DialogueService is the narrow character dialogue port. T07 wires
// the real Axiom integration behind it; tests use a fake. SendTurn
// runs one admitted turn from an immutable snapshot and returns the
// provider reply. CloseSession releases the dialogue session
// identity after terminal outcomes are reconciled; it is the
// cleanup hook the player service invokes on close and idle
// expiration. History returns the committed dialogue history of
// one dialogue session, in publication order; it is read-only
// inspection for the T10 feed and never exposes uncommitted or
// uncertain state.
//
// Error classification is the service's contract: a confirmed
// terminal failure is a *RuntimeError with a terminal code (for
// example model_failed, context_too_large, model_timeout or
// context_build_failed); an uncertain outcome is a *RuntimeError
// with CodeOutcomeUnavailable, or a cancelled/deadline context
// (the Run may still commit). An uncertain outcome carries the
// exact Run identity in the error's RunID when a Run was admitted,
// plus whether that Run belongs to this turn (UncertainOwn): an
// own Run's reply may be published to the turn once terminal, a
// foreign Run's reply never may. An uncertain outcome with no
// RunID means its identity is unknown and is conservatively
// foreign. A cancellation known before Start is a confirmed
// failure, not an uncertain outcome: no Run was admitted and no
// fence is raised. The player records an uncertain outcome without
// re-executing it and fences the session until T10 reconciliation.
// A plain non-RuntimeError failure is a confirmed model failure.
type DialogueService interface {
	// SendTurn runs one admitted turn. ctx governs the turn
	// lifetime; the service holds the session gate until SendTurn
	// returns, so a second operation cannot start while a turn
	// is in flight.
	SendTurn(ctx context.Context, snap *TurnSnapshot) (*DialogueReply, error)
	// CloseSession releases one dialogue session identity. A
	// failure keeps admission fenced and the cleanup record
	// retained for retry.
	CloseSession(ctx context.Context, dialogueSessionID string) error
	// History returns the committed dialogue history of one
	// dialogue session, in publication order.
	History(ctx context.Context, dialogueSessionID string) ([]DialogueHistoryMessage, error)
}

// DialogueResult is the outcome of one admitted dialogue turn: the
// provider reply and the immutable snapshot it was produced from.
// Replayed is true when the result is a replay of a recorded
// outcome rather than a fresh turn. A replayed snapshot carries
// the recorded correlation (identities, character, page, sequence
// and input); the full admission-time values and events are
// preserved through the admitted call only, not retained per
// record. RunID is the Axiom Run that produced the reply, within
// the turn's dialogue session; a replay carries the original RunID.
type DialogueResult struct {
	Reply    *DialogueReply `json:"reply"`
	Snapshot *TurnSnapshot  `json:"-"`
	Replayed bool           `json:"replayed"`
	RunID    string         `json:"runId,omitempty"`
}

// clone returns an owned copy of the result.
func (r *DialogueResult) clone() *DialogueResult {
	if r == nil {
		return nil
	}
	out := *r
	if r.Reply != nil {
		reply := *r.Reply
		out.Reply = &reply
	}
	out.Snapshot = r.Snapshot.clone()
	return &out
}

// SendMessageRequest is one player message. RequestID shares the
// session-scoped request record space with actions: an identical
// retry replays the recorded reply, and a reused ID with a
// different input or expected sequence is an idempotency conflict.
// ExpectedStateSequence is required by D7 section 4: a delayed
// message from before an action must not run against newer
// gameplay facts.
type SendMessageRequest struct {
	RequestID             string
	ExpectedStateSequence int64
	Input                 string
}

// dialoguePayload is the normalized request payload used for replay
// identity: the expected sequence and the raw input.
func dialoguePayload(req SendMessageRequest) string {
	data, _ := json.Marshal(struct {
		ExpectedSequence int64  `json:"expectedSequence"`
		Input            string `json:"input"`
	}{ExpectedSequence: req.ExpectedStateSequence, Input: req.Input})
	return string(data)
}

// validateSendMessageRequest checks the request fields before any
// session work. The request ID is bounded like every retained
// request identity; the input is bounded at the dialogue limit.
// The message never echoes untrusted values.
func validateSendMessageRequest(cfg Config, req SendMessageRequest) error {
	if req.RequestID == "" {
		return errRequest(CodeInvalidInput, "requestId is required")
	}
	if len(req.RequestID) > MaxRequestIDLength {
		return errRequest(CodeInvalidInput, "requestId is over the %d byte limit", MaxRequestIDLength)
	}
	if req.Input == "" {
		return errRequest(CodeInvalidInput, "input is required")
	}
	if len(req.Input) > cfg.MaxDialogueInputBytes {
		return errRequest(CodeRequestTooLarge, "input is %d bytes, over the %d byte limit", len(req.Input), cfg.MaxDialogueInputBytes)
	}
	if req.ExpectedStateSequence < 0 {
		return errRequest(CodeInvalidInput, "expectedStateSequence must not be negative")
	}
	return nil
}

// SendMessage admits one player message on a chat page. It acquires
// the same exclusive gate as actions, checks the session-scoped
// request record before any mutable precondition, then captures an
// immutable TurnSnapshot from the committed state and invokes the
// dialogue service without holding the session mutex. The gate is
// held until the turn outcome is recorded, so no operation can
// start while a turn is in flight and no new run is admitted on the
// same dialogue identity while the old turn may still commit.
//
// Admission order: replay/conflict lookup first, then the
// current-sequence check under the gate before admitting the model
// turn. A stale message returns stale_state with no provider call;
// a confirmed failure is recorded like any admitted operation.
// Only chat layouts admit player messages. The character path
// exposes no gameplay mutation tools: a turn never changes
// GameState and never increments StateSequence. A model failure
// preserves previously committed gameplay actions and state.
//
// An uncertain turn outcome (outcome_unavailable, or a cancelled
// wait) is recorded, never re-executed, and fences the session:
// new operations return outcome_unavailable and Close returns
// outcome_unavailable until T10 reconciles the Run. No terminal
// reconciliation is simulated here; that is T07/T10's job.
func (s *Service) SendMessage(ctx context.Context, sessionID string, req SendMessageRequest) (*DialogueResult, error) {
	if err := validateSendMessageRequest(s.cfg, req); err != nil {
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
	payload := dialoguePayload(req)
	// A recorded outcome for this request ID replays (or
	// conflicts) before the unresolved fence: an unrelated
	// already-recorded outcome is not blocked by another
	// request's unresolved Run. An uncertain record is left for
	// the reconciliation below: the fenced request's own retry
	// must reconcile, not replay the uncertain error.
	if res, err, handled := s.lookupDialogueRecord(sess, req, payload); handled {
		return res, err
	}
	// An uncertain session fences new operations. Attempt to
	// resolve the fenced outcome first (T10): a reconciled outcome
	// lets a same-ID retry replay the final result instead of the
	// fence, and a cleared fence admits new operations.
	if err := s.reconcileIfUncertain(sess); err != nil {
		return nil, err
	}
	if s.cfg.Dialogue == nil {
		return nil, errCandidate(CodeExecutionFailed, "dialogue service is not configured")
	}
	now := s.cfg.Clock()

	// The reconciliation above may have resolved the fenced
	// record: look it up again before admitting a new turn.
	if res, err, handled := s.lookupDialogueRecord(sess, req, payload); handled {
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
	// admission, like actions: a rejection here creates no
	// record and is retryable with the same ID.
	if sess.recordBytes+minimalOutcomeBytes(requestKindDialogue, req.RequestID, payload) > s.cfg.MaxSessionRecordBytes {
		sess.mu.Unlock()
		return nil, errOperation(CodeCapacityExceeded, "request record byte capacity %d reached", s.cfg.MaxSessionRecordBytes)
	}
	if sess.turnCount >= s.cfg.MaxTurnsPerSession {
		sess.mu.Unlock()
		return nil, errOperation(CodeCapacityExceeded, "turn capacity %d reached", s.cfg.MaxTurnsPerSession)
	}
	// Admit the request: create the record before any mutable
	// precondition, so confirmed failures (wrong page, stale
	// sequence, model failure) are retained like actions.
	sess.records[req.RequestID] = &requestRecord{kind: requestKindDialogue, requestID: req.RequestID, payload: payload}
	state := sess.snapshotState()
	events := recentEvents(sess.events, s.cfg.MaxTurnSnapshotEvents)
	sess.mu.Unlock()

	// Validate preconditions against the pinned definition and
	// authoritative state. Failures are recorded (the record
	// exists); no provider call is made.
	page, ok := sess.def.Pages[state.CurrentPageID]
	if !ok {
		err := errCandidate(CodeExecutionFailed, "current page %q does not exist", state.CurrentPageID)
		return nil, s.recordFailure(sess, req.RequestID, err)
	}
	if page.Layout.Kind != work.LayoutChat {
		err := errOperation(CodeActionNotAllowed, "only chat layouts admit player messages")
		return nil, s.recordFailure(sess, req.RequestID, err)
	}
	characterID := page.Layout.CharacterID
	if _, ok := sess.def.Characters[characterID]; !ok {
		err := errCandidate(CodeExecutionFailed, "character %q does not exist", characterID)
		return nil, s.recordFailure(sess, req.RequestID, err)
	}
	if req.ExpectedStateSequence != state.StateSequence {
		err := errOperation(CodeStaleState, "expected state sequence %d, current is %d", req.ExpectedStateSequence, state.StateSequence)
		return nil, s.recordFailure(sess, req.RequestID, err)
	}
	snap := &TurnSnapshot{
		PlaySessionID:     sess.id,
		DialogueSessionID: sess.dialogueSessionID,
		WorkID:            sess.workID,
		RevisionID:        sess.revisionID,
		CharacterID:       characterID,
		CurrentPageID:     state.CurrentPageID,
		StateSequence:     state.StateSequence,
		Values:            copyValues(state.Values),
		Events:            events,
		Input:             req.Input,
	}
	// The turn is admitted to the model only now: a stale or
	// misaddressed message never counts as a turn attempt.
	sess.mu.Lock()
	sess.turnCount++
	sess.touch(now)
	sess.mu.Unlock()

	// The dialogue call runs without the session mutex: the gate
	// alone serializes the session, and the snapshot is immutable.
	reply, err := s.cfg.Dialogue.SendTurn(ctx, snap.clone())
	if err != nil {
		// A shared-gate capacity rejection with no Run identity
		// means the turn never ran: no Run was admitted, so it
		// consumes no permanent turn or request record. Drop
		// the just-created record and the turn count, and return
		// the rejection unrecorded: the same request ID stays
		// retryable (D4), and a retry after capacity frees runs
		// fresh instead of replaying the rejection. A committed
		// over-budget reply carries its RunID and stays recorded
		// (recordDialogueOverBudget); a confirmed model failure
		// is recorded like any other confirmed failure.
		if re, ok := err.(*RuntimeError); ok && re.Code == CodeCapacityExceeded && re.RunID == "" {
			s.dropDialogueRecord(sess, req.RequestID)
			return nil, err
		}
		corr := dialogueCorrelation{sequence: state.StateSequence, character: characterID, page: state.CurrentPageID}
		return nil, s.recordDialogueError(sess, req.RequestID, corr, err)
	}
	if reply == nil {
		err := errCandidate(CodeModelFailed, "dialogue turn failed")
		return nil, s.recordFailure(sess, req.RequestID, err)
	}
	// The full outcome must fit the retained record budget. If it
	// does not, record a bounded capacity outcome instead of the
	// reply: the turn ran exactly once and is never re-run.
	prospective := &requestRecord{
		kind: requestKindDialogue, requestID: req.RequestID, payload: payload, done: true,
		reply: &DialogueReply{Text: reply.Text, RunID: reply.RunID}, dialogueSequence: state.StateSequence,
		dialogueCharacter: characterID, dialoguePage: state.CurrentPageID, dialogueRunID: reply.RunID,
	}
	if _, err := prospective.retainedJSON(); err != nil {
		err := errCandidate(CodeExecutionFailed, "dialogue outcome cannot be serialized: %v", err)
		return nil, s.recordFailure(sess, req.RequestID, err)
	}
	sess.mu.Lock()
	fits := sess.recordBytes+prospective.recordBytes() <= s.cfg.MaxSessionRecordBytes
	sess.mu.Unlock()
	if !fits {
		// The turn committed in Axiom history but its reply does
		// not fit the retained record budget. Record the bounded
		// authoritative reference (the Run plus admission
		// correlation) instead of the reply text: the Run identity
		// and sequence boundary survive, the text is retrievable
		// from the Axiom session history by RunRef, and nothing
		// is silently trimmed. The caller sees capacity_exceeded
		// with the Run it belongs to.
		corr := dialogueCorrelation{sequence: state.StateSequence, character: characterID, page: state.CurrentPageID, runID: reply.RunID}
		return nil, s.recordDialogueOverBudget(sess, req.RequestID, reply.RunID, corr)
	}
	sess.mu.Lock()
	if rec, ok := sess.records[req.RequestID]; ok {
		rec.done = true
		rec.reply = &DialogueReply{Text: reply.Text, RunID: reply.RunID}
		rec.dialogueSequence = state.StateSequence
		rec.dialogueCharacter = characterID
		rec.dialoguePage = state.CurrentPageID
		rec.dialogueRunID = reply.RunID
		sess.recordBytes += rec.recordBytes()
	}
	sess.touch(s.cfg.Clock())
	sess.mu.Unlock()
	return &DialogueResult{Reply: &DialogueReply{Text: reply.Text, RunID: reply.RunID}, Snapshot: snap, RunID: reply.RunID}, nil
}

// lookupDialogueRecord replays or conflicts a recorded dialogue
// outcome for one request ID, before any mutable precondition.
// It returns handled=false when no record exists (the caller
// admits a new turn) or when the record is uncertain: the fenced
// request's own retry must reconcile, not replay the uncertain
// error. A record still in flight reports busy; a kind or payload
// mismatch reports an idempotency conflict; a recorded error is
// returned as a copy; otherwise the recorded reply replays with
// its admission correlation. The caller must hold the session
// gate; the helper takes the session mutex itself.
func (s *Service) lookupDialogueRecord(sess *Session, req SendMessageRequest, payload string) (*DialogueResult, error, bool) {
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
	if rec.kind != requestKindDialogue || rec.payload != payload {
		sess.mu.Unlock()
		return nil, errOperation(CodeIdempotencyConflict, "requestId %q was used with a different operation", req.RequestID), true
	}
	if rec.err != nil {
		err := *rec.err
		sess.mu.Unlock()
		return nil, &err, true
	}
	reply := *rec.reply
	corr := dialogueCorrelation{sequence: rec.dialogueSequence, character: rec.dialogueCharacter, page: rec.dialoguePage, runID: rec.dialogueRunID}
	sess.mu.Unlock()
	res, err := s.replayDialogue(sess, req.RequestID, req.Input, &reply, corr)
	return res, err, true
}

// dialogueCorrelation is the replay correlation retained for a
// dialogue success: the admission sequence, character and page,
// plus the Axiom Run that produced the reply. The full
// TurnSnapshot is not retained per record.
type dialogueCorrelation struct {
	sequence  int64
	character string
	page      string
	runID     string
}

// replayDialogue rebuilds a recorded dialogue result from the
// retained bounded reply plus correlation. The replayed snapshot
// carries the recorded correlation and the request input; the full
// admission-time values and events are preserved through the
// admitted call only.
func (s *Service) replayDialogue(sess *Session, requestID, input string, reply *DialogueReply, corr dialogueCorrelation) (*DialogueResult, error) {
	return &DialogueResult{
		Reply: &DialogueReply{Text: reply.Text, RunID: corr.runID},
		Snapshot: &TurnSnapshot{
			PlaySessionID:     sess.id,
			DialogueSessionID: sess.dialogueSessionID,
			WorkID:            sess.workID,
			RevisionID:        sess.revisionID,
			CharacterID:       corr.character,
			CurrentPageID:     corr.page,
			StateSequence:     corr.sequence,
			Input:             input,
		},
		Replayed: true,
		RunID:    corr.runID,
	}, nil
}

// uncertainOutcomeError is the fixed bounded diagnostic for an
// unreconciled dialogue outcome. It is the same on the first
// response and on replay; it never carries provider detail. The
// admission reservation covers this outcome in full (see
// minimalOutcomeBytes), so it is stored untruncated.
func uncertainOutcomeError() *RuntimeError {
	return errCandidate(CodeOutcomeUnavailable, "dialogue outcome is uncertain; the turn must be reconciled before new operations")
}

// recordDialogueError records a dialogue turn failure and returns
// the bounded diagnostic that is also replayed. A typed uncertain
// error is recorded as an uncertain outcome and fences the session
// until T10 reconciliation; it is never re-executed. Any other
// error is a confirmed failure, recorded like any admitted
// operation. Both paths finalize through the single bounded
// record path (finalizeFailure), so a stored record never
// exceeds the session record byte budget. corr is the admission
// correlation (sequence, character, page) retained on the record
// with the outcome, so an uncertain or over-budget record keeps
// the exact Run and its admission context for T10 reconciliation.
//
// Extension point (T10): reconciliation verifies the actual Axiom
// Run terminal state for the recorded turn and either replaces the
// uncertain outcome with the confirmed outcome or clears the
// fence. Nothing here invents a terminal Run status.
//
// Reconciliation contract (T10): the recorded outcome carries the
// Run identity in the error's RunID and on the record, plus whether
// the Run was admitted by this turn (UncertainOwn). Reconcile the
// Run with a bounded context (Runtime.Reconcile), classify the
// stored Run and Session snapshots with the same rules as the
// adapter, and apply the confirmed outcome to the fenced record.
// An own Run's reply may be published to this turn once its
// terminal record verifies; a foreign Run's reply must never be
// attached to it — the busy turn stays unanswered (a new request
// ID starts a new turn) and only the fence clears once the foreign
// Run is terminal. An uncertain record with no RunID means its
// identity is unknown (the reservation released before it could be
// read, or the service reported none): treat it conservatively as
// foreign and clear the fence only after verifying the dialogue
// session has no active Run. A pre-admission cancellation is a
// confirmed failure, not an uncertain record: no Run was admitted
// and no fence is raised. No second session registry and no forced
// cleanup: the fence is the only gate.
func (s *Service) recordDialogueError(sess *Session, requestID string, corr dialogueCorrelation, err error) error {
	if isUncertainDialogueError(err) {
		return s.recordUncertain(sess, requestID, corr, err)
	}
	modelErr := errCandidate(CodeModelFailed, "dialogue turn failed")
	if re, ok := err.(*RuntimeError); ok {
		modelErr = re
	}
	s.setDialogueCorrelation(sess, requestID, corr)
	return s.recordFailure(sess, requestID, modelErr)
}

// dropDialogueRecord removes a just-created dialogue request
// record and its turn count, for a turn that never ran (a
// shared-gate capacity rejection with no Run identity). The record
// was created empty — its bytes are charged only on the success or
// failure path — so deletion reverses the admission cleanly: no
// record bytes to refund, no outcome to replay. The caller must
// hold the session gate; the helper takes the session mutex
// itself.
func (s *Service) dropDialogueRecord(sess *Session, requestID string) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if _, ok := sess.records[requestID]; ok {
		delete(sess.records, requestID)
		if sess.turnCount > 0 {
			sess.turnCount--
		}
	}
}

// setDialogueCorrelation retains the admission correlation on a
// dialogue request record: the state sequence, character and page
// the turn was admitted on. The caller must not hold the session
// mutex. It runs before finalizeFailure so the correlation is part
// of the measured retained record.
func (s *Service) setDialogueCorrelation(sess *Session, requestID string, corr dialogueCorrelation) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if rec, ok := sess.records[requestID]; ok {
		rec.dialogueSequence = corr.sequence
		rec.dialogueCharacter = corr.character
		rec.dialoguePage = corr.page
	}
}

// recordUncertain finalizes an uncertain dialogue outcome through
// the same bounded failure path as confirmed failures and fences
// the session until T10 reconciliation. The recorded outcome is
// the fixed bounded diagnostic plus the Run identity when the
// service reported one; the turn is never re-executed. The record
// also retains whether the Run was admitted by this turn
// (UncertainOwn): an own Run's reply may be published to the
// turn once terminal, while a foreign Run's reply must never be
// attached to it. An error without a Run identity (a raw cancelled
// wait from a service that reports none, or a reservation that
// released before its identity could be read) records an
// uncertain outcome with no Run to reconcile and is
// conservatively foreign: T10 clears the fence only after
// verifying the dialogue session has no active Run. See the
// reconciliation contract on recordDialogueError.
func (s *Service) recordUncertain(sess *Session, requestID string, corr dialogueCorrelation, err error) *RuntimeError {
	re := uncertainOutcomeError()
	if rerr, ok := err.(*RuntimeError); ok {
		re.RunID = rerr.RunID
		// The Run belongs to this dialogue session: prefer the
		// session the service reported, and fall back to this
		// session's dialogue identity when it reported none.
		re.SessionID = rerr.SessionID
		if re.SessionID == "" {
			re.SessionID = sess.dialogueSessionID
		}
		// Own only when the service both says so and names
		// the Run: an unnamed identity is unknown, never own.
		re.UncertainOwn = rerr.UncertainOwn && rerr.RunID != ""
	}
	s.setDialogueCorrelation(sess, requestID, corr)
	return s.finalizeFailure(sess, requestID, re, true)
}

// recordDialogueOverBudget records a committed turn whose reply
// does not fit the retained record budget. The reply text lives in
// the Axiom session history under the retained Run; the record
// keeps the bounded authoritative reference (the Run plus
// admission correlation) and the capacity outcome, never the reply
// text and never a silent truncation. The same-ID retry replays
// this outcome; the turn is never re-executed.
//
// Stop policy: the committed history now holds an over-budget
// reply, so the next turn's derived request exceeds the
// derived-request bound and fails explicitly with
// context_too_large before any provider call. The session is not
// fenced by the over-budget turn itself — the Run is terminal and
// its outcome is known — but no further turn can be derived until
// T10 provides history compaction. The over-budget reply stays
// retrievable from Axiom history by its RunRef.
func (s *Service) recordDialogueOverBudget(sess *Session, requestID string, runID string, corr dialogueCorrelation) *RuntimeError {
	re := errOperation(CodeCapacityExceeded, "request record byte capacity %d reached", s.cfg.MaxSessionRecordBytes)
	re.RunID = runID
	re.SessionID = sess.dialogueSessionID
	s.setDialogueCorrelation(sess, requestID, corr)
	return s.finalizeFailure(sess, requestID, re, false)
}

// isUncertainDialogueError reports whether a SendTurn error means
// the turn outcome is unknown: the provider reported
// outcome_unavailable, or the wait was cancelled or timed out
// while the Run may still commit. A plain provider error is a
// confirmed model failure; the dialogue service is responsible for
// classifying its errors.
func isUncertainDialogueError(err error) bool {
	var re *RuntimeError
	if errors.As(err, &re) && re.Code == CodeOutcomeUnavailable {
		return true
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// recentEvents returns owned copies of the most recent events, in
// committed order, bounded to at most n.
func recentEvents(events []*ActionEvent, n int) []ActionEvent {
	if len(events) > n {
		events = events[len(events)-n:]
	}
	out := make([]ActionEvent, len(events))
	for i, e := range events {
		out[i] = *e.clone()
	}
	return out
}
