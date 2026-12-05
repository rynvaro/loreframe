package player

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rynvaro/loreframe/internal/work"
)

func deliverReq(seq int64, id string) ActivateRequest {
	return ActivateRequest{PageID: "shop", ElementID: "counter", ExpectedStateSequence: seq, RequestID: id}
}

func visitReq(seq int64, id string) ActivateRequest {
	return ActivateRequest{PageID: "chat", ElementID: "visit", ExpectedStateSequence: seq, RequestID: id}
}

// P-04: set, navigate and notify execute in authored order.
// The visit action navigates; the deliver action sets the parcel
// flag and then notifies.
func TestSetNavigateNotifyInAuthoredOrder(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	got := mustActivate(t, svc, res.SessionID, deliverReq(1, "a-2"))
	if got.Sequence != 2 {
		t.Fatalf("sequence = %d, want 2", got.Sequence)
	}
	if got.Event == nil {
		t.Fatal("event must not be nil")
	}
	ev := got.Event
	if ev.Sequence != 2 || ev.SourcePageID != "shop" || ev.ElementID != "counter" || ev.ActionID != "deliver" || ev.RequestID != "a-2" {
		t.Fatalf("event identity = %+v, want shop/counter/deliver/a-2 at sequence 2", ev)
	}
	if ev.BeforePageID != "shop" || ev.AfterPageID != "shop" {
		t.Fatalf("event pages = %s -> %s, want shop -> shop", ev.BeforePageID, ev.AfterPageID)
	}
	if len(ev.VariableChanges) != 1 {
		t.Fatalf("variable changes = %+v, want exactly the parcel change", ev.VariableChanges)
	}
	if c, ok := ev.VariableChanges["parcelDelivered"]; !ok || c.Before != false || c.After != true {
		t.Fatalf("parcel change = %+v, want false -> true", c)
	}
	if len(ev.Notifications) != 1 || ev.Notifications[0] != "You left the parcel on the counter." {
		t.Fatalf("notifications = %v, want the delivery text", ev.Notifications)
	}
	snap := mustInspect(t, svc, res.SessionID)
	if snap.State.Values["parcelDelivered"] != true {
		t.Fatalf("state = %+v, want the delivered value", snap.State.Values)
	}
	if snap.EventCount != 2 {
		t.Fatalf("event count = %d, want 2", snap.EventCount)
	}
}

// P-04, ordering within one action: two sets to the same variable
// run in authored order (the last one wins), then navigation and
// notification follow.
func TestEffectsExecuteInAuthoredOrder(t *testing.T) {
	svc, reader, _, _ := testService(t, Config{})
	fix := loadFixture(t)
	ops, err := work.DecodeOperations([]byte(`[
		{"op":"upsert_action","id":"order_test","action":{"effects":[
			{"kind":"set","variable":"parcelDelivered","value":true},
			{"kind":"set","variable":"parcelDelivered","value":false},
			{"kind":"navigate","pageId":"chat"},
			{"kind":"notify","text":"Order checked."}
		]}},
		{"op":"upsert_element","pageId":"shop","element":{"id":"order_button","kind":"button","label":"Check order","actionId":"order_test"}}
	]`))
	if err != nil {
		t.Fatalf("decode order action: %v", err)
	}
	variant, err := work.ApplyBatch(fix.def, ops, fix.catalog)
	if err != nil {
		t.Fatalf("apply order action: %v", err)
	}
	reader.put(&Revision{WorkID: "work_1", RevisionID: "rev_order", Definition: variant})

	res := mustStart(t, svc, "work_1", "rev_order")
	mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	got := mustActivate(t, svc, res.SessionID, ActivateRequest{PageID: "shop", ElementID: "order_button", ExpectedStateSequence: 1, RequestID: "a-2"})
	if got.Event.BeforePageID != "shop" || got.Event.AfterPageID != "chat" {
		t.Fatalf("event pages = %s -> %s, want shop -> chat", got.Event.BeforePageID, got.Event.AfterPageID)
	}
	// The second set wins, so no net variable change is recorded.
	if len(got.Event.VariableChanges) != 0 {
		t.Fatalf("variable changes = %+v, want none (the sets cancel out)", got.Event.VariableChanges)
	}
	if len(got.Event.Notifications) != 1 || got.Event.Notifications[0] != "Order checked." {
		t.Fatalf("notifications = %v, want the order text", got.Event.Notifications)
	}
	snap := mustInspect(t, svc, res.SessionID)
	if snap.State.CurrentPageID != "chat" || snap.State.Values["parcelDelivered"] != false {
		t.Fatalf("state = %+v, want chat with parcelDelivered false", snap.State)
	}
}

