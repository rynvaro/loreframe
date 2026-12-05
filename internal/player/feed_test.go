package player

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func returnReq(seq int64, id string) ActivateRequest {
	return ActivateRequest{PageID: "shop", ElementID: "return", ExpectedStateSequence: seq, RequestID: id}
}

// Feed returns the committed conversation in order: the authored
// opening once, then the user and assistant messages of a turn,
// then the action events that followed it.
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
	if len(page.Entries) != 5 {
		t.Fatalf("entries = %d, want 5: %+v", len(page.Entries), page.Entries)
	}
	want := []struct {
		kind string
		seq  int64
		role string
		text string
	}{
		{"opening", 0, "assistant", "Could you leave the parcel on the counter?"},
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
	if page.Entries[3].Event.ElementID != "visit" || page.Entries[4].Event.ElementID != "counter" {
		t.Fatalf("events = %v, want visit then counter", page.Entries[3:5])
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
	if len(page.Entries) != 7 {
		t.Fatalf("entries = %d, want 7: %+v", len(page.Entries), page.Entries)
	}
	// Turn 2 was admitted at sequence 2, so its messages sort
	// after both events (sequences 1 and 2, events first on ties).
	wantSeq := []int64{0, 0, 0, 1, 2, 2, 2}
	wantKind := []string{"opening", "message", "message", "action", "action", "message", "message"}
	for i := range wantSeq {
		if page.Entries[i].Sequence != wantSeq[i] || page.Entries[i].Kind != wantKind[i] {
			t.Fatalf("entry %d = %+v, want kind=%s seq=%d", i, page.Entries[i], wantKind[i], wantSeq[i])
		}
	}
	if page.Entries[5].Text != "back again" || page.Entries[5].RunID != "run-2" {
		t.Fatalf("entry 5 = %+v, want the second turn's user message", page.Entries[5])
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
	if len(seen) != 5 {
		t.Fatalf("seen = %d entries, want 5", len(seen))
	}
	if pages != 3 {
		t.Fatalf("pages = %d, want 3", pages)
	}
	if seen[0].Kind != "opening" || seen[1].Text != "hello" || seen[4].Event == nil || seen[4].Event.ElementID != "counter" {
		t.Fatalf("seen = %+v, want the full feed in order", seen)
	}
}

// A committed reply near the 1 MiB output bound must stay
// retrievable from the feed: the single-entry exception cannot
// carry it whole, because Go JSON escaping expands a 900 KiB
// reply of "<" to ~5.4 MiB, past both the 1 MiB page budget and
// the 2 MiB HTTP cap. The feed splits long messages into bounded
// chunks, each of which fits the page budget; the client
// reassembles chunks by MessageID plus chunk index (the first
// index omitted means 0), never by RunID alone — the user message
// and the assistant reply of this Run share one RunID, so RunID
// cannot tell their chunks apart.
func TestFeedChunksOversizedReply(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	huge := strings.Repeat("<", 900*1024)
	dlg.mu.Lock()
	dlg.replyRunID = "run-huge"
	dlg.replyText = huge
	dlg.mu.Unlock()
	_, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "huge angle please"})
	if !hasCode(err, CodeCapacityExceeded) {
		t.Fatalf("SendMessage = %v, want capacity_exceeded (committed over-budget reply)", err)
	}
	var re *RuntimeError
	if !errors.As(err, &re) || re.RunID != "run-huge" {
		t.Fatalf("SendMessage error = %+v, want the committed Run reference", err)
	}

	// Page through the whole feed: every page must fit the page
	// budget when encoded, and the chunks must reassemble to the
	// original reply exactly, in order, with no entry lost or
	// duplicated.
	var seen []FeedEntry
	cursor := ""
	pages := 0
	for {
		page, err := svc.Feed(context.Background(), res.SessionID, 50, cursor)
		if err != nil {
			t.Fatalf("Feed(cursor=%q): %v", cursor, err)
		}
		pages++
		raw, err := json.Marshal(page)
		if err != nil {
			t.Fatalf("marshal page: %v", err)
		}
		if len(raw) > MaxFeedPageBytes {
			t.Fatalf("page %d encodes to %d bytes, want at most %d (page budget)", pages, len(raw), MaxFeedPageBytes)
		}
		seen = append(seen, page.Entries...)
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
		if pages > 20 {
			t.Fatal("pagination did not terminate")
		}
	}
	if len(seen) < 3 {
		t.Fatalf("seen = %d entries, want at least opening + user + chunked reply", len(seen))
	}
	if seen[0].Kind != "opening" || seen[1].Text != "huge angle please" {
		t.Fatalf("seen[0..1] = %+v, want the opening and the user message first", seen[:2])
	}
	// The user message and the assistant reply share one RunID,
	// so RunID alone cannot tell their chunks apart: the chunks
	// must carry the assistant message's own MessageID, distinct
	// from the user message's.
	userMessageID := seen[1].MessageID
	if userMessageID == "" {
		t.Fatal("user message has no MessageID")
	}
	var rebuilt strings.Builder
	chunks := 0
	var chunkMessageID string
	for _, e := range seen[2:] {
		if e.Role != "assistant" {
			t.Fatalf("seen = %+v, want only chunks of the huge reply after the user message", seen)
		}
		if e.MessageID == "" || e.MessageID == userMessageID {
			t.Fatalf("chunk MessageID = %q, want the assistant message's ID, not empty and not the user message's %q", e.MessageID, userMessageID)
		}
		if chunkMessageID == "" {
			chunkMessageID = e.MessageID
		} else if e.MessageID != chunkMessageID {
			t.Fatalf("chunk MessageID = %q, want %q (one message's chunks share one MessageID)", e.MessageID, chunkMessageID)
		}
		if e.ChunkTotal <= 1 {
			t.Fatalf("chunk entry = %+v, want ChunkTotal > 1", e)
		}
		if e.ChunkIndex != chunks {
			t.Fatalf("chunk index = %d, want %d in order", e.ChunkIndex, chunks)
		}
		// The first chunk omits its index on the wire, which
		// means 0; later chunks carry theirs.
		raw, err := json.Marshal(e)
		if err != nil {
			t.Fatalf("marshal chunk: %v", err)
		}
		var wire map[string]any
		if err := json.Unmarshal(raw, &wire); err != nil {
			t.Fatalf("unmarshal chunk: %v", err)
		}
		_, hasIndex := wire["chunkIndex"]
		if chunks == 0 && hasIndex {
			t.Fatalf("first chunk wire = %s, want no chunkIndex (omitted means 0)", raw)
		}
		if chunks > 0 && !hasIndex {
			t.Fatalf("chunk %d wire = %s, want chunkIndex present", chunks, raw)
		}
		if _, hasTotal := wire["chunkTotal"]; !hasTotal {
			t.Fatalf("chunk %d wire = %s, want chunkTotal present", chunks, raw)
		}
		rebuilt.WriteString(e.Text)
		chunks++
	}
	if rebuilt.String() != huge {
		t.Fatalf("reassembled reply is %d bytes, want the original %d bytes exactly", rebuilt.Len(), len(huge))
	}
	if chunks != 8 {
		t.Fatalf("chunks = %d, want 8 (900 KiB at 128 KiB per chunk)", chunks)
	}
}

