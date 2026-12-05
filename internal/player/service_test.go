package player

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/rynvaro/loreframe/internal/admission"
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
	_, err := svc.Start(context.Background(), StartRequest{WorkID: "work_1", RevisionID: "rev_missing", RequestID: "start-missing"})
	if !hasCode(err, CodeRevisionNotFound) || !hasPhase(err, work.PhaseRequest) {
		t.Fatalf("err = %v, want revision_not_found in request phase", err)
	}
	_, err = svc.Start(context.Background(), StartRequest{WorkID: "", RevisionID: "rev_1", RequestID: "start-empty"})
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
	_, err := svc.Start(context.Background(), StartRequest{WorkID: "work_1", RevisionID: "rev_bad", RequestID: "start-bad"})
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
	_, err = svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "x", ExpectedStateSequence: 0, Input: "hi"})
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
		_, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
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
		_, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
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
	_, err := svc.Start(context.Background(), StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "start-cap-3"})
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
	if _, err := svc2.Start(context.Background(), StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "start-fenced"}); !hasCode(err, CodeCapacityExceeded) {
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

// D7 section 4: creation is idempotent within the bounded
// process-local record. The same request ID with the same scope
// replays the original session; a different scope conflicts; after
// close the record reports the closed outcome, never resurrecting
// the session.
func TestStartCreationReplayAndConflict(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	first, err := svc.Start(context.Background(), StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "create-1"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	replayed, err := svc.Start(context.Background(), StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "create-1"})
	if err != nil {
		t.Fatalf("replay Start: %v", err)
	}
	if replayed.SessionID != first.SessionID || replayed.DialogueSessionID != first.DialogueSessionID {
		t.Fatalf("replayed = %+v, want the original session identities", replayed)
	}
	if replayed.State.CurrentPageID != "chat" || replayed.View.Page.ID != "chat" {
		t.Fatalf("replayed = %+v, want the original initial state and view", replayed)
	}
	// The replay does not consume capacity: a second distinct
	// session still fits in a capacity-2 service.
	svc2, _, _, _ := testService(t, Config{MaxSessions: 2})
	if _, err := svc2.Start(context.Background(), StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "create-1"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := svc2.Start(context.Background(), StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "create-1"}); err != nil {
		t.Fatalf("replay Start: %v", err)
	}
	if _, err := svc2.Start(context.Background(), StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "create-2"}); err != nil {
		t.Fatalf("second session Start: %v", err)
	}
	// The same ID with a different revision conflicts.
	if _, err := svc.Start(context.Background(), StartRequest{WorkID: "work_1", RevisionID: "rev_2", RequestID: "create-1"}); !hasCode(err, CodeIdempotencyConflict) {
		t.Fatalf("conflicting Start = %v, want idempotency_conflict", err)
	}
	// After close, the retained record reports the closed outcome.
	if err := svc.Close(context.Background(), first.SessionID); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := svc.Start(context.Background(), StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "create-1"}); !hasCode(err, CodeSessionClosed) {
		t.Fatalf("replay after close = %v, want session_closed", err)
	}
}

// Creation request identity is required and bounded.
func TestStartRequestIDValidation(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	if _, err := svc.Start(context.Background(), StartRequest{WorkID: "work_1", RevisionID: "rev_1"}); !hasCode(err, CodeInvalidInput) {
		t.Fatalf("Start without requestId = %v, want invalid_input", err)
	}
	long := make([]byte, MaxRequestIDLength+1)
	for i := range long {
		long[i] = 'x'
	}
	if _, err := svc.Start(context.Background(), StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: string(long)}); !hasCode(err, CodeInvalidInput) {
		t.Fatalf("Start with an oversize requestId = %v, want invalid_input", err)
	}
}

