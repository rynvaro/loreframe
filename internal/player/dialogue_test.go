package player

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// P-14 and D4 section 7: a dialogue turn on a chat page captures
// an immutable snapshot and returns the provider reply without
// touching gameplay state or the sequence.
func TestDialogueOnChatPage(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	got := mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-1", Input: "Is the parcel here?"})
	if got.Reply == nil || got.Reply.Text != "Hello, traveller." {
		t.Fatalf("reply = %+v, want the canned reply", got.Reply)
	}
	if got.Replayed {
		t.Fatal("a fresh turn must not report Replayed")
	}
	snap := got.Snapshot
	if snap == nil {
		t.Fatal("snapshot must not be nil")
	}
	if snap.PlaySessionID != res.SessionID || snap.WorkID != "work_1" || snap.RevisionID != "rev_1" {
		t.Fatalf("snapshot identity = %+v, want the session identities", snap)
	}
	if snap.CharacterID != "keeper" || snap.CurrentPageID != "chat" || snap.StateSequence != 0 {
		t.Fatalf("snapshot = %+v, want keeper/chat/sequence 0", snap)
	}
	if snap.Values["parcelDelivered"] != false || snap.Input != "Is the parcel here?" {
		t.Fatalf("snapshot = %+v, want the defaults and the raw input", snap)
	}
	if dlg.calls() != 1 {
		t.Fatalf("dialogue calls = %d, want 1", dlg.calls())
	}
	if got := mustInspect(t, svc, res.SessionID); got.State.StateSequence != 0 || got.TurnCount != 1 {
		t.Fatalf("state = %+v, want sequence 0 with 1 turn", got.State)
	}
}

// The captured snapshot is immutable: later gameplay never
// mutates it, and the fake's stored copy stays at admission time.
func TestDialogueSnapshotImmutable(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	got := mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-1", Input: "hello"})
	mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	mustActivate(t, svc, res.SessionID, deliverReq(1, "a-2"))
	if got.Snapshot.CurrentPageID != "chat" || got.Snapshot.StateSequence != 0 {
		t.Fatalf("snapshot = %+v, want chat/sequence 0 after later gameplay", got.Snapshot)
	}
	if got.Snapshot.Values["parcelDelivered"] != false {
		t.Fatalf("snapshot values = %+v, want parcelDelivered false", got.Snapshot.Values)
	}
	stored := dlg.lastSnapshot()
	if stored == nil || stored.CurrentPageID != "chat" || stored.StateSequence != 0 {
		t.Fatalf("stored snapshot = %+v, want chat/sequence 0", stored)
	}
	// The snapshot carries the committed events at admission: none
	// here, since the turn ran first.
	if len(got.Snapshot.Events) != 0 {
		t.Fatalf("snapshot events = %v, want none", got.Snapshot.Events)
	}
}

// Only chat layouts admit player messages.
func TestDialogueOnScenePageRejected(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	_, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", Input: "hello"})
	if !hasCode(err, CodeActionNotAllowed) {
		t.Fatalf("err = %v, want action_not_allowed on a scene page", err)
	}
	if dlg.calls() != 0 {
		t.Fatalf("dialogue calls = %d, want 0", dlg.calls())
	}
}

// An identical dialogue retry replays the recorded reply without
// a second turn; a reused ID with different input conflicts.
func TestDialogueReplayAndConflict(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	first := mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-1", Input: "hello"})
	replayed := mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-1", Input: "hello"})
	if !replayed.Replayed || replayed.Reply.Text != first.Reply.Text {
		t.Fatalf("replayed = %+v, want the original reply with Replayed", replayed)
	}
	if dlg.calls() != 1 {
		t.Fatalf("dialogue calls = %d, want 1", dlg.calls())
	}
	if got := mustInspect(t, svc, res.SessionID); got.TurnCount != 1 {
		t.Fatalf("turn count = %d, want 1", got.TurnCount)
	}
	_, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", Input: "different"})
	if !hasCode(err, CodeIdempotencyConflict) {
		t.Fatalf("err = %v, want idempotency_conflict", err)
	}
}

