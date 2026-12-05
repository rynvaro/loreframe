package player

import (
	"context"

	"github.com/rynvaro/loreframe/internal/work"
)

// TurnSnapshot is the immutable input to one admitted dialogue
// turn: the play session and revision identity, the dialogue
// character, the committed gameplay facts at admission and the raw
// player input. Values and Events are owned copies; later gameplay
// never mutates a captured snapshot. The same snapshot is used
// across model invocations for the admitted turn. No gameplay
// mutation tools are exposed through the character path.
type TurnSnapshot struct {
	PlaySessionID string
	WorkID        string
	RevisionID    string
	CharacterID   string
	CurrentPageID string
	StateSequence int64
	Values        map[string]any
	Events        []ActionEvent
	Input         string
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
// display text only; it never carries gameplay mutations.
type DialogueReply struct {
	Text string `json:"text"`
}

// DialogueService is the narrow character dialogue port. T07 wires
// the real Axiom integration behind it; tests use a fake. SendTurn
// runs one admitted turn from an immutable snapshot and returns the
// provider reply. CloseSession releases the dialogue session
// identity after terminal outcomes are reconciled; it is the
// cleanup hook the player service invokes on close and idle
// expiration.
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
}

// DialogueResult is the outcome of one admitted dialogue turn: the
// provider reply and the immutable snapshot it was produced from.
// Replayed is true when the result is a replay of a recorded
// outcome rather than a fresh turn.
type DialogueResult struct {
	Reply    *DialogueReply `json:"reply"`
	Snapshot *TurnSnapshot  `json:"-"`
	Replayed bool           `json:"replayed"`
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
// different input is an idempotency conflict.
type SendMessageRequest struct {
	RequestID string
	Input     string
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
// Only chat layouts admit player messages. The character path
// exposes no gameplay mutation tools: a turn never changes
// GameState and never increments StateSequence. A model failure
// preserves previously committed gameplay actions and state. No
// terminal reconciliation is simulated here; that is T07/T10's job.
func (s *Service) SendMessage(ctx context.Context, sessionID string, req SendMessageRequest) (*DialogueResult, error) {
	if req.RequestID == "" {
		return nil, errRequest(CodeInvalidInput, "requestId is required")
	}
	if req.Input == "" {
		return nil, errRequest(CodeInvalidInput, "input is required")
	}
	if len(req.Input) > s.cfg.MaxDialogueInputBytes {
		return nil, errRequest(CodeRequestTooLarge, "input is %d bytes, over the %d byte limit", len(req.Input), s.cfg.MaxDialogueInputBytes)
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
	if s.cfg.Dialogue == nil {
		return nil, errCandidate(CodeExecutionFailed, "dialogue service is not configured")
	}
	now := s.cfg.Clock()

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
		if rec.kind != requestKindDialogue || rec.payload != req.Input {
			sess.mu.Unlock()
			return nil, errOperation(CodeIdempotencyConflict, "requestId %q was used with a different operation", req.RequestID)
		}
		if rec.err != nil {
			err := *rec.err
			sess.mu.Unlock()
			return nil, &err
		}
		sess.mu.Unlock()
		return s.replayDialogue(sess, req.RequestID)
	}
	if len(sess.records) >= s.cfg.MaxRequestRecords {
		sess.mu.Unlock()
		return nil, errOperation(CodeCapacityExceeded, "request record capacity %d reached", s.cfg.MaxRequestRecords)
	}
	if sess.turnCount >= s.cfg.MaxTurnsPerSession {
		sess.mu.Unlock()
		return nil, errOperation(CodeCapacityExceeded, "turn capacity %d reached", s.cfg.MaxTurnsPerSession)
	}
	state := sess.snapshotState()
	page, ok := sess.def.Pages[state.CurrentPageID]
	if !ok {
		sess.mu.Unlock()
		return nil, errCandidate(CodeExecutionFailed, "current page %q does not exist", state.CurrentPageID)
	}
	if page.Layout.Kind != work.LayoutChat {
		sess.mu.Unlock()
		return nil, errOperation(CodeActionNotAllowed, "only chat layouts admit player messages")
	}
	characterID := page.Layout.CharacterID
	if _, ok := sess.def.Characters[characterID]; !ok {
		sess.mu.Unlock()
		return nil, errCandidate(CodeExecutionFailed, "character %q does not exist", characterID)
	}
	snap := &TurnSnapshot{
		PlaySessionID: sess.id,
		WorkID:        sess.workID,
		RevisionID:    sess.revisionID,
		CharacterID:   characterID,
		CurrentPageID: state.CurrentPageID,
		StateSequence: state.StateSequence,
		Values:        copyValues(state.Values),
		Events:        recentEvents(sess.events, s.cfg.MaxTurnSnapshotEvents),
		Input:         req.Input,
	}
	sess.records[req.RequestID] = &requestRecord{kind: requestKindDialogue, payload: req.Input}
	sess.turnCount++
	sess.touch(now)
	sess.mu.Unlock()

	// The dialogue call runs without the session mutex: the gate
	// alone serializes the session, and the snapshot is immutable.
	reply, err := s.cfg.Dialogue.SendTurn(ctx, snap.clone())
	if err != nil {
		modelErr := errCandidate(CodeModelFailed, "dialogue turn failed")
		if re, ok := err.(*RuntimeError); ok {
			modelErr = re
		}
		s.recordFailure(sess, req.RequestID, modelErr)
		return nil, modelErr
	}
	if reply == nil {
		modelErr := errCandidate(CodeModelFailed, "dialogue turn failed")
		s.recordFailure(sess, req.RequestID, modelErr)
		return nil, modelErr
	}

	sess.mu.Lock()
	if rec, ok := sess.records[req.RequestID]; ok {
		rec.done = true
		rec.reply = &DialogueReply{Text: reply.Text}
		rec.turnSnap = snap.clone()
		sess.recordBytes += rec.recordBytes()
	}
	sess.touch(s.cfg.Clock())
	sess.mu.Unlock()
	return &DialogueResult{Reply: &DialogueReply{Text: reply.Text}, Snapshot: snap}, nil
}

// replayDialogue rebuilds a recorded dialogue result. The
// TurnSnapshot is retained in the record, so the replayed result
// carries the snapshot the reply was produced from.
func (s *Service) replayDialogue(sess *Session, requestID string) (*DialogueResult, error) {
	sess.mu.Lock()
	rec := sess.records[requestID]
	sess.mu.Unlock()
	if rec == nil || !rec.done || rec.reply == nil || rec.turnSnap == nil {
		return nil, errCandidate(CodeOutcomeUnavailable, "recorded dialogue outcome cannot be replayed")
	}
	return &DialogueResult{
		Reply:    &DialogueReply{Text: rec.reply.Text},
		Snapshot: rec.turnSnap.clone(),
		Replayed: true,
	}, nil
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