// P-05: a failed action leaves state, sequence, events and
// notifications unchanged.
func TestFailedActionLeavesEverythingUnchanged(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	before := mustInspect(t, svc, res.SessionID)
	_, err := svc.Activate(context.Background(), res.SessionID, deliverReq(0, "a-stale"))
	if !hasCode(err, CodeStaleState) {
		t.Fatalf("err = %v, want stale_state", err)
	}
	after := mustInspect(t, svc, res.SessionID)
	if after.State.StateSequence != before.State.StateSequence || after.EventCount != before.EventCount {
		t.Fatalf("state changed after a failed action: %+v -> %+v", before.State, after.State)
	}
	if got := after.State.Values["parcelDelivered"]; got != false {
		t.Fatalf("parcelDelivered = %v after a failed action, want false", got)
	}
}

// P-05, second half: a failure after staging (the event would
// exceed the retained byte budget) discards the staged state with
// no sequence increment and no event. The budget is set to exactly
// the first event's size, so the first action fits and the larger
// delivery event does not.
func TestStagedFailureDiscardsEverything(t *testing.T) {
	probe, _, _, _ := testService(t, Config{})
	probeRes := mustStart(t, probe, "work_1", "rev_1")
	limit := len(mustJSON(t, mustActivate(t, probe, probeRes.SessionID, visitReq(0, "p-1")).Event))

	svc, _, _, _ := testService(t, Config{MaxSessionEventBytes: limit})
	res := mustStart(t, svc, "work_1", "rev_1")
	mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	_, err := svc.Activate(context.Background(), res.SessionID, deliverReq(1, "a-2"))
	if !hasCode(err, CodeCapacityExceeded) {
		t.Fatalf("err = %v, want capacity_exceeded", err)
	}
	snap := mustInspect(t, svc, res.SessionID)
	if snap.State.StateSequence != 1 || snap.EventCount != 1 {
		t.Fatalf("state = %+v events = %d, want sequence 1 with 1 event", snap.State, snap.EventCount)
	}
	if got := snap.State.Values["parcelDelivered"]; got != false {
		t.Fatalf("parcelDelivered = %v after a discarded action, want false", got)
	}
	// The confirmed failure is recorded: an identical retry
	// replays it instead of re-executing.
	_, err = svc.Activate(context.Background(), res.SessionID, deliverReq(1, "a-2"))
	if !hasCode(err, CodeCapacityExceeded) {
		t.Fatalf("retry err = %v, want the recorded capacity_exceeded", err)
	}
}

