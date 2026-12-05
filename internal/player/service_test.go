package player

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/rynvaro/loreframe/internal/work"
)

// P-01: start at an exact revision with the entry page and
// defaults.
func TestStartAtExactRevision(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	if res.SessionID == "" || res.DialogueSessionID == "" {
		t.Fatal("session IDs must not be empty")
	}
	if res.SessionID == res.DialogueSessionID {
		t.Fatal("play and dialogue session IDs must differ")
	}
	if res.WorkID != "work_1" || res.RevisionID != "rev_1" {
		t.Fatalf("identity = %s/%s, want work_1/rev_1", res.WorkID, res.RevisionID)
	}
	if res.State.CurrentPageID != "chat" || res.State.StateSequence != 0 {
		t.Fatalf("initial state = %+v, want page chat sequence 0", res.State)
	}
	want := map[string]any{
		"parcelDelivered": false,
	}
	for k, v := range want {
		if res.State.Values[k] != v {
			t.Errorf("value %s = %v (%T), want %v (%T)", k, res.State.Values[k], res.State.Values[k], v, v)
		}
	}
	if res.View == nil || res.View.Page.ID != "chat" || res.View.StateSequence != 0 {
		t.Fatalf("initial view = %+v, want chat page at sequence 0", res.View)
	}
	snap := mustInspect(t, svc, res.SessionID)
	if snap.State.CurrentPageID != "chat" || snap.Busy {
		t.Fatalf("inspect = %+v, want chat and not busy", snap.State)
	}
}

func TestStartUnknownRevision(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	_, err := svc.Start(context.Background(), "work_1", "rev_missing")
	if !hasCode(err, CodeRevisionNotFound) || !hasPhase(err, work.PhaseRequest) {
		t.Fatalf("err = %v, want revision_not_found in request phase", err)
	}
	_, err = svc.Start(context.Background(), "", "rev_1")
	if !hasCode(err, CodeInvalidInput) {
		t.Fatalf("err = %v, want invalid_input for an empty workId", err)
	}
}

func TestStartInvalidDefinition(t *testing.T) {
	svc, reader, _, _ := testService(t, Config{})
	fix := loadFixture(t)
	bad := *fix.def
	bad.EntryPageID = "no_such_page"
	reader.put(&Revision{WorkID: "work_1", RevisionID: "rev_bad", Definition: &bad})
	_, err := svc.Start(context.Background(), "work_1", "rev_bad")
	var ve *work.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("err = %v, want a work validation error", err)
	}
}

// P-02: independent sessions are isolated in state, events and IDs.
func TestSessionIsolation(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	a := mustStart(t, svc, "work_1", "rev_1")
	b := mustStart(t, svc, "work_1", "rev_1")
	if a.SessionID == b.SessionID || a.DialogueSessionID == b.DialogueSessionID {
		t.Fatal("sessions must have distinct play and dialogue IDs")
	}
	mustActivate(t, svc, a.SessionID, ActivateRequest{PageID: "chat", ElementID: "visit", ExpectedStateSequence: 0, RequestID: "a-1"})
	// A navigated to the shop; B is untouched.
	if got := mustInspect(t, svc, a.SessionID); got.State.CurrentPageID != "shop" || got.State.StateSequence != 1 || got.EventCount != 1 {
		t.Fatalf("session A = %+v, want shop sequence 1 with 1 event", got.State)
	}
	if got := mustInspect(t, svc, b.SessionID); got.State.CurrentPageID != "chat" || got.State.StateSequence != 0 || got.EventCount != 0 {
		t.Fatalf("session B = %+v, want chat sequence 0 with 0 events", got.State)
	}
}

// P-03: a later work revision does not affect active play.
func TestLaterRevisionDoesNotAffectActivePlay(t *testing.T) {
	svc, reader, _, _ := testService(t, Config{})
	fix := loadFixture(t)
	def2 := *fix.def
	def2.Title = "The Quiet Bookshop (revised)"
	vars := make(map[string]work.Variable, len(fix.def.Variables))
	for k, v := range fix.def.Variables {
		vars[k] = v
	}
	vars["parcelDelivered"] = work.Variable{Type: work.VarBoolean, Default: json.RawMessage(`true`)}
	def2.Variables = vars
	if err := work.Validate(&def2, fix.catalog); err != nil {
		t.Fatalf("rev_2 definition: %v", err)
	}
	reader.put(&Revision{WorkID: "work_1", RevisionID: "rev_2", Definition: &def2})

	a := mustStart(t, svc, "work_1", "rev_1")
	b := mustStart(t, svc, "work_1", "rev_2")
	if got := mustInspect(t, svc, a.SessionID); got.State.Values["parcelDelivered"] != false {
		t.Fatalf("session A parcelDelivered = %v, want false (rev_1)", got.State.Values["parcelDelivered"])
	}
	if got := mustInspect(t, svc, b.SessionID); got.State.Values["parcelDelivered"] != true {
		t.Fatalf("session B parcelDelivered = %v, want true (rev_2)", got.State.Values["parcelDelivered"])
	}
	if got := mustInspect(t, svc, a.SessionID); got.View.Page.Title != "Messages" {
		t.Fatalf("session A view title = %q, want the rev_1 page", got.View.Page.Title)
	}
}