// A shared-gate capacity rejection with no Run identity means
// the turn never ran: it consumes no permanent turn or request
// record. The same request ID stays retryable, and a retry after
// capacity frees runs fresh instead of replaying the rejection.
func TestDialogueCapacityRejectionConsumesNoRecord(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	dlg.mu.Lock()
	dlg.sendErr = &RuntimeError{Code: CodeCapacityExceeded, Phase: "operation", Message: "concurrent run capacity reached"}
	dlg.mu.Unlock()
	_, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	if !hasCode(err, CodeCapacityExceeded) {
		t.Fatalf("err = %v, want capacity_exceeded", err)
	}
	// The turn never ran: no record, no turn count.
	if got := mustInspect(t, svc, res.SessionID); got.TurnCount != 0 {
		t.Fatalf("TurnCount = %d, want 0 (the rejected turn never ran)", got.TurnCount)
	}
	// The same request ID retries fresh once capacity frees.
	dlg.mu.Lock()
	dlg.sendErr = nil
	dlg.mu.Unlock()
	mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	if dlg.calls() != 2 {
		t.Fatalf("dialogue calls = %d, want 2 (the retry ran fresh)", dlg.calls())
	}
	if got := mustInspect(t, svc, res.SessionID); got.TurnCount != 1 {
		t.Fatalf("TurnCount = %d, want 1 (one admitted turn)", got.TurnCount)
	}
}

// A model failure preserves committed gameplay and is recorded:
// an identical retry replays the failure, and a new ID works.
func TestDialogueFailureRecorded(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	mustActivate(t, svc, res.SessionID, ActivateRequest{PageID: "shop", ElementID: "return", ExpectedStateSequence: 1, RequestID: "a-2"})
	dlg.mu.Lock()
	dlg.sendErr = errors.New("provider unavailable")
	dlg.mu.Unlock()
	_, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 2, Input: "hello"})
	if !hasCode(err, CodeModelFailed) {
		t.Fatalf("err = %v, want model_failed", err)
	}
	_, err = svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 2, Input: "hello"})
	if !hasCode(err, CodeModelFailed) {
		t.Fatalf("retry err = %v, want the recorded model_failed", err)
	}
	if dlg.calls() != 1 {
		t.Fatalf("dialogue calls = %d, want 1 (no blind retry)", dlg.calls())
	}
	dlg.mu.Lock()
	dlg.sendErr = nil
	dlg.mu.Unlock()
	mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-2", ExpectedStateSequence: 2, Input: "hello"})
	// The earlier actions are untouched by the failed turn.
	if got := mustInspect(t, svc, res.SessionID); got.State.CurrentPageID != "chat" || got.State.StateSequence != 2 || got.TurnCount != 2 {
		t.Fatalf("state = %+v, want chat/sequence 2 with 2 turn attempts", got.State)
	}
}

// Turn attempts are bounded at admission, including turns the
// provider later fails.
func TestDialogueTurnCapacity(t *testing.T) {
	svc, _, _, _ := testService(t, Config{MaxTurnsPerSession: 1})
	res := mustStart(t, svc, "work_1", "rev_1")
	mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-1", Input: "hello"})
	_, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-2", Input: "again"})
	if !hasCode(err, CodeCapacityExceeded) {
		t.Fatalf("err = %v, want capacity_exceeded", err)
	}
}

// P-14: navigation preserves dialogue identity and committed
// history. A turn after returning to chat sees the committed
// events in its snapshot.
func TestNavigationPreservesDialogueIdentity(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	mustActivate(t, svc, res.SessionID, deliverReq(1, "a-2"))
	mustActivate(t, svc, res.SessionID, ActivateRequest{PageID: "shop", ElementID: "return", ExpectedStateSequence: 2, RequestID: "a-3"})
	got := mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 3, Input: "thanks"})
	if got.Snapshot.CurrentPageID != "chat" || got.Snapshot.StateSequence != 3 {
		t.Fatalf("snapshot = %+v, want chat/sequence 3", got.Snapshot)
	}
	if got.Snapshot.DialogueSessionID != res.DialogueSessionID {
		t.Fatalf("snapshot dialogue session ID = %q, want %q", got.Snapshot.DialogueSessionID, res.DialogueSessionID)
	}
	if len(got.Snapshot.Events) != 3 {
		t.Fatalf("snapshot events = %d, want the 3 committed events", len(got.Snapshot.Events))
	}
	if got.Snapshot.Events[2].ActionID != "go_chat" {
		t.Fatalf("last event = %+v, want the return navigation", got.Snapshot.Events[2])
	}
	if dlg.lastSnapshot().PlaySessionID != res.SessionID {
		t.Fatal("dialogue identity must be the play session identity")
	}
	if dlg.lastSnapshot().DialogueSessionID != res.DialogueSessionID {
		t.Fatal("the snapshot must carry the stable host dialogue identity")
	}
	snap := mustInspect(t, svc, res.SessionID)
	if snap.DialogueSessionID != res.DialogueSessionID {
		t.Fatalf("dialogue session ID changed across navigation: %q vs %q", snap.DialogueSessionID, res.DialogueSessionID)
	}
}