// P-06: button and hotspot trigger the same action semantics.
// The deliver action runs identically when its element is a
// button instead of a hotspot.
func TestButtonAndHotspotShareSemantics(t *testing.T) {
	svc, reader, _, _ := testService(t, Config{})
	fix := loadFixture(t)
	def2 := *fix.def
	pages := make(map[string]work.Page, len(fix.def.Pages))
	for k, v := range fix.def.Pages {
		pages[k] = v
	}
	shop := pages["shop"]
	elements := make([]work.Element, len(shop.Elements))
	copy(elements, shop.Elements)
	for i := range elements {
		if elements[i].ID == "counter" {
			elements[i].Kind = work.ElementButton
			elements[i].Rect = nil
		}
	}
	shop.Elements = elements
	pages["shop"] = shop
	def2.Pages = pages
	if err := work.Validate(&def2, fix.catalog); err != nil {
		t.Fatalf("button variant definition: %v", err)
	}
	reader.put(&Revision{WorkID: "work_1", RevisionID: "rev_button", Definition: &def2})

	a := mustStart(t, svc, "work_1", "rev_1")
	b := mustStart(t, svc, "work_1", "rev_button")
	mustActivate(t, svc, a.SessionID, visitReq(0, "a-1"))
	mustActivate(t, svc, b.SessionID, visitReq(0, "b-1"))
	evA := mustActivate(t, svc, a.SessionID, deliverReq(1, "a-2")).Event
	evB := mustActivate(t, svc, b.SessionID, deliverReq(1, "b-2")).Event
	if evA.ActionID != evB.ActionID || evA.Sequence != evB.Sequence {
		t.Fatalf("hotspot event = %+v, button event = %+v, want the same action and sequence", evA, evB)
	}
	if len(evA.VariableChanges) != len(evB.VariableChanges) {
		t.Fatalf("hotspot changes = %+v, button changes = %+v", evA.VariableChanges, evB.VariableChanges)
	}
}

// P-07: reject hidden, disabled, wrong-page and non-interactive
// elements.
func TestRejectHiddenDisabledWrongPageNonInteractive(t *testing.T) {
	svc, reader, _, _ := testService(t, Config{})
	fix := loadFixture(t)
	// A hidden button: visible only once the parcel is delivered.
	secret := `[{"op":"upsert_element","pageId":"shop","element":{"id":"secret","kind":"button","label":"Secret","actionId":"go_chat","visibleWhen":{"all":[{"variable":"parcelDelivered","equals":true}]}}}]`
	ops, err := work.DecodeOperations([]byte(secret))
	if err != nil {
		t.Fatalf("decode secret element: %v", err)
	}
	hidden, err := work.ApplyBatch(fix.def, ops, fix.catalog)
	if err != nil {
		t.Fatalf("apply secret element: %v", err)
	}
	reader.put(&Revision{WorkID: "work_1", RevisionID: "rev_hidden", Definition: hidden})

	res := mustStart(t, svc, "work_1", "rev_hidden")
	mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	// Hidden: the secret button is not visible before delivery.
	_, err = svc.Activate(context.Background(), res.SessionID, ActivateRequest{PageID: "shop", ElementID: "secret", ExpectedStateSequence: 1, RequestID: "a-hidden"})
	if !hasCode(err, CodeActionNotAllowed) {
		t.Fatalf("hidden element err = %v, want action_not_allowed", err)
	}
	// Disabled: deliver once, then the counter's action condition
	// (parcelDelivered == false) no longer holds.
	mustActivate(t, svc, res.SessionID, deliverReq(1, "a-2"))
	_, err = svc.Activate(context.Background(), res.SessionID, deliverReq(2, "a-disabled"))
	if !hasCode(err, CodeActionNotAllowed) {
		t.Fatalf("disabled element err = %v, want action_not_allowed", err)
	}
	// Wrong page: the counter exists on shop, but the request
	// addresses it from the chat page after navigating back.
	mustActivate(t, svc, res.SessionID, ActivateRequest{PageID: "shop", ElementID: "return", ExpectedStateSequence: 2, RequestID: "a-3"})
	_, err = svc.Activate(context.Background(), res.SessionID, ActivateRequest{PageID: "shop", ElementID: "counter", ExpectedStateSequence: 3, RequestID: "a-wrong"})
	if !hasCode(err, CodeInvalidElement) {
		t.Fatalf("wrong-page err = %v, want invalid_element", err)
	}
	// Non-interactive: the parcel image is visible after delivery
	// but is display-only.
	mustActivate(t, svc, res.SessionID, visitReq(3, "a-4"))
	_, err = svc.Activate(context.Background(), res.SessionID, ActivateRequest{PageID: "shop", ElementID: "parcel_image", ExpectedStateSequence: 4, RequestID: "a-image"})
	if !hasCode(err, CodeInvalidElement) {
		t.Fatalf("image element err = %v, want invalid_element", err)
	}
	// Missing element.
	_, err = svc.Activate(context.Background(), res.SessionID, ActivateRequest{PageID: "shop", ElementID: "nope", ExpectedStateSequence: 4, RequestID: "a-missing"})
	if !hasCode(err, CodeInvalidElement) {
		t.Fatalf("missing element err = %v, want invalid_element", err)
	}
	// Nothing changed: still sequence 4, four events (visit,
	// deliver, return, visit).
	snap := mustInspect(t, svc, res.SessionID)
	if snap.State.StateSequence != 4 || snap.EventCount != 4 {
		t.Fatalf("state = %+v events = %d, want sequence 4 with 4 events", snap.State, snap.EventCount)
	}
}

