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
	_, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", Input: "hello"})
	if !hasCode(err, CodeModelFailed) {
		t.Fatalf("err = %v, want model_failed", err)
	}
	_, err = svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", Input: "hello"})
	if !hasCode(err, CodeModelFailed) {
		t.Fatalf("retry err = %v, want the recorded model_failed", err)
	}
	if dlg.calls() != 1 {
		t.Fatalf("dialogue calls = %d, want 1 (no blind retry)", dlg.calls())
	}
	dlg.mu.Lock()
	dlg.sendErr = nil
	dlg.mu.Unlock()
	mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-2", Input: "hello"})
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
	got := mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-1", Input: "thanks"})
	if got.Snapshot.CurrentPageID != "chat" || got.Snapshot.StateSequence != 3 {
		t.Fatalf("snapshot = %+v, want chat/sequence 3", got.Snapshot)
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