// Dialogue input validation: empty input and oversize input are
// request-phase rejections, before any turn is admitted.
func TestDialogueInputValidation(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	_, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", Input: ""})
	if !hasCode(err, CodeInvalidInput) {
		t.Fatalf("err = %v, want invalid_input for empty input", err)
	}
	_, err = svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", Input: strings.Repeat("x", DefaultMaxDialogueInputBytes+1)})
	if !hasCode(err, CodeRequestTooLarge) {
		t.Fatalf("err = %v, want request_too_large for oversize input", err)
	}
	_, err = svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "", Input: "hi"})
	if !hasCode(err, CodeInvalidInput) {
		t.Fatalf("err = %v, want invalid_input for an empty requestId", err)
	}
	if dlg.calls() != 0 {
		t.Fatalf("dialogue calls = %d, want 0", dlg.calls())
	}
}

// A nil dialogue service is a configuration failure, not a model
// failure, and admits no turn.
func TestDialogueUnconfigured(t *testing.T) {
	fix := loadFixture(t)
	reader := newFakeRevisionReader()
	reader.put(&Revision{WorkID: "work_1", RevisionID: "rev_1", Definition: fix.def})
	clock := newFakeClock()
	svc, err := NewService(reader, Config{Clock: clock.Now, Catalog: fix.catalog})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	res := mustStart(t, svc, "work_1", "rev_1")
	_, err = svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", Input: "hi"})
	if !hasCode(err, CodeExecutionFailed) {
		t.Fatalf("err = %v, want execution_failed for an unconfigured dialogue service", err)
	}
}

// A stale message returns stale_state with no provider call and no
// turn attempt; the same ID with the corrected sequence conflicts
// (the stale rejection is recorded), and a new ID succeeds.
func TestDialogueStaleMessage(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	mustActivate(t, svc, res.SessionID, ActivateRequest{PageID: "shop", ElementID: "return", ExpectedStateSequence: 1, RequestID: "a-2"})
	_, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-2", ExpectedStateSequence: 0, Input: "late"})
	if !hasCode(err, CodeStaleState) {
		t.Fatalf("err = %v, want stale_state", err)
	}
	if dlg.calls() != 1 {
		t.Fatalf("dialogue calls = %d, want 1 (no provider call for a stale message)", dlg.calls())
	}
	if got := mustInspect(t, svc, res.SessionID); got.TurnCount != 1 {
		t.Fatalf("turn count = %d, want 1 (a stale rejection is not an attempted turn)", got.TurnCount)
	}
	// The same ID with the corrected sequence conflicts: the stale
	// rejection was recorded.
	_, err = svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-2", ExpectedStateSequence: 2, Input: "late"})
	if !hasCode(err, CodeIdempotencyConflict) {
		t.Fatalf("err = %v, want idempotency_conflict", err)
	}
	mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-3", ExpectedStateSequence: 2, Input: "late"})
	if dlg.calls() != 2 {
		t.Fatalf("dialogue calls = %d, want 2", dlg.calls())
	}
}

// The same request ID with a different expected sequence conflicts,
// even when the input is identical.
func TestDialogueChangedSequenceConflict(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	_, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 1, Input: "hello"})
	if !hasCode(err, CodeIdempotencyConflict) {
		t.Fatalf("err = %v, want idempotency_conflict", err)
	}
	if dlg.calls() != 1 {
		t.Fatalf("dialogue calls = %d, want 1", dlg.calls())
	}
}