// P-08: reject stale state without changes.
func TestRejectStaleState(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	_, err := svc.Activate(context.Background(), res.SessionID, visitReq(5, "a-1"))
	if !hasCode(err, CodeStaleState) || !hasPhase(err, work.PhaseOperation) {
		t.Fatalf("err = %v, want stale_state in operation phase", err)
	}
	if got := mustInspect(t, svc, res.SessionID); got.State.StateSequence != 0 || got.EventCount != 0 {
		t.Fatalf("state = %+v, want sequence 0 with 0 events", got.State)
	}
	_, err = svc.Activate(context.Background(), res.SessionID, ActivateRequest{PageID: "chat", ElementID: "visit", ExpectedStateSequence: -1, RequestID: "a-neg"})
	if !hasCode(err, CodeInvalidInput) || !hasPhase(err, work.PhaseRequest) {
		t.Fatalf("err = %v, want invalid_input in request phase", err)
	}
}

// P-09: retry after commit replays the original result before
// checking stale state.
func TestReplayAfterCommitBeforeStaleCheck(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	first := mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	replayed := mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	if !replayed.Replayed {
		t.Fatal("identical retry must report Replayed")
	}
	if replayed.Sequence != first.Sequence || replayed.Event.Sequence != first.Event.Sequence {
		t.Fatalf("replayed = %+v, want the original sequence %d", replayed, first.Sequence)
	}
	if got := mustInspect(t, svc, res.SessionID); got.State.StateSequence != 1 || got.EventCount != 1 {
		t.Fatalf("state = %+v events = %d, want sequence 1 with 1 event", got.State, got.EventCount)
	}
	// The replayed view is the view of the committed snapshot:
	// the shop page at sequence 1, not the current state.
	if replayed.View.Page.ID != "shop" || replayed.View.StateSequence != 1 {
		t.Fatalf("replayed view = %+v, want the shop page at sequence 1", replayed.View)
	}
	// A new request with the old expected sequence is stale.
	_, err := svc.Activate(context.Background(), res.SessionID, visitReq(0, "a-2"))
	if !hasCode(err, CodeStaleState) {
		t.Fatalf("err = %v, want stale_state for a new request", err)
	}
}

// P-09, second half: a recorded failure replays as well, and an
// intentional retry uses a new ID.
func TestRecordedFailureReplays(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	_, err := svc.Activate(context.Background(), res.SessionID, visitReq(5, "a-1"))
	if !hasCode(err, CodeStaleState) {
		t.Fatalf("err = %v, want stale_state", err)
	}
	_, err = svc.Activate(context.Background(), res.SessionID, visitReq(5, "a-1"))
	if !hasCode(err, CodeStaleState) {
		t.Fatalf("retry err = %v, want the recorded stale_state", err)
	}
	// A new ID with the right sequence succeeds.
	mustActivate(t, svc, res.SessionID, visitReq(0, "a-2"))
	if got := mustInspect(t, svc, res.SessionID); got.State.StateSequence != 1 || got.EventCount != 1 {
		t.Fatalf("state = %+v, want sequence 1 with 1 event", got.State)
	}
}