// Start validates the exact revision identity the reader returns.
func TestStartRevisionIdentityMismatch(t *testing.T) {
	fix := loadFixture(t)
	reader := &mismatchedRevisionReader{rev: &Revision{WorkID: "work_2", RevisionID: "rev_1", Definition: fix.def}}
	svc, err := NewService(reader, Config{Clock: newFakeClock().Now, Catalog: fix.catalog, Dialogue: newFakeDialogue()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if _, err := svc.Start(context.Background(), StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "start-mismatch"}); !hasCode(err, CodeExecutionFailed) {
		t.Fatalf("Start with a mismatched revision = %v, want execution_failed", err)
	}
}

// mismatchedRevisionReader always returns the same revision
// regardless of the requested identity.
type mismatchedRevisionReader struct {
	rev *Revision
}

func (r *mismatchedRevisionReader) ReadRevision(ctx context.Context, workID, revisionID string) (*Revision, error) {
	return r.rev, nil
}

// Session ID allocation fails closed on collision: no silent reuse
// and no time-based fallback. The allocator hands out one distinct
// pair, then keeps returning the already-used play ID.
func TestSessionIDCollisionFailsClosed(t *testing.T) {
	fix := loadFixture(t)
	reader := newFakeRevisionReader()
	reader.put(&Revision{WorkID: "work_1", RevisionID: "rev_1", Definition: fix.def})
	var calls int
	var idMu sync.Mutex
	svc, err := NewService(reader, Config{
		Clock:    newFakeClock().Now,
		Catalog:  fix.catalog,
		Dialogue: newFakeDialogue(),
		NewSessionID: func() (string, error) {
			idMu.Lock()
			defer idMu.Unlock()
			calls++
			switch calls {
			case 1:
				return "play-1", nil
			case 2:
				return "dlg-1", nil
			default:
				return "play-1", nil
			}
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if _, err := svc.Start(context.Background(), StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "start-1"}); err != nil {
		t.Fatalf("first Start: %v", err)
	}
	if _, err := svc.Start(context.Background(), StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "start-2"}); !hasCode(err, CodeExecutionFailed) {
		t.Fatalf("second Start with a colliding ID = %v, want execution_failed", err)
	}
}

// A failing ID allocator fails Start instead of minting a
// time-based ID.
func TestSessionIDAllocationErrorFailsStart(t *testing.T) {
	fix := loadFixture(t)
	reader := newFakeRevisionReader()
	reader.put(&Revision{WorkID: "work_1", RevisionID: "rev_1", Definition: fix.def})
	svc, err := NewService(reader, Config{
		Clock:        newFakeClock().Now,
		Catalog:      fix.catalog,
		Dialogue:     newFakeDialogue(),
		NewSessionID: func() (string, error) { return "", errors.New("rand unavailable") },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if _, err := svc.Start(context.Background(), StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "start-1"}); !hasCode(err, CodeExecutionFailed) {
		t.Fatalf("Start with a failing allocator = %v, want execution_failed", err)
	}
}

// Inspect during a blocked cleanup reports session_closed, never a
// busy view for a closing session.
func TestInspectDuringBlockedCleanup(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	dlg.mu.Lock()
	dlg.blockClose = make(chan struct{})
	dlg.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- svc.Close(context.Background(), res.SessionID) }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		dlg.mu.Lock()
		blocked := dlg.closeCalls == 1
		dlg.mu.Unlock()
		if blocked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("cleanup was not entered")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := svc.Inspect(context.Background(), res.SessionID); !hasCode(err, CodeSessionClosed) {
		t.Fatalf("Inspect during cleanup = %v, want session_closed", err)
	}
	dlg.mu.Lock()
	close(dlg.blockClose)
	dlg.mu.Unlock()
	if err := <-done; err != nil {
		t.Fatalf("Close: %v", err)
	}
	if dlg.closeCount() != 1 {
		t.Fatalf("close calls = %d, want 1", dlg.closeCount())
	}
	if _, err := svc.Inspect(context.Background(), res.SessionID); !hasCode(err, CodeSessionNotFound) {
		t.Fatalf("Inspect after close = %v, want session_not_found", err)
	}
}

// Concurrent closes: exactly one succeeds, CloseSession runs once,
// and the session is gone afterwards.
func TestConcurrentCloses(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	results := make(chan error, 2)
	go func() { results <- svc.Close(context.Background(), res.SessionID) }()
	go func() { results <- svc.Close(context.Background(), res.SessionID) }()
	errs := []error{<-results, <-results}
	var ok, other int
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case hasCode(err, CodeBusy) || hasCode(err, CodeSessionNotFound):
			other++
		default:
			t.Fatalf("unexpected Close error: %v", err)
		}
	}
	if ok != 1 || other != 1 {
		t.Fatalf("Close results = %v, want exactly one success and one busy/not-found", errs)
	}
	if dlg.closeCount() != 1 {
		t.Fatalf("close calls = %d, want 1", dlg.closeCount())
	}
	if _, err := svc.Inspect(context.Background(), res.SessionID); !hasCode(err, CodeSessionNotFound) {
		t.Fatalf("Inspect after concurrent closes = %v, want session_not_found", err)
	}
}

