package player

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeReconciler is a deterministic DialogueReconciler. It returns
// the configured terminal outcome per Run, or a non-terminal
// outcome when none is configured; it can also be made to fail.
type fakeReconciler struct {
	mu      sync.Mutex
	results map[string]*ReconciledTurn
	err     error
	calls   int
}

func newFakeReconciler() *fakeReconciler {
	return &fakeReconciler{results: make(map[string]*ReconciledTurn)}
}

func (f *fakeReconciler) ReconcileTurn(ctx context.Context, sessionID, runID string, own bool) (*ReconciledTurn, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	if res, ok := f.results[runID]; ok {
		return res, nil
	}
	return &ReconciledTurn{Terminal: false}, nil
}

func (f *fakeReconciler) set(runID string, res *ReconciledTurn) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.results[runID] = res
}

func (f *fakeReconciler) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// mustUncertainSession starts a session and fences it with one
// uncertain dialogue turn. It returns the play session ID.
func mustUncertainSession(t *testing.T, svc *Service, dlg *fakeDialogue, runID string, own bool) string {
	t.Helper()
	res := mustStart(t, svc, "work_1", "rev_1")
	dlg.mu.Lock()
	dlg.sendErr = &RuntimeError{Code: CodeOutcomeUnavailable, Phase: "candidate", Message: "run outcome unknown", RunID: runID, UncertainOwn: own}
	dlg.mu.Unlock()
	_, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	if !hasCode(err, CodeOutcomeUnavailable) {
		t.Fatalf("SendMessage = %v, want outcome_unavailable", err)
	}
	return res.SessionID
}

func clearDialogueError(dlg *fakeDialogue) {
	dlg.mu.Lock()
	dlg.sendErr = nil
	dlg.mu.Unlock()
}