// P-10: conflicting reuse of an ID is rejected.
func TestConflictingIDReuse(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	mustActivate(t, svc, res.SessionID, visitReq(0, "shared"))
	// Same ID, different element.
	_, err := svc.Activate(context.Background(), res.SessionID, ActivateRequest{PageID: "shop", ElementID: "counter", ExpectedStateSequence: 1, RequestID: "shared"})
	if !hasCode(err, CodeIdempotencyConflict) {
		t.Fatalf("err = %v, want idempotency_conflict", err)
	}
	// Same ID, same element, different expected sequence.
	_, err = svc.Activate(context.Background(), res.SessionID, visitReq(1, "shared"))
	if !hasCode(err, CodeIdempotencyConflict) {
		t.Fatalf("err = %v, want idempotency_conflict", err)
	}
	// Same ID, different kind: an action ID reused for dialogue.
	_, err = svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "shared", ExpectedStateSequence: 0, Input: "hello"})
	if !hasCode(err, CodeIdempotencyConflict) {
		t.Fatalf("cross-kind err = %v, want idempotency_conflict", err)
	}
	if got := mustInspect(t, svc, res.SessionID); got.State.StateSequence != 1 || got.EventCount != 1 {
		t.Fatalf("state = %+v, want sequence 1 with 1 event", got.State)
	}
}

// P-11: competing operations in one session return busy, with no
// races or leaks. A blocked dialogue turn holds the gate; an
// action attempted during it is busy, and a later activation
// succeeds exactly once.
func TestCompetingOperationsBusy(t *testing.T) {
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
	_, err := svc.Activate(context.Background(), res.SessionID, visitReq(0, "a-1"))
	if !hasCode(err, CodeBusy) {
		t.Fatalf("concurrent Activate = %v, want busy", err)
	}
	if got := mustInspect(t, svc, res.SessionID); !got.Busy {
		t.Fatal("session should report busy while the turn is in flight")
	}
	dlg.mu.Lock()
	close(dlg.blockSend)
	dlg.mu.Unlock()
	if err := <-done; err != nil {
		t.Fatalf("turn: %v", err)
	}
	// The refused action created no record: the same ID works now.
	mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	if got := mustInspect(t, svc, res.SessionID); got.State.StateSequence != 1 || got.EventCount != 1 {
		t.Fatalf("state = %+v, want sequence 1 with 1 event", got.State)
	}
}

// P-11/P-12: concurrent activations across and within sessions.
// Exactly one same-session activation wins; the rest are stale or
// busy, and no duplicate event is committed.
func TestConcurrentActivations(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	const n = 16
	var wg sync.WaitGroup
	results := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := svc.Activate(context.Background(), res.SessionID, visitReq(0, "race-"+itoa(i)))
			results[i] = err
		}(i)
	}
	wg.Wait()
	successes := 0
	for _, err := range results {
		if err == nil {
			successes++
		} else if !hasCode(err, CodeStaleState) && !hasCode(err, CodeBusy) {
			t.Errorf("unexpected error: %v", err)
		}
	}
	if successes != 1 {
		t.Fatalf("successes = %d, want exactly 1", successes)
	}
	if got := mustInspect(t, svc, res.SessionID); got.State.StateSequence != 1 || got.EventCount != 1 {
		t.Fatalf("state = %+v, want sequence 1 with 1 event", got.State)
	}
}

