package player

import (
	"context"
	"testing"
)

func returnReq(seq int64, id string) ActivateRequest {
	return ActivateRequest{PageID: "shop", ElementID: "return", ExpectedStateSequence: seq, RequestID: id}
}

// Feed returns the committed conversation in order: the user and
// assistant messages of a turn, then the action events that
// followed it.
func TestFeedOrdersEventsAndMessages(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	dlg.mu.Lock()
	dlg.replyRunID = "run-1"
	dlg.mu.Unlock()
	mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	mustActivate(t, svc, res.SessionID, deliverReq(1, "a-2"))

	page, err := svc.Feed(context.Background(), res.SessionID, 0, "")
	if err != nil {
		t.Fatalf("Feed: %v", err)
	}
	if page.NextCursor != "" {
		t.Fatalf("NextCursor = %q, want empty", page.NextCursor)
	}
	if len(page.Entries) != 4 {
		t.Fatalf("entries = %d, want 4: %+v", len(page.Entries), page.Entries)
	}
	want := []struct {
		kind string
		seq  int64
		role string
		text string
	}{
		{"message", 0, "user", "hello"},
		{"message", 0, "assistant", "Hello, traveller."},
		{"action", 1, "", ""},
		{"action", 2, "", ""},
	}
	for i, w := range want {
		got := page.Entries[i]
		if got.Kind != w.kind || got.Sequence != w.seq || got.Role != w.role || got.Text != w.text {
			t.Fatalf("entry %d = %+v, want kind=%s seq=%d role=%s text=%q", i, got, w.kind, w.seq, w.role, w.text)
		}
		if got.Kind == "message" && got.RunID != "run-1" {
			t.Fatalf("entry %d RunID = %q, want run-1", i, got.RunID)
		}
		if got.Kind == "action" && got.Event == nil {
			t.Fatalf("entry %d has no event", i)
		}
	}
	if page.Entries[2].Event.ElementID != "visit" || page.Entries[3].Event.ElementID != "counter" {
		t.Fatalf("events = %v, want visit then counter", page.Entries[2:4])
	}
}

// A second turn after navigating back sorts after the intervening
// events, by its admission sequence.
func TestFeedSecondTurnSortsAfterEvents(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	dlg.mu.Lock()
	dlg.replyRunID = "run-1"
	dlg.mu.Unlock()
	mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	mustActivate(t, svc, res.SessionID, returnReq(1, "a-2"))
	dlg.mu.Lock()
	dlg.replyRunID = "run-2"
	dlg.mu.Unlock()
	mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-2", ExpectedStateSequence: 2, Input: "back again"})

	page, err := svc.Feed(context.Background(), res.SessionID, 0, "")
	if err != nil {
		t.Fatalf("Feed: %v", err)
	}
	if len(page.Entries) != 6 {
		t.Fatalf("entries = %d, want 6: %+v", len(page.Entries), page.Entries)
	}
	// Turn 2 was admitted at sequence 2, so its messages sort
	// after both events (sequences 1 and 2, events first on ties).
	wantSeq := []int64{0, 0, 1, 2, 2, 2}
	wantKind := []string{"message", "message", "action", "action", "message", "message"}
	for i := range wantSeq {
		if page.Entries[i].Sequence != wantSeq[i] || page.Entries[i].Kind != wantKind[i] {
			t.Fatalf("entry %d = %+v, want kind=%s seq=%d", i, page.Entries[i], wantKind[i], wantSeq[i])
		}
	}
	if page.Entries[4].Text != "back again" || page.Entries[4].RunID != "run-2" {
		t.Fatalf("entry 4 = %+v, want the second turn's user message", page.Entries[4])
	}
}

// Pagination walks the whole feed exactly once, in order.
func TestFeedPagination(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	dlg.mu.Lock()
	dlg.replyRunID = "run-1"
	dlg.mu.Unlock()
	mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
	mustActivate(t, svc, res.SessionID, deliverReq(1, "a-2"))

	var seen []FeedEntry
	cursor := ""
	pages := 0
	for {
		page, err := svc.Feed(context.Background(), res.SessionID, 2, cursor)
		if err != nil {
			t.Fatalf("Feed(cursor=%q): %v", cursor, err)
		}
		pages++
		seen = append(seen, page.Entries...)
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
		if pages > 10 {
			t.Fatal("pagination did not terminate")
		}
	}
	if len(seen) != 4 {
		t.Fatalf("seen = %d entries, want 4", len(seen))
	}
	if pages != 2 {
		t.Fatalf("pages = %d, want 2", pages)
	}
	if seen[0].Text != "hello" || seen[3].Event == nil || seen[3].Event.ElementID != "counter" {
		t.Fatalf("seen = %+v, want the full feed in order", seen)
	}
}

// A fresh session has an empty feed, never a null entries list.
func TestFeedEmptySession(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	page, err := svc.Feed(context.Background(), res.SessionID, 0, "")
	if err != nil {
		t.Fatalf("Feed: %v", err)
	}
	if page.Entries == nil {
		t.Fatal("Entries is nil, want an empty list")
	}
	if len(page.Entries) != 0 || page.NextCursor != "" {
		t.Fatalf("page = %+v, want empty", page)
	}
}

// Feed validates its inputs and reports unknown sessions.
func TestFeedValidation(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	if _, err := svc.Feed(context.Background(), "", 0, ""); !hasCode(err, CodeInvalidInput) {
		t.Fatalf("Feed empty session = %v, want invalid_input", err)
	}
	if _, err := svc.Feed(context.Background(), "missing", 0, ""); !hasCode(err, CodeSessionNotFound) {
		t.Fatalf("Feed missing session = %v, want session_not_found", err)
	}
	if _, err := svc.Feed(context.Background(), res.SessionID, 0, "nope"); !hasCode(err, CodeInvalidInput) {
		t.Fatalf("Feed bad cursor = %v, want invalid_input", err)
	}
	if _, err := svc.Feed(context.Background(), res.SessionID, 0, "-1"); !hasCode(err, CodeInvalidInput) {
		t.Fatalf("Feed negative cursor = %v, want invalid_input", err)
	}
	// A limit above the maximum is clamped, not rejected.
	page, err := svc.Feed(context.Background(), res.SessionID, 1000, "")
	if err != nil {
		t.Fatalf("Feed large limit = %v, want nil", err)
	}
	if len(page.Entries) != 0 {
		t.Fatalf("page = %+v, want empty", page)
	}
}

// A history read failure fails the feed with a bounded diagnostic.
func TestFeedHistoryError(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	dlg.mu.Lock()
	dlg.historyErr = errCandidate(CodeExecutionFailed, "history unavailable")
	dlg.mu.Unlock()
	if _, err := svc.Feed(context.Background(), res.SessionID, 0, ""); !hasCode(err, CodeExecutionFailed) {
		t.Fatalf("Feed = %v, want execution_failed", err)
	}
}

// An uncertain session reports the fence from Feed, like Inspect.
func TestFeedUncertainSessionFences(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	sessionID := mustUncertainSession(t, svc, dlg, "run-own", true)
	if _, err := svc.Feed(context.Background(), sessionID, 0, ""); !hasCode(err, CodeOutcomeUnavailable) {
		t.Fatalf("Feed = %v, want outcome_unavailable", err)
	}
}