// White-box stale-pointer interleavings: a concurrent close's
// phase 1 has run (flags set under the session mutex) between
// another goroutine's lookup and gate acquisition. Activate must
// refuse on the flags, with no state change.
func TestActivateOnStalePointerFlags(t *testing.T) {
	cases := []struct {
		name string
		set  func(sess *Session)
		code string
	}{
		{"closed", func(sess *Session) { sess.closed = true }, CodeSessionNotFound},
		{"cleanupFailed", func(sess *Session) { sess.cleanupFailed = true }, CodeSessionClosed},
		{"uncertain", func(sess *Session) { sess.uncertain = true }, CodeOutcomeUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, _, _ := testService(t, Config{})
			res := mustStart(t, svc, "work_1", "rev_1")
			sess, status := svc.lookup(res.SessionID)
			if status != lookupOK {
				t.Fatalf("lookup status = %v, want ok", status)
			}
			sess.mu.Lock()
			tc.set(sess)
			sess.mu.Unlock()
			_, err := svc.Activate(context.Background(), res.SessionID, ActivateRequest{PageID: "chat", ElementID: "visit", ExpectedStateSequence: 0, RequestID: "a-1"})
			if !hasCode(err, tc.code) {
				t.Fatalf("Activate = %v, want %s", err, tc.code)
			}
			if got := svc.sessions[res.SessionID]; got == nil {
				t.Fatal("the session must still be listed after a refused operation")
			}
		})
	}
}

// A live session's creation record is never evicted: with a
// one-slot creation bound, a second creation is rejected with
// capacity_exceeded instead of evicting the live record, and the
// first request still replays. Once the first session closes, its
// dead record may be evicted for the next creation, which ends
// the deduplication promise for the first request ID.
func TestStartCreationLiveRecordNeverEvicted(t *testing.T) {
	svc, _, _, _ := testService(t, Config{MaxCreationRecords: 1, MaxSessions: 3})
	ctx := context.Background()
	first, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "live-a"})
	if err != nil {
		t.Fatalf("Start A: %v", err)
	}
	if _, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "live-b"}); !hasCode(err, CodeCapacityExceeded) {
		t.Fatalf("Start B with a live record in the only slot = %v, want capacity_exceeded", err)
	}
	replayed, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "live-a"})
	if err != nil {
		t.Fatalf("retry A: %v", err)
	}
	if replayed.SessionID != first.SessionID || replayed.DialogueSessionID != first.DialogueSessionID {
		t.Fatalf("retry A = %+v, want a replay of %s", replayed, first.SessionID)
	}
	if err := svc.Close(ctx, first.SessionID); err != nil {
		t.Fatalf("Close A: %v", err)
	}
	if _, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "live-b"}); err != nil {
		t.Fatalf("Start B after A closed: %v", err)
	}
	// The evicted record ends the promise: retrying A is now a
	// new creation, and it is rejected while B's live record
	// holds the only slot.
	if _, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "live-a"}); !hasCode(err, CodeCapacityExceeded) {
		t.Fatalf("retry A while B is live = %v, want capacity_exceeded for the new creation", err)
	}
	// Once B closes, its dead record is evicted and retrying A
	// creates a fresh session instead of replaying the closed one.
	second, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "live-b"})
	if err != nil {
		t.Fatalf("replay B: %v", err)
	}
	if err := svc.Close(ctx, second.SessionID); err != nil {
		t.Fatalf("Close B: %v", err)
	}
	fresh, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "live-a"})
	if err != nil {
		t.Fatalf("retry A after eviction: %v", err)
	}
	if fresh.SessionID == first.SessionID {
		t.Fatalf("retry A after eviction returned the closed session %q", fresh.SessionID)
	}
}

// At the default creation bound, a long-lived first session
// survives enough other start/close cycles to fill the bound and
// its retry still replays it: only removed sessions' records are
// evicted.
func TestStartCreationLiveRecordSurvivesCycles(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	ctx := context.Background()
	first, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "live-first"})
	if err != nil {
		t.Fatalf("Start first: %v", err)
	}
	for i := 0; i < DefaultMaxCreationRecords; i++ {
		res, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "cycle-" + itoa(i)})
		if err != nil {
			t.Fatalf("cycle %d Start: %v", i, err)
		}
		if err := svc.Close(ctx, res.SessionID); err != nil {
			t.Fatalf("cycle %d Close: %v", i, err)
		}
	}
	replayed, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "live-first"})
	if err != nil {
		t.Fatalf("retry first: %v", err)
	}
	if replayed.SessionID != first.SessionID {
		t.Fatalf("retry first created %q, want a replay of %q", replayed.SessionID, first.SessionID)
	}
}