// An original dialogue reply replays after an action advances the
// state: the replay carries the admission-time sequence.
func TestDialogueReplayAfterActionAdvancesState(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	first := mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	replayed := mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	if !replayed.Replayed || replayed.Reply.Text != first.Reply.Text {
		t.Fatalf("replayed = %+v, want the original reply with Replayed", replayed)
	}
	if replayed.Snapshot.StateSequence != 0 {
		t.Fatalf("replayed snapshot sequence = %d, want the admission-time 0", replayed.Snapshot.StateSequence)
	}
	if dlg.calls() != 1 {
		t.Fatalf("dialogue calls = %d, want 1", dlg.calls())
	}
}

// An uncertain turn outcome is recorded, never re-executed, and
// fences the session: new operations and Close return
// outcome_unavailable until reconciliation.
func TestDialogueUncertainOutcomeFencesSession(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	dlg.mu.Lock()
	dlg.sendErr = &RuntimeError{Code: CodeOutcomeUnavailable, Phase: "candidate", Message: "run outcome unknown", RunID: "run-abc"}
	dlg.mu.Unlock()
	_, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	if !hasCode(err, CodeOutcomeUnavailable) {
		t.Fatalf("err = %v, want outcome_unavailable", err)
	}
	if err.(*RuntimeError).RunID != "run-abc" {
		t.Fatalf("uncertain outcome RunID = %q, want %q (the Run T10 must reconcile)", err.(*RuntimeError).RunID, "run-abc")
	}
	// The stored record retains the exact Run plus the admission
	// correlation, so T10 can reconcile it.
	sess, status := svc.lookup(res.SessionID)
	if status != lookupOK {
		t.Fatalf("lookup status = %v, want ok", status)
	}
	sess.mu.Lock()
	rec := sess.records["d-1"]
	uncertainRunID := sess.uncertainRunID
	sess.mu.Unlock()
	if rec == nil || rec.dialogueRunID != "run-abc" || rec.dialogueCharacter != "keeper" || rec.dialoguePage != "chat" || rec.dialogueSequence != 0 {
		t.Fatalf("stored record = %+v, want the Run and admission correlation retained", rec)
	}
	if uncertainRunID != "run-abc" {
		t.Fatalf("session uncertain RunID = %q, want %q", uncertainRunID, "run-abc")
	}
	// Same-ID retry returns the recorded uncertain outcome with no
	// second provider call.
	_, err = svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	if !hasCode(err, CodeOutcomeUnavailable) {
		t.Fatalf("retry err = %v, want the recorded outcome_unavailable", err)
	}
	if err.(*RuntimeError).RunID != "run-abc" {
		t.Fatalf("retry RunID = %q, want %q", err.(*RuntimeError).RunID, "run-abc")
	}
	if dlg.calls() != 1 {
		t.Fatalf("dialogue calls = %d, want 1 (never re-executed)", dlg.calls())
	}
	// New operations are fenced, and the fence carries the Run.
	_, err = svc.Activate(context.Background(), res.SessionID, ActivateRequest{PageID: "chat", ElementID: "visit", ExpectedStateSequence: 0, RequestID: "a-1"})
	if !hasCode(err, CodeOutcomeUnavailable) {
		t.Fatalf("Activate on an uncertain session = %v, want outcome_unavailable", err)
	}
	if err.(*RuntimeError).RunID != "run-abc" {
		t.Fatalf("Activate fence RunID = %q, want %q", err.(*RuntimeError).RunID, "run-abc")
	}
	_, err = svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-2", ExpectedStateSequence: 0, Input: "again"})
	if !hasCode(err, CodeOutcomeUnavailable) {
		t.Fatalf("SendMessage on an uncertain session = %v, want outcome_unavailable", err)
	}
	if err.(*RuntimeError).RunID != "run-abc" {
		t.Fatalf("SendMessage fence RunID = %q, want %q", err.(*RuntimeError).RunID, "run-abc")
	}
	_, inspectErr := svc.Inspect(context.Background(), res.SessionID)
	if !hasCode(inspectErr, CodeOutcomeUnavailable) {
		t.Fatalf("Inspect on an uncertain session = %v, want outcome_unavailable", inspectErr)
	}
	if inspectErr.(*RuntimeError).RunID != "run-abc" {
		t.Fatalf("Inspect fence RunID = %q, want %q", inspectErr.(*RuntimeError).RunID, "run-abc")
	}
	closeErr := svc.Close(context.Background(), res.SessionID)
	if !hasCode(closeErr, CodeOutcomeUnavailable) {
		t.Fatalf("Close on an uncertain session = %v, want outcome_unavailable", closeErr)
	}
	if closeErr.(*RuntimeError).RunID != "run-abc" {
		t.Fatalf("Close fence RunID = %q, want %q", closeErr.(*RuntimeError).RunID, "run-abc")
	}
	if dlg.closeCount() != 0 {
		t.Fatalf("close calls = %d, want 0 (no cleanup while the Run may be active)", dlg.closeCount())
	}
	// ExpireIdle skips uncertain sessions: the session stays.
	if failed := svc.ExpireIdle(context.Background()); len(failed) != 0 {
		t.Fatalf("ExpireIdle failures = %v, want none", failed)
	}
	if _, err := svc.Inspect(context.Background(), res.SessionID); !hasCode(err, CodeOutcomeUnavailable) {
		t.Fatalf("Inspect after sweep = %v, want outcome_unavailable (still fenced)", err)
	}
}