// P-12: independent sessions progress concurrently.
func TestIndependentSessionsConcurrent(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	const n = 8
	ids := make([]string, n)
	for i := range n {
		ids[i] = mustStart(t, svc, "work_1", "rev_1").SessionID
	}
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = svc.Activate(context.Background(), ids[i], visitReq(0, "c-1"))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("session %d: %v", i, err)
		}
	}
	for i, id := range ids {
		if got := mustInspect(t, svc, id); got.State.StateSequence != 1 || got.State.CurrentPageID != "shop" {
			t.Errorf("session %d = %+v, want shop at sequence 1", i, got.State)
		}
	}
}

// Capacity: the successful-action bound and the request-record
// bound are clear errors, never silent evictions.
func TestCapacityBounds(t *testing.T) {
	svc, _, _, _ := testService(t, Config{MaxActionsPerSession: 1})
	res := mustStart(t, svc, "work_1", "rev_1")
	mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	_, err := svc.Activate(context.Background(), res.SessionID, ActivateRequest{PageID: "shop", ElementID: "return", ExpectedStateSequence: 1, RequestID: "a-2"})
	if !hasCode(err, CodeCapacityExceeded) {
		t.Fatalf("err = %v, want capacity_exceeded", err)
	}
	// The capacity failure is recorded: the same ID replays it.
	_, err = svc.Activate(context.Background(), res.SessionID, ActivateRequest{PageID: "shop", ElementID: "return", ExpectedStateSequence: 1, RequestID: "a-2"})
	if !hasCode(err, CodeCapacityExceeded) {
		t.Fatalf("retry err = %v, want the recorded capacity_exceeded", err)
	}

	svc2, _, _, _ := testService(t, Config{MaxRequestRecords: 1})
	res2 := mustStart(t, svc2, "work_1", "rev_1")
	mustActivate(t, svc2, res2.SessionID, visitReq(0, "r-1"))
	_, err = svc2.Activate(context.Background(), res2.SessionID, ActivateRequest{PageID: "shop", ElementID: "return", ExpectedStateSequence: 1, RequestID: "r-2"})
	if !hasCode(err, CodeCapacityExceeded) {
		t.Fatalf("err = %v, want capacity_exceeded for the record bound", err)
	}
	// The recorded success still replays: no eviction happened.
	if got := mustActivate(t, svc2, res2.SessionID, visitReq(0, "r-1")); !got.Replayed {
		t.Fatal("the recorded success must still replay after the record bound is hit")
	}
}

func TestActivateValidation(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	cases := []struct {
		name string
		req  ActivateRequest
	}{
		{"empty requestId", ActivateRequest{PageID: "chat", ElementID: "visit", RequestID: ""}},
		{"empty pageId", ActivateRequest{ElementID: "visit", RequestID: "x"}},
		{"empty elementId", ActivateRequest{PageID: "chat", RequestID: "x"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Activate(context.Background(), res.SessionID, tc.req)
			if !hasCode(err, CodeInvalidInput) {
				t.Fatalf("err = %v, want invalid_input", err)
			}
		})
	}
	_, err := svc.Activate(context.Background(), "no_such_session", visitReq(0, "x"))
	if !hasCode(err, CodeSessionNotFound) {
		t.Fatalf("err = %v, want session_not_found", err)
	}
}

// The action result and view are owned copies: mutating a
// returned result must not corrupt the recorded outcome.
func TestActionResultIsolation(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	first := mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	first.Event.Notifications = []string{"forged"}
	first.View.Page.Title = "forged"
	replayed := mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	if got := replayed.Event.Notifications; len(got) != 0 {
		t.Fatalf("replayed notifications = %v, want none (the visit action has no notify)", got)
	}
	if replayed.View.Page.Title != "Bookshop" {
		t.Fatalf("replayed view title = %q, want Bookshop", replayed.View.Page.Title)
	}
}