// A creation replay during a blocked cleanup reports
// session_closed, never a successful creation for a fenced
// session.
func TestStartReplayDuringBlockedCleanup(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	ctx := context.Background()
	res, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "replay-blocked"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	dlg.mu.Lock()
	dlg.blockClose = make(chan struct{})
	dlg.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- svc.Close(ctx, res.SessionID) }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		dlg.mu.Lock()
		blocked := dlg.closeCalls == 1
		dlg.mu.Unlock()
		if blocked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("cleanup was not entered")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "replay-blocked"}); !hasCode(err, CodeSessionClosed) {
		t.Fatalf("replay during blocked cleanup = %v, want session_closed", err)
	}
	dlg.mu.Lock()
	close(dlg.blockClose)
	dlg.mu.Unlock()
	if err := <-done; err != nil {
		t.Fatalf("Close: %v", err)
	}
	if dlg.closeCount() != 1 {
		t.Fatalf("close calls = %d, want 1", dlg.closeCount())
	}
	if _, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "replay-blocked"}); !hasCode(err, CodeSessionClosed) {
		t.Fatalf("replay after close = %v, want session_closed", err)
	}
}

// A generator returning the same dialogue identity for two
// sessions is rejected: no two sessions share one dialogue
// identity.
func TestSessionIDDialogueCollision(t *testing.T) {
	fix := loadFixture(t)
	reader := newFakeRevisionReader()
	reader.put(&Revision{WorkID: "work_1", RevisionID: "rev_1", Definition: fix.def})
	var calls int
	var idMu sync.Mutex
	svc, err := NewService(reader, Config{
		Clock:    newFakeClock().Now,
		Catalog:  fix.catalog,
		Dialogue: newFakeDialogue(),
		NewSessionID: func() (string, error) {
			idMu.Lock()
			defer idMu.Unlock()
			calls++
			switch calls {
			case 1:
				return "play-A", nil
			case 2:
				return "dlg-X", nil
			default:
				// Every later pair reuses the dialogue identity.
				if calls%2 == 1 {
					return "play-B", nil
				}
				return "dlg-X", nil
			}
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if _, err := svc.Start(context.Background(), StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "col-1"}); err != nil {
		t.Fatalf("first Start: %v", err)
	}
	if _, err := svc.Start(context.Background(), StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "col-2"}); !hasCode(err, CodeExecutionFailed) {
		t.Fatalf("second Start sharing a dialogue identity = %v, want execution_failed", err)
	}
	if got := len(svc.sessions); got != 1 {
		t.Fatalf("sessions = %d, want 1", got)
	}
}

// Cross-kind collisions are rejected both ways: a new play ID
// equal to an existing dialogue ID, and a new dialogue ID equal
// to an existing play ID.
func TestSessionIDCrossKindCollision(t *testing.T) {
	scripted := func(t *testing.T, playVal, dlgVal string) *Service {
		t.Helper()
		fix := loadFixture(t)
		reader := newFakeRevisionReader()
		reader.put(&Revision{WorkID: "work_1", RevisionID: "rev_1", Definition: fix.def})
		var calls int
		var idMu sync.Mutex
		svc, err := NewService(reader, Config{
			Clock:    newFakeClock().Now,
			Catalog:  fix.catalog,
			Dialogue: newFakeDialogue(),
			NewSessionID: func() (string, error) {
				idMu.Lock()
				defer idMu.Unlock()
				calls++
				switch calls {
				case 1:
					return "play-A", nil
				case 2:
					return "dlg-X", nil
				default:
					if calls%2 == 1 {
						return playVal, nil
					}
					return dlgVal, nil
				}
			},
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		return svc
	}
	for _, tc := range []struct {
		name    string
		playVal string
		dlgVal  string
	}{
		{"play equals dialogue", "dlg-X", "play-9"},
		{"dialogue equals play", "play-9", "play-A"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := scripted(t, tc.playVal, tc.dlgVal)
			ctx := context.Background()
			if _, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "cross-1"}); err != nil {
				t.Fatalf("first Start: %v", err)
			}
			if _, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "cross-2"}); !hasCode(err, CodeExecutionFailed) {
				t.Fatalf("second Start with a cross-kind collision = %v, want execution_failed", err)
			}
		})
	}
}