// An uncertain record distinguishes the turn's own admitted Run
// from a foreign reservation observed before admission, and the
// distinction survives retention and replay: T10 may publish an
// own Run's reply to the turn, but must never attach a foreign
// Run's reply to it. An unknown identity is conservatively
// foreign: the fence clears only after verifying no Run is
// active, and nothing is published to the turn.
func TestDialogueUncertainOwnVsForeign(t *testing.T) {
	cases := []struct {
		name      string
		sendErr   error
		wantOwn   bool
		wantRunID string
	}{
		{
			name:      "own admitted run",
			sendErr:   &RuntimeError{Code: CodeOutcomeUnavailable, Phase: "candidate", Message: "run outcome unknown", RunID: "run-own", UncertainOwn: true},
			wantOwn:   true,
			wantRunID: "run-own",
		},
		{
			name:      "foreign active run",
			sendErr:   &RuntimeError{Code: CodeOutcomeUnavailable, Phase: "candidate", Message: "run outcome unknown", RunID: "run-foreign", UncertainOwn: false},
			wantOwn:   false,
			wantRunID: "run-foreign",
		},
		{
			name:      "unknown identity is foreign",
			sendErr:   &RuntimeError{Code: CodeOutcomeUnavailable, Phase: "candidate", Message: "run outcome unknown"},
			wantOwn:   false,
			wantRunID: "",
		},
		{
			name:      "cancelled wait without identity is foreign",
			sendErr:   context.Canceled,
			wantOwn:   false,
			wantRunID: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, dlg, _ := testService(t, Config{})
			res := mustStart(t, svc, "work_1", "rev_1")
			dlg.mu.Lock()
			dlg.sendErr = tc.sendErr
			dlg.mu.Unlock()
			_, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
			if !hasCode(err, CodeOutcomeUnavailable) {
				t.Fatalf("err = %v, want outcome_unavailable", err)
			}
			re, ok := err.(*RuntimeError)
			if !ok {
				t.Fatalf("err = %T, want *RuntimeError", err)
			}
			if re.UncertainOwn != tc.wantOwn {
				t.Fatalf("first UncertainOwn = %v, want %v", re.UncertainOwn, tc.wantOwn)
			}
			if re.RunID != tc.wantRunID {
				t.Fatalf("first RunID = %q, want %q", re.RunID, tc.wantRunID)
			}
			sess, status := svc.lookup(res.SessionID)
			if status != lookupOK {
				t.Fatalf("lookup status = %v, want ok", status)
			}
			sess.mu.Lock()
			rec := sess.records["d-1"]
			own := sess.uncertainOwn
			runID := sess.uncertainRunID
			sess.mu.Unlock()
			if rec == nil {
				t.Fatal("no record retained for the uncertain turn")
			}
			if rec.uncertainOwn != tc.wantOwn {
				t.Fatalf("stored record uncertainOwn = %v, want %v", rec.uncertainOwn, tc.wantOwn)
			}
			if own != tc.wantOwn {
				t.Fatalf("session uncertainOwn = %v, want %v", own, tc.wantOwn)
			}
			if runID != tc.wantRunID {
				t.Fatalf("session uncertain RunID = %q, want %q", runID, tc.wantRunID)
			}
			// The retained JSON carries the distinction exactly
			// when the Run is the turn's own.
			data, jerr := rec.retainedJSON()
			if jerr != nil {
				t.Fatalf("retainedJSON: %v", jerr)
			}
			if tc.wantOwn && !strings.Contains(string(data), `"uncertainOwn":true`) {
				t.Fatalf("retained JSON = %s, want uncertainOwn true", data)
			}
			if !tc.wantOwn && strings.Contains(string(data), "uncertainOwn") {
				t.Fatalf("retained JSON = %s, want no uncertainOwn field", data)
			}
			// Same-ID retry replays the same outcome with the
			// same distinction and never re-executes the turn.
			_, err = svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
			if !hasCode(err, CodeOutcomeUnavailable) {
				t.Fatalf("retry err = %v, want the recorded outcome_unavailable", err)
			}
			if err.(*RuntimeError).UncertainOwn != tc.wantOwn {
				t.Fatalf("retry UncertainOwn = %v, want %v", err.(*RuntimeError).UncertainOwn, tc.wantOwn)
			}
			if err.(*RuntimeError).RunID != tc.wantRunID {
				t.Fatalf("retry RunID = %q, want %q", err.(*RuntimeError).RunID, tc.wantRunID)
			}
			if dlg.calls() != 1 {
				t.Fatalf("dialogue calls = %d, want 1 (never re-executed)", dlg.calls())
			}
		})
	}
}