// An own Run that completed publishes its reply to the turn on a
// same-ID retry, and the fence clears for new operations.
func TestReconcileOwnCompletedPublishesReply(t *testing.T) {
	rec := newFakeReconciler()
	svc, _, dlg, _ := testService(t, Config{Reconciler: rec})
	sessionID := mustUncertainSession(t, svc, dlg, "run-own", true)
	rec.set("run-own", &ReconciledTurn{Terminal: true, Reply: &DialogueReply{Text: "Hello, traveller.", RunID: "run-own"}})

	got, err := svc.SendMessage(context.Background(), sessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	if err != nil {
		t.Fatalf("retry SendMessage = %v, want the reconciled reply", err)
	}
	if got.Reply == nil || got.Reply.Text != "Hello, traveller." || got.Reply.RunID != "run-own" {
		t.Fatalf("reply = %+v, want the reconciled reply", got.Reply)
	}
	if !got.Replayed {
		t.Fatal("replayed = false, want true for the reconciled turn")
	}
	if dlg.calls() != 1 {
		t.Fatalf("dialogue calls = %d, want 1 (never re-executed)", dlg.calls())
	}
	if rec.callCount() != 1 {
		t.Fatalf("reconciler calls = %d, want 1", rec.callCount())
	}
	// The fence cleared: a new turn is admitted.
	clearDialogueError(dlg)
	if _, err := svc.SendMessage(context.Background(), sessionID, SendMessageRequest{RequestID: "d-2", ExpectedStateSequence: 0, Input: "again"}); err != nil {
		t.Fatalf("new SendMessage after reconciliation = %v, want nil", err)
	}
}

// An own Run that failed terminally records the classified failure
// on a same-ID retry, and the fence clears.
func TestReconcileOwnFailedRecordsFailure(t *testing.T) {
	rec := newFakeReconciler()
	svc, _, dlg, _ := testService(t, Config{Reconciler: rec})
	sessionID := mustUncertainSession(t, svc, dlg, "run-own", true)
	rec.set("run-own", &ReconciledTurn{Terminal: true, Err: &RuntimeError{Code: CodeModelTimeout, Phase: "operation", Message: "dialogue turn timed out", RunID: "run-own"}})

	_, err := svc.SendMessage(context.Background(), sessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	if !hasCode(err, CodeModelTimeout) {
		t.Fatalf("retry err = %v, want model_timeout", err)
	}
	if err.(*RuntimeError).RunID != "run-own" {
		t.Fatalf("retry RunID = %q, want run-own", err.(*RuntimeError).RunID)
	}
	clearDialogueError(dlg)
	if _, err := svc.SendMessage(context.Background(), sessionID, SendMessageRequest{RequestID: "d-2", ExpectedStateSequence: 0, Input: "again"}); err != nil {
		t.Fatalf("new SendMessage after reconciliation = %v, want nil", err)
	}
}

// A foreign Run reconciles only to clear the fence: the turn stays
// unanswered and its reply is never attached to it.
func TestReconcileForeignStaysUnanswered(t *testing.T) {
	rec := newFakeReconciler()
	svc, _, dlg, _ := testService(t, Config{Reconciler: rec})
	sessionID := mustUncertainSession(t, svc, dlg, "run-foreign", false)
	rec.set("run-foreign", &ReconciledTurn{Terminal: true})

	_, err := svc.SendMessage(context.Background(), sessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	if !hasCode(err, CodeOutcomeUnavailable) {
		t.Fatalf("retry err = %v, want outcome_unavailable", err)
	}
	if err.(*RuntimeError).UncertainOwn {
		t.Fatal("retry UncertainOwn = true, want false for the foreign turn")
	}
	if dlg.calls() != 1 {
		t.Fatalf("dialogue calls = %d, want 1 (never re-executed)", dlg.calls())
	}
	// The fence cleared, but the record stays an unanswered
	// outcome: it is resolved, not a reply.
	sess, status := svc.lookup(sessionID)
	if status != lookupOK {
		t.Fatalf("lookup status = %v, want ok", status)
	}
	sess.mu.Lock()
	rec1 := sess.records["d-1"]
	uncertain := sess.uncertain
	sess.mu.Unlock()
	if rec1 == nil || rec1.uncertain {
		t.Fatal("record is still uncertain after foreign reconciliation")
	}
	if rec1.err == nil || rec1.err.Code != CodeOutcomeUnavailable {
		t.Fatalf("record err = %+v, want outcome_unavailable", rec1.err)
	}
	if uncertain {
		t.Fatal("session is still fenced after foreign reconciliation")
	}
	// A new turn is admitted.
	clearDialogueError(dlg)
	if _, err := svc.SendMessage(context.Background(), sessionID, SendMessageRequest{RequestID: "d-2", ExpectedStateSequence: 0, Input: "again"}); err != nil {
		t.Fatalf("new SendMessage after reconciliation = %v, want nil", err)
	}
}

// A still-active Run keeps the fence: both the retry and a new
// turn report the recorded outcome.
func TestReconcileNonTerminalKeepsFence(t *testing.T) {
	rec := newFakeReconciler()
	svc, _, dlg, _ := testService(t, Config{Reconciler: rec})
	sessionID := mustUncertainSession(t, svc, dlg, "run-own", true)

	_, err := svc.SendMessage(context.Background(), sessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	if !hasCode(err, CodeOutcomeUnavailable) {
		t.Fatalf("retry err = %v, want outcome_unavailable", err)
	}
	if err.(*RuntimeError).UncertainOwn != true {
		t.Fatalf("retry UncertainOwn = %v, want true", err.(*RuntimeError).UncertainOwn)
	}
	_, err = svc.SendMessage(context.Background(), sessionID, SendMessageRequest{RequestID: "d-2", ExpectedStateSequence: 0, Input: "again"})
	if !hasCode(err, CodeOutcomeUnavailable) {
		t.Fatalf("new SendMessage err = %v, want outcome_unavailable", err)
	}
	if rec.callCount() != 2 {
		t.Fatalf("reconciler calls = %d, want 2 (one per attempt)", rec.callCount())
	}
}

// A reconciler failure keeps the fence and reports the recorded
// outcome, never the store error.
func TestReconcileErrorKeepsFence(t *testing.T) {
	rec := newFakeReconciler()
	rec.err = errors.New("store unavailable")
	svc, _, dlg, _ := testService(t, Config{Reconciler: rec})
	sessionID := mustUncertainSession(t, svc, dlg, "run-own", true)

	_, err := svc.SendMessage(context.Background(), sessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	if !hasCode(err, CodeOutcomeUnavailable) {
		t.Fatalf("retry err = %v, want outcome_unavailable", err)
	}
	if err.Error() == "store unavailable" {
		t.Fatal("retry surfaced the store error instead of the recorded outcome")
	}
}

// An own reply that does not fit the retained record budget keeps
// the bounded authoritative reference instead of the reply text.
func TestReconcileOwnOverBudgetReplyKeepsReference(t *testing.T) {
	rec := newFakeReconciler()
	svc, _, dlg, _ := testService(t, Config{Reconciler: rec, MaxSessionRecordBytes: 2048})
	sessionID := mustUncertainSession(t, svc, dlg, "run-own", true)
	rec.set("run-own", &ReconciledTurn{Terminal: true, Reply: &DialogueReply{Text: strings.Repeat("x", 4096), RunID: "run-own"}})

	_, err := svc.SendMessage(context.Background(), sessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	if !hasCode(err, CodeCapacityExceeded) {
		t.Fatalf("retry err = %v, want capacity_exceeded", err)
	}
	if err.(*RuntimeError).RunID != "run-own" {
		t.Fatalf("retry RunID = %q, want run-own", err.(*RuntimeError).RunID)
	}
	// The fence cleared: the outcome is final, even though the
	// reply text is not retained.
	clearDialogueError(dlg)
	if _, err := svc.SendMessage(context.Background(), sessionID, SendMessageRequest{RequestID: "d-2", ExpectedStateSequence: 0, Input: "again"}); err != nil {
		t.Fatalf("new SendMessage after reconciliation = %v, want nil", err)
	}
}

// Without a Reconciler the session stays fenced with the recorded
// outcome, like before T10.
func TestReconcileWithoutReconcilerKeepsFence(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	sessionID := mustUncertainSession(t, svc, dlg, "run-own", true)

	_, err := svc.SendMessage(context.Background(), sessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	if !hasCode(err, CodeOutcomeUnavailable) {
		t.Fatalf("retry err = %v, want outcome_unavailable", err)
	}
	if got := err.(*RuntimeError).Message; got != uncertainOutcomeError().Message {
		t.Fatalf("retry message = %q, want the recorded diagnostic %q", got, uncertainOutcomeError().Message)
	}
	_, err = svc.SendMessage(context.Background(), sessionID, SendMessageRequest{RequestID: "d-2", ExpectedStateSequence: 0, Input: "again"})
	if !hasCode(err, CodeOutcomeUnavailable) {
		t.Fatalf("new SendMessage err = %v, want outcome_unavailable", err)
	}
}

// Close reconciles first: a terminal Run lets the close proceed,
// a still-active Run keeps it fenced.
func TestCloseReconcilesUncertainSession(t *testing.T) {
	rec := newFakeReconciler()
	svc, _, dlg, _ := testService(t, Config{Reconciler: rec})
	sessionID := mustUncertainSession(t, svc, dlg, "run-own", true)
	rec.set("run-own", &ReconciledTurn{Terminal: true, Reply: &DialogueReply{Text: "Hello, traveller.", RunID: "run-own"}})

	if err := svc.Close(context.Background(), sessionID); err != nil {
		t.Fatalf("Close = %v, want nil after terminal reconciliation", err)
	}
	if _, status := svc.lookup(sessionID); status != lookupNotFound {
		t.Fatalf("lookup status = %v, want not found after close", status)
	}
}

func TestCloseKeepsFenceWhenRunActive(t *testing.T) {
	rec := newFakeReconciler()
	svc, _, dlg, _ := testService(t, Config{Reconciler: rec})
	sessionID := mustUncertainSession(t, svc, dlg, "run-own", true)

	if err := svc.Close(context.Background(), sessionID); !hasCode(err, CodeOutcomeUnavailable) {
		t.Fatalf("Close = %v, want outcome_unavailable", err)
	}
	if _, status := svc.lookup(sessionID); status != lookupOK {
		t.Fatalf("lookup status = %v, want ok while fenced", status)
	}
}

// ExpireIdle reconciles first: a terminal Run lets the idle
// session expire, a still-active Run skips it.
func TestExpireIdleReconcilesUncertainSession(t *testing.T) {
	rec := newFakeReconciler()
	svc, _, dlg, clock := testService(t, Config{Reconciler: rec})
	sessionID := mustUncertainSession(t, svc, dlg, "run-own", true)
	rec.set("run-own", &ReconciledTurn{Terminal: true, Reply: &DialogueReply{Text: "Hello, traveller.", RunID: "run-own"}})
	clock.Advance(31 * time.Minute)

	if failed := svc.ExpireIdle(context.Background()); len(failed) != 0 {
		t.Fatalf("ExpireIdle failed = %v, want none", failed)
	}
	if _, status := svc.lookup(sessionID); status != lookupNotFound {
		t.Fatalf("lookup status = %v, want not found after expiry", status)
	}
}

func TestExpireIdleSkipsActiveUncertainSession(t *testing.T) {
	rec := newFakeReconciler()
	svc, _, dlg, clock := testService(t, Config{Reconciler: rec})
	sessionID := mustUncertainSession(t, svc, dlg, "run-own", true)
	clock.Advance(31 * time.Minute)

	if failed := svc.ExpireIdle(context.Background()); len(failed) != 0 {
		t.Fatalf("ExpireIdle failed = %v, want none", failed)
	}
	if _, status := svc.lookup(sessionID); status != lookupOK {
		t.Fatalf("lookup status = %v, want ok while the Run is active", status)
	}
}

// An unrelated already-recorded dialogue outcome replays while
// the session is fenced by another request's unresolved Run:
// the replay/conflict lookup precedes the unresolved fence.
// (Review #41 finding 3 reproduction: the fence was checked
// first, so a recorded outcome could not replay while fenced.)
func TestReconcileFencedSessionReplaysRecordedDialogue(t *testing.T) {
	rec := newFakeReconciler()
	svc, _, dlg, _ := testService(t, Config{Reconciler: rec})
	res := mustStart(t, svc, "work_1", "rev_1")
	dlg.mu.Lock()
	dlg.replyRunID = "run-2"
	dlg.mu.Unlock()
	mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-2", ExpectedStateSequence: 0, Input: "hello"})
	// Fence the session with an uncertain turn on another
	// request ID. The reconciler never resolves it.
	dlg.mu.Lock()
	dlg.sendErr = &RuntimeError{Code: CodeOutcomeUnavailable, Phase: "candidate", Message: "run outcome unknown", RunID: "run-own", UncertainOwn: true}
	dlg.mu.Unlock()
	if _, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"}); !hasCode(err, CodeOutcomeUnavailable) {
		t.Fatalf("fencing SendMessage = %v, want outcome_unavailable", err)
	}
	got, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-2", ExpectedStateSequence: 0, Input: "hello"})
	if err != nil {
		t.Fatalf("retry SendMessage = %v, want the recorded reply", err)
	}
	if !got.Replayed || got.Reply == nil || got.Reply.Text != "Hello, traveller." || got.RunID != "run-2" {
		t.Fatalf("retry = %+v, want the recorded run-2 reply replayed", got)
	}
	if dlg.calls() != 2 {
		t.Fatalf("dialogue calls = %d, want 2 (the replay made no model call)", dlg.calls())
	}
}

// The same early replay holds for actions: a recorded action
// replays while the session is fenced by an unresolved dialogue
// turn.
func TestReconcileFencedSessionReplaysRecordedAction(t *testing.T) {
	rec := newFakeReconciler()
	svc, _, dlg, _ := testService(t, Config{Reconciler: rec})
	res := mustStart(t, svc, "work_1", "rev_1")
	mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	mustActivate(t, svc, res.SessionID, returnReq(1, "a-2"))
	dlg.mu.Lock()
	dlg.sendErr = &RuntimeError{Code: CodeOutcomeUnavailable, Phase: "candidate", Message: "run outcome unknown", RunID: "run-own", UncertainOwn: true}
	dlg.mu.Unlock()
	if _, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 2, Input: "hello"}); !hasCode(err, CodeOutcomeUnavailable) {
		t.Fatalf("fencing SendMessage = %v, want outcome_unavailable", err)
	}
	got, err := svc.Activate(context.Background(), res.SessionID, visitReq(0, "a-1"))
	if err != nil {
		t.Fatalf("retry Activate = %v, want the recorded action", err)
	}
	if !got.Replayed {
		t.Fatal("replayed = false, want true for the recorded action")
	}
}