// A retained closed creation record blocks reuse of its session
// IDs: a later creation that would reuse the closed session's
// play ID fails, and the retained record still reports the closed
// outcome for the original request.
func TestSessionIDClosedCreationRecordBlocksReuse(t *testing.T) {
	fix := loadFixture(t)
	reader := newFakeRevisionReader()
	reader.put(&Revision{WorkID: "work_1", RevisionID: "rev_1", Definition: fix.def})
	var calls int
	var idMu sync.Mutex
	svc, err := NewService(reader, Config{
		Clock:    newFakeClock().Now,
		Catalog:  fix.catalog,
		Dialogue: newFakeDialogue(),
		NewSessionID: func() (string, error) {
			idMu.Lock()
			defer idMu.Unlock()
			calls++
			switch calls {
			case 1:
				return "play-A", nil
			case 2:
				return "dlg-A", nil
			default:
				// The first 8 attempts reuse the closed play ID;
				// later calls mint fresh IDs.
				if calls <= 18 {
					if calls%2 == 1 {
						return "play-A", nil
					}
					return "dlg-B", nil
				}
				if calls%2 == 1 {
					return "play-" + itoa(calls), nil
				}
				return "dlg-" + itoa(calls), nil
			}
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ctx := context.Background()
	first, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "reuse-1"})
	if err != nil {
		t.Fatalf("first Start: %v", err)
	}
	if err := svc.Close(ctx, first.SessionID); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "reuse-2"}); !hasCode(err, CodeExecutionFailed) {
		t.Fatalf("Start reusing a retained closed play ID = %v, want execution_failed", err)
	}
	if _, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "reuse-1"}); !hasCode(err, CodeSessionClosed) {
		t.Fatalf("replay of the closed creation = %v, want session_closed", err)
	}
	if _, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "reuse-3"}); err != nil {
		t.Fatalf("Start with fresh IDs: %v", err)
	}
}

// White-box: replayCreation verifies the looked-up session's
// dialogue identity against the record. A record pointing at a
// session whose dialogue identity differs reports session_closed
// instead of resolving to the wrong session.
func TestReplayCreationVerifiesDialogueIdentity(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	ctx := context.Background()
	res, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "verify-1"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	rec := svc.creations["verify-1"]
	if rec == nil || rec.sessionID != res.SessionID {
		t.Fatalf("creation record = %+v, want the record for %s", rec, res.SessionID)
	}
	rec.dialogueID = "dlg-other"
	if _, err := svc.replayCreation(ctx, rec); !hasCode(err, CodeSessionClosed) {
		t.Fatalf("replay with a mismatched dialogue identity = %v, want session_closed", err)
	}
}

// The shared admission gate (T10) bounds retained sessions across
// creator and player conversations: a second Start fails with
// capacity_exceeded while the slot is held, and succeeds again
// once the first session is closed and releases it. A failed Start
// consumes no slot.
func TestStartSharedSessionCapacity(t *testing.T) {
	gate := admission.NewGate(admission.Config{MaxSessions: 1})
	svc, _, _, _ := testService(t, Config{Admission: gate})
	ctx := context.Background()
	if _, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_missing", RequestID: "cap-0"}); !hasCode(err, CodeRevisionNotFound) {
		t.Fatalf("Start unknown revision = %v, want revision_not_found", err)
	}
	if n := gate.SessionCount(); n != 0 {
		t.Fatalf("gate sessions = %d, want 0 after a failed Start", n)
	}
	first := mustStart(t, svc, "work_1", "rev_1")
	if n := gate.SessionCount(); n != 1 {
		t.Fatalf("gate sessions = %d, want 1", n)
	}
	if _, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "cap-1"}); !hasCode(err, CodeCapacityExceeded) {
		t.Fatalf("second Start = %v, want capacity_exceeded", err)
	}
	if err := svc.Close(ctx, first.SessionID); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if n := gate.SessionCount(); n != 0 {
		t.Fatalf("gate sessions = %d, want 0 after Close", n)
	}
	if _, err := svc.Start(ctx, StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "cap-2"}); err != nil {
		t.Fatalf("Start after Close = %v, want nil", err)
	}
}