// A cancelled wait is uncertain too: the Run may still commit.
func TestDialogueCancelledWaitIsUncertain(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	dlg.mu.Lock()
	dlg.sendErr = context.Canceled
	dlg.mu.Unlock()
	_, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	if !hasCode(err, CodeOutcomeUnavailable) {
		t.Fatalf("err = %v, want outcome_unavailable for a cancelled wait", err)
	}
	_, err = svc.Activate(context.Background(), res.SessionID, ActivateRequest{PageID: "chat", ElementID: "visit", ExpectedStateSequence: 0, RequestID: "a-1"})
	if !hasCode(err, CodeOutcomeUnavailable) {
		t.Fatalf("Activate after an uncertain turn = %v, want outcome_unavailable", err)
	}
}

// A reply that does not fit the retained record budget is recorded
// as a bounded capacity outcome carrying the committed Run's
// identity, never re-run.
func TestDialogueLargeReplyBoundedCapacity(t *testing.T) {
	// 512 admits the turn: the reservation covers the larger
	// uncertain fallback (about 490 bytes for this request,
	// including the maximum Run correlation), and the 1000-byte
	// reply still does not fit.
	svc, _, dlg, _ := testService(t, Config{MaxSessionRecordBytes: 512})
	res := mustStart(t, svc, "work_1", "rev_1")
	dlg.mu.Lock()
	dlg.replyText = strings.Repeat("x", 1000)
	dlg.replyRunID = "run-abc"
	dlg.mu.Unlock()
	_, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	if !hasCode(err, CodeCapacityExceeded) {
		t.Fatalf("err = %v, want capacity_exceeded for an oversize reply", err)
	}
	if err.(*RuntimeError).RunID != "run-abc" {
		t.Fatalf("capacity outcome RunID = %q, want %q (the committed Run identity)", err.(*RuntimeError).RunID, "run-abc")
	}
	if dlg.calls() != 1 {
		t.Fatalf("dialogue calls = %d, want 1 (the turn ran exactly once)", dlg.calls())
	}
	// The stored record retains the Run reference, so T10 can
	// resolve the committed reply from Axiom history by RunRef.
	sess, status := svc.lookup(res.SessionID)
	if status != lookupOK {
		t.Fatalf("lookup status = %v, want ok", status)
	}
	sess.mu.Lock()
	rec := sess.records["d-1"]
	sess.mu.Unlock()
	if rec == nil || rec.dialogueRunID != "run-abc" {
		t.Fatalf("stored record = %+v, want the committed RunID retained", rec)
	}
	// Same-ID retry replays the bounded capacity outcome with the
	// same Run reference.
	_, err = svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	if !hasCode(err, CodeCapacityExceeded) {
		t.Fatalf("retry err = %v, want the recorded capacity_exceeded", err)
	}
	if err.(*RuntimeError).RunID != "run-abc" {
		t.Fatalf("retry RunID = %q, want %q", err.(*RuntimeError).RunID, "run-abc")
	}
	if dlg.calls() != 1 {
		t.Fatalf("dialogue calls = %d, want 1 (no re-run)", dlg.calls())
	}
}