// P-17: explicit close rejects later operations and never
// resurrects the session.
func TestCloseRejectsLaterOps(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	if err := svc.Close(context.Background(), res.SessionID); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := dlg.closed; len(got) != 1 || got[0] != res.DialogueSessionID {
		t.Fatalf("closed dialogue sessions = %v, want [%s]", got, res.DialogueSessionID)
	}
	_, err := svc.Activate(context.Background(), res.SessionID, ActivateRequest{PageID: "chat", ElementID: "visit", ExpectedStateSequence: 0, RequestID: "x"})
	if !hasCode(err, CodeSessionNotFound) {
		t.Fatalf("Activate after close = %v, want session_not_found", err)
	}
	_, err = svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "x", Input: "hi"})
	if !hasCode(err, CodeSessionNotFound) {
		t.Fatalf("SendMessage after close = %v, want session_not_found", err)
	}
	_, err = svc.Inspect(context.Background(), res.SessionID)
	if !hasCode(err, CodeSessionNotFound) {
		t.Fatalf("Inspect after close = %v, want session_not_found", err)
	}
	if err := svc.Close(context.Background(), res.SessionID); !hasCode(err, CodeSessionNotFound) {
		t.Fatalf("second Close = %v, want session_not_found", err)
	}
}

// P-17: close while an operation is active returns busy without
// changing admission.
func TestCloseWhileActiveReturnsBusy(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	dlg.mu.Lock()
	dlg.blockSend = make(chan struct{})
	dlg.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		_, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", Input: "hello"})
		done <- err
	}()
	// Wait until the turn is admitted and blocked inside the fake.
	deadline := time.Now().Add(2 * time.Second)
	for {
		dlg.mu.Lock()
		blocked := dlg.sendCalls == 1
		dlg.mu.Unlock()
		if blocked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("turn was not admitted")
		}
		time.Sleep(time.Millisecond)
	}
	if err := svc.Close(context.Background(), res.SessionID); !hasCode(err, CodeBusy) {
		t.Fatalf("Close while active = %v, want busy", err)
	}
	// The session is unchanged by the refused close.
	if got := mustInspect(t, svc, res.SessionID); !got.Busy {
		t.Fatal("session should report busy while the turn is in flight")
	}
	dlg.mu.Lock()
	close(dlg.blockSend)
	dlg.mu.Unlock()
	if err := <-done; err != nil {
		t.Fatalf("turn: %v", err)
	}
	if err := svc.Close(context.Background(), res.SessionID); err != nil {
		t.Fatalf("Close after the turn: %v", err)
	}
}

// P-17: idle expiration reclaims idle sessions, never an active
// operation, and reports expiry when distinguishable.
func TestIdleExpiry(t *testing.T) {
	svc, _, _, clock := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	clock.Advance(DefaultIdleTimeout + time.Minute)
	_, err := svc.Inspect(context.Background(), res.SessionID)
	if !hasCode(err, CodeSessionExpired) {
		t.Fatalf("Inspect after idle = %v, want session_expired", err)
	}
	// The lazy expiry reclaimed the session: later operations find
	// nothing, without resurrection.
	_, err = svc.Activate(context.Background(), res.SessionID, ActivateRequest{PageID: "chat", ElementID: "visit", ExpectedStateSequence: 0, RequestID: "x"})
	if !hasCode(err, CodeSessionNotFound) {
		t.Fatalf("Activate after expiry = %v, want session_not_found", err)
	}
}

func TestExpireIdleSweep(t *testing.T) {
	svc, _, _, clock := testService(t, Config{})
	a := mustStart(t, svc, "work_1", "rev_1")
	b := mustStart(t, svc, "work_1", "rev_1")
	clock.Advance(10 * time.Minute)
	// B stays active: an action refreshes its activity.
	mustActivate(t, svc, b.SessionID, ActivateRequest{PageID: "chat", ElementID: "visit", ExpectedStateSequence: 0, RequestID: "b-1"})
	clock.Advance(25 * time.Minute)
	// A has been idle for 35 minutes; B for 25 minutes.
	if failed := svc.ExpireIdle(context.Background()); len(failed) != 0 {
		t.Fatalf("ExpireIdle failures = %v, want none", failed)
	}
	if _, err := svc.Inspect(context.Background(), a.SessionID); !hasCode(err, CodeSessionNotFound) {
		t.Fatalf("expired session A = %v, want session_not_found", err)
	}
	if got := mustInspect(t, svc, b.SessionID); got.State.CurrentPageID != "shop" {
		t.Fatalf("session B = %+v, want the shop page (still active)", got.State)
	}
}