// A fresh session's feed is the authored opening alone, never a
// null entries list.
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
	if len(page.Entries) != 1 || page.Entries[0].Kind != "opening" || page.NextCursor != "" {
		t.Fatalf("page = %+v, want the opening alone", page)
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
	if len(page.Entries) != 1 || page.Entries[0].Kind != "opening" {
		t.Fatalf("page = %+v, want the opening alone", page)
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

// A feed read during an operation in flight reports busy instead
// of assembling a feed from a snapshot taken before the
// operation's Run publishes: the turn sequence and the history
// read would otherwise race. (Review #41 finding 3
// reproduction.)
func TestFeedBusyReportsBusy(t *testing.T) {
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
	deadline := time.Now().Add(10 * time.Second)
	for dlg.calls() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if dlg.calls() == 0 {
		t.Fatal("dialogue call did not start")
	}
	if _, err := svc.Feed(context.Background(), res.SessionID, 0, ""); !hasCode(err, CodeBusy) {
		t.Fatalf("Feed during a turn = %v, want busy", err)
	}
	dlg.mu.Lock()
	close(dlg.blockSend)
	dlg.mu.Unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("blocked SendMessage = %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("blocked SendMessage did not complete")
	}
}

// A committed message with no verified own admitted record is
// withheld from the feed, not published under the previous
// message's sequence: the correlation is never guessed.
func TestFeedWithholdsUnrecordedTail(t *testing.T) {
	svc, _, dlg, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	dlg.mu.Lock()
	dlg.replyRunID = "run-1"
	dlg.mu.Unlock()
	mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	// A history message whose Run has no retained record: it
	// arrived without an admission correlation (a replay, or a
	// turn that predates the retained record).
	dlg.mu.Lock()
	dlg.history = append(dlg.history, fakeHistoryEntry{
		sessionID: res.DialogueSessionID,
		msg:       DialogueHistoryMessage{MessageID: "msg-ghost", RunID: "run-ghost", Role: "assistant", Text: "ghost"},
	})
	dlg.mu.Unlock()
	page, err := svc.Feed(context.Background(), res.SessionID, 0, "")
	if err != nil {
		t.Fatalf("Feed: %v", err)
	}
	for _, e := range page.Entries {
		if e.Text == "ghost" {
			t.Fatalf("feed = %+v, want the unrecorded message withheld", page.Entries)
		}
	}
	if len(page.Entries) != 3 {
		t.Fatalf("entries = %d, want 3 (opening + the verified turn)", len(page.Entries))
	}
}

// A foreign failed request record for the same RunID must not
// overwrite the own admitted record's sequence: only verified
// own admitted records feed the turn sequence. The old code
// iterated the record map in random order, so the wrong sequence
// won about half the time; the loop below catches it.
func TestFeedForeignRecordDoesNotOverwriteOwnCorrelation(t *testing.T) {
	for i := 0; i < 20; i++ {
		svc, _, dlg, _ := testService(t, Config{})
		res := mustStart(t, svc, "work_1", "rev_1")
		dlg.mu.Lock()
		dlg.replyRunID = "run-1"
		dlg.mu.Unlock()
		mustSend(t, svc, res.SessionID, SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
		mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))
		mustActivate(t, svc, res.SessionID, returnReq(1, "a-2"))
		// A foreign uncertain turn for the same RunID, admitted
		// at sequence 2: its record must never supply the
		// sequence for run-1's messages.
		dlg.mu.Lock()
		dlg.sendErr = &RuntimeError{Code: CodeOutcomeUnavailable, Phase: "candidate", Message: "run outcome unknown", RunID: "run-1", UncertainOwn: false}
		dlg.mu.Unlock()
		if _, err := svc.SendMessage(context.Background(), res.SessionID, SendMessageRequest{RequestID: "d-2", ExpectedStateSequence: 2, Input: "hello"}); !hasCode(err, CodeOutcomeUnavailable) {
			t.Fatalf("foreign SendMessage = %v, want outcome_unavailable", err)
		}
		// The fence blocks the feed, so clear it for the read:
		// the foreign Run is terminal (the fake reconciler
		// reports nothing, so clear the fence directly).
		sess, status := svc.lookup(res.SessionID)
		if status != lookupOK {
			t.Fatalf("lookup = %v, want ok", status)
		}
		sess.mu.Lock()
		sess.uncertain = false
		sess.uncertainRunID = ""
		sess.uncertainRequestID = ""
		sess.mu.Unlock()
		page, err := svc.Feed(context.Background(), res.SessionID, 0, "")
		if err != nil {
			t.Fatalf("Feed: %v", err)
		}
		for _, e := range page.Entries {
			if e.Kind == "message" && e.RunID == "run-1" && e.Sequence != 0 {
				t.Fatalf("iteration %d: run-1 message sequence = %d, want 0 (the foreign record overwrote it): %+v", i, e.Sequence, page.Entries)
			}
		}
	}
}

// The feed starts with the authored opening exactly once, and
// message entries carry their stable message IDs.
func TestFeedOpeningAndMessageIDs(t *testing.T) {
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
	if len(seen) != 5 {
		t.Fatalf("seen = %d entries, want 5 (opening + 2 messages + 2 actions)", len(seen))
	}
	if pages != 3 {
		t.Fatalf("pages = %d, want 3", pages)
	}
	opening := seen[0]
	if opening.Kind != "opening" || opening.Sequence != 0 || opening.Role != "assistant" || opening.Text != "Could you leave the parcel on the counter?" {
		t.Fatalf("opening = %+v, want the authored opening once, first", opening)
	}
	if seen[1].MessageID != "msg-1-user" || seen[2].MessageID != "msg-1-assistant" {
		t.Fatalf("message IDs = %q, %q, want msg-1-user, msg-1-assistant", seen[1].MessageID, seen[2].MessageID)
	}
	if seen[1].Text != "hello" || seen[2].Text != "Hello, traveller." {
		t.Fatalf("messages = %+v, want the turn's messages after the opening", seen[1:3])
	}
	// No entry appears twice across pages.
	keys := make(map[string]int)
	for _, e := range seen {
		k := e.Kind + "|" + e.MessageID + "|" + e.RunID + "|" + e.Text + "|" + itoa(int(e.Sequence))
		if e.Event != nil {
			k += "|" + e.Event.ElementID
		}
		keys[k]++
		if keys[k] > 1 {
			t.Fatalf("entry %+v appears %d times across pages", e, keys[k])
		}
	}
}