// Repeated validation rejections consume no record budget: a valid
// turn still fits afterwards.
func TestDialogueInvalidRequestsConsumeNoBudget(t *testing.T) {
	// 512 admits the valid turn: the reservation covers the larger
	// uncertain fallback (about 490 bytes for this request,
	// including the maximum Run correlation).
	svc, _, dlg, _ := testService(t, Config{MaxSessionRecordBytes: 512})
	res := mustStart(t, svc, "work_1", "rev_1")
	for i := 0; i < 10; i++ {
		if _, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "bad", ExpectedStateSequence: 0, Input: ""}); !hasCode(err, CodeInvalidInput) {
			t.Fatalf("invalid request %d = %v, want invalid_input", i, err)
		}
	}
	mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	if dlg.calls() != 1 {
		t.Fatalf("dialogue calls = %d, want 1", dlg.calls())
	}
}

// A recorded failure message is truncated to the remaining budget
// on retention, and the first response returns the same bounded
// diagnostic as a same-ID retry: the live error no longer keeps
// the full message. White-box: recordFailure is fed a long error
// directly.
func TestDialogueRecordedFailureMessageTruncated(t *testing.T) {
	svc, _, _, _ := testService(t, Config{MaxSessionRecordBytes: 300})
	res := mustStart(t, svc, "work_1", "rev_1")
	sess, status := svc.lookup(res.SessionID)
	if status != lookupOK {
		t.Fatalf("lookup status = %v, want ok", status)
	}
	sess.mu.Lock()
	sess.records["r-1"] = &requestRecord{kind: requestKindDialogue, requestID: "r-1", payload: dialoguePayload(SendMessageRequest{RequestID: "r-1", ExpectedStateSequence: 0, Input: "hello"})}
	sess.mu.Unlock()
	long := errors.New(strings.Repeat("y", 2000))
	bounded := svc.recordFailure(sess, "r-1", long)
	sess.mu.Lock()
	rec := sess.records["r-1"]
	used := sess.recordBytes
	sess.mu.Unlock()
	if rec == nil || rec.err == nil {
		t.Fatal("the failure must be recorded")
	}
	if len(rec.err.Message) >= 2000 {
		t.Fatalf("retained message = %d bytes, want it truncated", len(rec.err.Message))
	}
	if used > 300 {
		t.Fatalf("recorded bytes = %d, want within the 300 byte budget", used)
	}
	if !strings.HasSuffix(rec.err.Message, "…(truncated)") {
		t.Fatalf("retained message = %q, want the truncation marker", rec.err.Message)
	}
	// The first response carries the same bounded diagnostic as
	// the stored record, not the full input message.
	if bounded == nil || bounded.Message != rec.err.Message || bounded.Code != rec.err.Code || bounded.Phase != rec.err.Phase {
		t.Fatalf("returned error = %+v, want the stored bounded diagnostic %+v", bounded, rec.err)
	}
}