func TestExpireIdleSkipsActiveOperation(t *testing.T) {
	svc, _, dlg, clock := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	dlg.mu.Lock()
	dlg.blockSend = make(chan struct{})
	dlg.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		_, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", Input: "hello"})
		done <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		dlg.mu.Lock()
		blocked := dlg.sendCalls == 1
		dlg.mu.Unlock()
		if blocked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("turn was not admitted")
		}
		time.Sleep(time.Millisecond)
	}
	clock.Advance(DefaultIdleTimeout + time.Hour)
	if failed := svc.ExpireIdle(context.Background()); len(failed) != 0 {
		t.Fatalf("ExpireIdle failures = %v, want none", failed)
	}
	// The active turn kept the session alive.
	if got := mustInspect(t, svc, res.SessionID); !got.Busy {
		t.Fatal("session should still be active and busy")
	}
	dlg.mu.Lock()
	close(dlg.blockSend)
	dlg.mu.Unlock()
	if err := <-done; err != nil {
		t.Fatalf("turn: %v", err)
	}
	// The turn refreshed activity, so the session survives one
	// more sweep right after completion.
	if failed := svc.ExpireIdle(context.Background()); len(failed) != 0 {
		t.Fatalf("ExpireIdle failures = %v, want none", failed)
	}
	if got := mustInspect(t, svc, res.SessionID); got.Busy {
		t.Fatal("session should be idle and not busy after the turn")
	}
}

// P-17: a cleanup failure fences admission; only a close retry is
// admitted, and it succeeds once the failure clears.
func TestCleanupFailureFences(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	dlg.mu.Lock()
	dlg.closeErr = errors.New("dialogue store unavailable")
	dlg.mu.Unlock()
	if err := svc.Close(context.Background(), res.SessionID); !hasCode(err, CodeCleanupFailed) {
		t.Fatalf("Close with failing cleanup = %v, want cleanup_failed", err)
	}
	_, err := svc.Activate(context.Background(), res.SessionID, ActivateRequest{PageID: "chat", ElementID: "visit", ExpectedStateSequence: 0, RequestID: "x"})
	if !hasCode(err, CodeSessionClosed) {
		t.Fatalf("Activate on a fenced session = %v, want session_closed", err)
	}
	_, err = svc.Inspect(context.Background(), res.SessionID)
	if !hasCode(err, CodeSessionClosed) {
		t.Fatalf("Inspect on a fenced session = %v, want session_closed", err)
	}
	dlg.mu.Lock()
	dlg.closeErr = nil
	dlg.mu.Unlock()
	if err := svc.Close(context.Background(), res.SessionID); err != nil {
		t.Fatalf("Close retry: %v", err)
	}
	if _, err := svc.Inspect(context.Background(), res.SessionID); !hasCode(err, CodeSessionNotFound) {
		t.Fatalf("Inspect after successful close retry = %v, want session_not_found", err)
	}
	// ExpireIdle retries fenced cleanups as well.
	res2 := mustStart(t, svc, "work_1", "rev_1")
	dlg.mu.Lock()
	dlg.closeErr = errors.New("dialogue store unavailable")
	dlg.mu.Unlock()
	if err := svc.Close(context.Background(), res2.SessionID); !hasCode(err, CodeCleanupFailed) {
		t.Fatalf("Close with failing cleanup = %v, want cleanup_failed", err)
	}
	dlg.mu.Lock()
	dlg.closeErr = nil
	dlg.mu.Unlock()
	if failed := svc.ExpireIdle(context.Background()); len(failed) != 0 {
		t.Fatalf("ExpireIdle failures = %v, want none after the failure clears", failed)
	}
	if _, err := svc.Inspect(context.Background(), res2.SessionID); !hasCode(err, CodeSessionNotFound) {
		t.Fatalf("Inspect after ExpireIdle retry = %v, want session_not_found", err)
	}
}

// P-17: session capacity is a clear error, never a silent eviction.
func TestSessionCapacity(t *testing.T) {
	svc, _, _, _ := testService(t, Config{MaxSessions: 2})
	mustStart(t, svc, "work_1", "rev_1")
	mustStart(t, svc, "work_1", "rev_1")
	_, err := svc.Start(context.Background(), "work_1", "rev_1")
	if !hasCode(err, CodeCapacityExceeded) {
		t.Fatalf("third Start = %v, want capacity_exceeded", err)
	}
	// A fenced session still counts against capacity: closing a
	// session frees exactly one slot.
	svc2, _, dlg2, _ := testService(t, Config{MaxSessions: 1})
	first := mustStart(t, svc2, "work_1", "rev_1")
	dlg2.mu.Lock()
	dlg2.closeErr = errors.New("dialogue store unavailable")
	dlg2.mu.Unlock()
	if err := svc2.Close(context.Background(), first.SessionID); !hasCode(err, CodeCleanupFailed) {
		t.Fatalf("Close with failing cleanup = %v, want cleanup_failed", err)
	}
	if _, err := svc2.Start(context.Background(), "work_1", "rev_1"); !hasCode(err, CodeCapacityExceeded) {
		t.Fatalf("Start while fenced = %v, want capacity_exceeded", err)
	}
	dlg2.mu.Lock()
	dlg2.closeErr = nil
	dlg2.mu.Unlock()
	if err := svc2.Close(context.Background(), first.SessionID); err != nil {
		t.Fatalf("Close retry: %v", err)
	}
	mustStart(t, svc2, "work_1", "rev_1")
}
