package player

import (
	"context"
)

// reconcileIfUncertain attempts to resolve a fenced uncertain
// dialogue outcome against stored Axiom state, through the
// configured DialogueReconciler. It returns nil when the session
// is not uncertain, when the fenced outcome was reconciled to a
// terminal result, and when the fence cleared. It returns the
// outcome_unavailable fence error when the Run is still active,
// cannot be verified, or no Reconciler is configured: the fence
// stays raised and the caller reports the same fence error the
// session already carried.
//
// The caller must hold the session gate. Reconciliation reads
// stored snapshots only; it never starts a Run and never waits for
// one. It runs on a fresh bounded context, not the caller's: a
// caller that cancelled its wait still learns the terminal outcome
// of the Run it may have committed.
func (s *Service) reconcileIfUncertain(sess *Session) error {
	sess.mu.Lock()
	if !sess.uncertain {
		sess.mu.Unlock()
		return nil
	}
	runID := sess.uncertainRunID
	own := sess.uncertainOwn
	requestID := sess.uncertainRequestID
	dialogueID := sess.dialogueSessionID
	sess.mu.Unlock()
	if s.cfg.Reconciler == nil {
		return s.recordedUncertainError(sess, requestID, runID, own)
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.ReconcileTimeout)
	defer cancel()
	res, err := s.cfg.Reconciler.ReconcileTurn(ctx, dialogueID, runID, own)
	if err != nil || res == nil || !res.Terminal {
		return s.recordedUncertainError(sess, requestID, runID, own)
	}
	s.applyReconciliation(sess, requestID, runID, res)
	return nil
}

// recordedUncertainError returns the recorded uncertain outcome
// for the fenced request when reconciliation cannot resolve it:
// the exact bounded diagnostic the turn first reported, with the
// Run identity and the own/foreign distinction. A same-ID retry
// of the uncertain turn replays this outcome, never a different
// fence wording, and the turn is never re-executed. When the
// record is gone — it cannot be while the fence stands, but
// defensively — it falls back to the session fence error with the
// same Run identity and distinction.
func (s *Service) recordedUncertainError(sess *Session, requestID, runID string, own bool) error {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if rec, ok := sess.records[requestID]; ok && rec.uncertain && rec.err != nil {
		bounded := *rec.err
		return &bounded
	}
	err := uncertainFenceError(sess, runID)
	err.UncertainOwn = own
	return err
}

// applyReconciliation applies a terminal reconciled outcome to the
// fenced uncertain record and clears the session fence. The caller
// must hold the session gate; this takes the session mutex.
//
// Own Run completed: the reply is published to the turn when it
// fits the retained record budget; when it does not, the bounded
// authoritative reference (the Run plus admission correlation) is
// kept instead, exactly like an over-budget turn — the text stays
// retrievable from Axiom history by RunRef and nothing is silently
// trimmed. Own Run failed: the classified terminal failure is
// recorded, bounded to the retained record budget. Foreign or
// unknown Run: the turn stays unanswered and the recorded
// outcome_unavailable outcome stands as the final outcome; only
// the uncertain flag and the fence clear. A foreign Run's reply is
// never attached to the turn.
func (s *Service) applyReconciliation(sess *Session, requestID, runID string, res *ReconciledTurn) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	clearFence := func() {
		sess.uncertain = false
		sess.uncertainRunID = ""
		sess.uncertainOwn = false
		sess.uncertainRequestID = ""
		// No touch: reconciliation is a host-side read of stored
		// state, not player activity, so it must not reset the
		// idle clock — an idle uncertain session stays expirable
		// once its Run is terminal.
	}
	rec, ok := sess.records[requestID]
	if !ok || !rec.uncertain {
		// The record is gone or already resolved: the fence
		// still clears for this Run.
		clearFence()
		return
	}
	used := sess.recordBytes - rec.recordBytes()
	switch {
	case res.Reply != nil:
		reply := &DialogueReply{Text: res.Reply.Text, RunID: runID}
		prospective := &requestRecord{
			kind: requestKindDialogue, requestID: requestID, payload: rec.payload, done: true,
			reply: reply, dialogueSequence: rec.dialogueSequence,
			dialogueCharacter: rec.dialogueCharacter, dialoguePage: rec.dialoguePage, dialogueRunID: runID,
		}
		if _, err := prospective.retainedJSON(); err == nil && used+prospective.recordBytes() <= s.cfg.MaxSessionRecordBytes {
			rec.err = nil
			rec.reply = reply
			rec.dialogueRunID = runID
			rec.done = true
			rec.uncertain = false
			sess.recordBytes = used + rec.recordBytes()
		} else {
			re := errOperation(CodeCapacityExceeded, "request record byte capacity %d reached", s.cfg.MaxSessionRecordBytes)
			re.RunID = runID
			re.SessionID = sess.dialogueSessionID
			rec.err = re
			rec.reply = nil
			rec.done = true
			rec.uncertain = false
			rec.err.Message = fitRetainedMessage(rec, used, s.cfg.MaxSessionRecordBytes)
			sess.recordBytes = used + rec.recordBytes()
		}
	case res.Err != nil:
		re := &RuntimeError{Code: res.Err.Code, Phase: res.Err.Phase, Message: res.Err.Message, RunID: runID, SessionID: res.Err.SessionID}
		if re.SessionID == "" {
			re.SessionID = sess.dialogueSessionID
		}
		rec.err = re
		rec.reply = nil
		rec.done = true
		rec.uncertain = false
		rec.err.Message = fitRetainedMessage(rec, used, s.cfg.MaxSessionRecordBytes)
		sess.recordBytes = used + rec.recordBytes()
	default:
		rec.uncertain = false
	}
	clearFence()
}