// Request and target IDs are bounded: they are retained in request
// records, so an unbounded ID would defeat the byte budget.
func TestActivateIDLengthValidation(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	long := strings.Repeat("x", MaxRequestIDLength+1)
	_, err := svc.Activate(context.Background(), res.SessionID, ActivateRequest{PageID: "chat", ElementID: "visit", ExpectedStateSequence: 0, RequestID: long})
	if !hasCode(err, CodeInvalidInput) {
		t.Fatalf("oversize requestId = %v, want invalid_input", err)
	}
	_, err = svc.Activate(context.Background(), res.SessionID, ActivateRequest{PageID: "chat", ElementID: strings.Repeat("e", MaxTargetIDLength+1), ExpectedStateSequence: 0, RequestID: "a-1"})
	if !hasCode(err, CodeInvalidInput) {
		t.Fatalf("oversize elementId = %v, want invalid_input", err)
	}
}

// When even a minimal terminal outcome does not fit the retained
// record budget, admission is rejected without creating a record:
// the rejection is retryable with the same ID.
func TestActivateCapacityReservationRejectsWithoutRecord(t *testing.T) {
	svc, _, _, _ := testService(t, Config{MaxSessionRecordBytes: 100})
	res := mustStart(t, svc, "work_1", "rev_1")
	_, err := svc.Activate(context.Background(), res.SessionID, visitReq(0, "a-1"))
	if !hasCode(err, CodeCapacityExceeded) {
		t.Fatalf("err = %v, want capacity_exceeded", err)
	}
	// No record was created, so the same ID is still retryable
	// rather than conflicting.
	_, err = svc.Activate(context.Background(), res.SessionID, visitReq(0, "a-1"))
	if !hasCode(err, CodeCapacityExceeded) {
		t.Fatalf("retry err = %v, want capacity_exceeded (no record, retryable)", err)
	}
}

// Validation rejections create no record and consume no budget.
func TestActivateInvalidRequestsConsumeNoBudget(t *testing.T) {
	svc, _, _, _ := testService(t, Config{MaxSessionRecordBytes: 512})
	res := mustStart(t, svc, "work_1", "rev_1")
	for i := 0; i < 10; i++ {
		_, err := svc.Activate(context.Background(), res.SessionID, ActivateRequest{PageID: "chat", ElementID: "visit", ExpectedStateSequence: 0, RequestID: ""})
		if !hasCode(err, CodeInvalidInput) {
			t.Fatalf("invalid request %d = %v, want invalid_input", i, err)
		}
	}
	mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
}

// A confirmed action failure at the exact admission reservation
// never pushes the session over its record byte budget, and the
// first response returns the same bounded diagnostic as the
// replay.
func TestActionFailureFitsReservedBudget(t *testing.T) {
	req := visitReq(5, "a-1")
	budget := minimalOutcomeBytes(requestKindAction, req.RequestID, actionPayload(req))
	svc, _, _, _ := testService(t, Config{MaxSessionRecordBytes: budget})
	res := mustStart(t, svc, "work_1", "rev_1")
	_, firstErr := svc.Activate(context.Background(), res.SessionID, req)
	if !hasCode(firstErr, CodeStaleState) {
		t.Fatalf("first err = %v, want stale_state", firstErr)
	}
	_, retryErr := svc.Activate(context.Background(), res.SessionID, req)
	if !hasCode(retryErr, CodeStaleState) {
		t.Fatalf("retry err = %v, want the recorded stale_state", retryErr)
	}
	first := firstErr.(*RuntimeError)
	retry := retryErr.(*RuntimeError)
	if first.Message != retry.Message || first.Code != retry.Code || first.Phase != retry.Phase {
		t.Fatalf("first = %+v, retry = %+v, want the same bounded diagnostic", first, retry)
	}
	sess, status := svc.lookup(res.SessionID)
	if status != lookupOK {
		t.Fatalf("lookup status = %v, want ok", status)
	}
	sess.mu.Lock()
	used := sess.recordBytes
	sess.mu.Unlock()
	if used > budget {
		t.Fatalf("stored record bytes = %d, budget = %d", used, budget)
	}
}