// An uncertain turn fits the admission reservation exactly: the
// reservation covers the larger uncertain fallback, so the stored
// record never exceeds the budget, and the first response carries
// the same fixed bounded diagnostic as the replay.
func TestDialogueUncertainFitsReservedBudget(t *testing.T) {
	req := SendMessageRequest{RequestID: "u-1", ExpectedStateSequence: 0, Input: "hi"}
	budget := minimalOutcomeBytes(requestKindDialogue, req.RequestID, dialoguePayload(req))
	svc, _, dlg, _ := testService(t, Config{MaxSessionRecordBytes: budget})
	res := mustStart(t, svc, "work_1", "rev_1")
	dlg.mu.Lock()
	dlg.sendErr = errCandidate(CodeOutcomeUnavailable, "run outcome unknown")
	dlg.mu.Unlock()
	_, firstErr := svc.SendMessage(context.Background(), res.SessionID, req)
	if !hasCode(firstErr, CodeOutcomeUnavailable) {
		t.Fatalf("first err = %v, want outcome_unavailable", firstErr)
	}
	if got := firstErr.(*RuntimeError).Message; got != uncertainOutcomeError().Message {
		t.Fatalf("first message = %q, want the fixed bounded diagnostic %q", got, uncertainOutcomeError().Message)
	}
	if strings.HasSuffix(firstErr.(*RuntimeError).Message, "…(truncated)") {
		t.Fatalf("first message = %q, want it untruncated at the exact reservation", firstErr.(*RuntimeError).Message)
	}
	sess, status := svc.lookup(res.SessionID)
	if status != lookupOK {
		t.Fatalf("lookup status = %v, want ok", status)
	}
	sess.mu.Lock()
	used := sess.recordBytes
	rec := sess.records["u-1"]
	sess.mu.Unlock()
	if used > budget {
		t.Fatalf("stored record bytes = %d, budget = %d", used, budget)
	}
	if rec == nil || rec.err == nil || rec.err.Message != firstErr.(*RuntimeError).Message {
		t.Fatalf("stored record = %+v, want the same bounded diagnostic as the first response", rec)
	}
	_, retryErr := svc.SendMessage(context.Background(), res.SessionID, req)
	if !hasCode(retryErr, CodeOutcomeUnavailable) {
		t.Fatalf("retry err = %v, want the recorded outcome_unavailable", retryErr)
	}
	if retryErr.(*RuntimeError).Message != firstErr.(*RuntimeError).Message {
		t.Fatalf("retry message = %q, want %q", retryErr.(*RuntimeError).Message, firstErr.(*RuntimeError).Message)
	}
	if dlg.calls() != 1 {
		t.Fatalf("dialogue calls = %d, want 1 (never re-executed)", dlg.calls())
	}
}

// A confirmed failure with a long provider message returns the
// same bounded diagnostic on the first response and on replay.
func TestDialogueFailureSameBoundedDiagnostic(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{MaxSessionRecordBytes: 512})
	res := mustStart(t, svc, "work_1", "rev_1")
	dlg.mu.Lock()
	dlg.sendErr = errCandidate(CodeModelFailed, "%s", strings.Repeat("z", 2000))
	dlg.mu.Unlock()
	req := SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"}
	_, firstErr := svc.SendMessage(context.Background(), res.SessionID, req)
	if !hasCode(firstErr, CodeModelFailed) {
		t.Fatalf("first err = %v, want model_failed", firstErr)
	}
	_, retryErr := svc.SendMessage(context.Background(), res.SessionID, req)
	if !hasCode(retryErr, CodeModelFailed) {
		t.Fatalf("retry err = %v, want the recorded model_failed", retryErr)
	}
	first := firstErr.(*RuntimeError)
	retry := retryErr.(*RuntimeError)
	if first.Message != retry.Message || first.Code != retry.Code || first.Phase != retry.Phase {
		t.Fatalf("first = %+v, retry = %+v, want the same bounded diagnostic", first, retry)
	}
	if !strings.HasSuffix(first.Message, "…(truncated)") {
		t.Fatalf("first message = %q, want the truncation marker", first.Message)
	}
	if dlg.calls() != 1 {
		t.Fatalf("dialogue calls = %d, want 1 (never re-executed)", dlg.calls())
	}
}

// T07: the Run that produced a reply is correlation metadata on
// the result and the reply, and a replay carries the original
// RunID. The fake returns a fixed RunID so the retained replay
// path is exercised.
func TestDialogueRunIDRetainedAndReplayed(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	dlg.mu.Lock()
	dlg.replyRunID = "run-abc"
	dlg.mu.Unlock()
	req := SendMessageRequest{RequestID: "d-1", Input: "hello"}
	first := mustSend(t, svc, res.SessionID, req)
	if first.RunID != "run-abc" {
		t.Fatalf("result RunID = %q, want %q", first.RunID, "run-abc")
	}
	if first.Reply == nil || first.Reply.RunID != "run-abc" {
		t.Fatalf("reply = %+v, want RunID %q", first.Reply, "run-abc")
	}
	second := mustSend(t, svc, res.SessionID, req)
	if !second.Replayed {
		t.Fatal("second send is not a replay, want the retained outcome")
	}
	if second.RunID != "run-abc" {
		t.Fatalf("replay RunID = %q, want %q", second.RunID, "run-abc")
	}
	if second.Reply == nil || second.Reply.RunID != "run-abc" {
		t.Fatalf("replay reply = %+v, want RunID %q", second.Reply, "run-abc")
	}
	if dlg.calls() != 1 {
		t.Fatalf("dialogue calls = %d, want 1 (replay must not re-invoke)", dlg.calls())
	}
}
