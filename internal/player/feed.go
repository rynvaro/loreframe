package player

import (
	"context"
	"encoding/json"
	"strconv"
)

// Feed bounds. A feed page is paginated by offset cursor and by
// encoded byte budget: it never silently discards required history
// (the caller pages forward with nextCursor), and a single page
// never exceeds MaxFeedPageBytes.
const (
	// DefaultFeedLimit is the page size when the caller does not
	// specify one.
	DefaultFeedLimit = 50
	// MaxFeedLimit is the largest page size a caller may request.
	MaxFeedLimit = 100
	// MaxFeedPageBytes bounds one encoded feed page.
	MaxFeedPageBytes = 1 << 20
)

// FeedEntry is one committed feed entry: a committed dialogue
// message or a committed action event. Sequence is the committed
// state sequence the entry belongs to (the dialogue admission
// sequence for a message, the committed sequence for an action
// event); entries sort by sequence, with action events before
// messages at the same sequence. RunID is the Axiom Run that
// produced a message, or empty for an action event.
type FeedEntry struct {
	Kind     string       `json:"kind"`
	Sequence int64        `json:"sequence"`
	RunID    string       `json:"runId,omitempty"`
	Role     string       `json:"role,omitempty"`
	Text     string       `json:"text,omitempty"`
	Event    *ActionEvent `json:"event,omitempty"`
}

// FeedPage is one bounded page of committed feed entries, in
// committed order. NextCursor is the offset to pass for the next
// page, or empty when this page is the last.
type FeedPage struct {
	Entries    []FeedEntry `json:"entries"`
	NextCursor string      `json:"nextCursor,omitempty"`
}

// Feed returns one page of the committed feed of a play session:
// committed action events and committed dialogue messages, in
// committed order. It is read-only inspection: it never starts a
// Run and never changes session state, except that it expires an
// idle session and reconciles a fenced uncertain outcome first,
// like Inspect. An uncertain session whose Run is still active or
// unverifiable reports outcome_unavailable; a closed session
// reports session_not_found (or session_closed when fenced for
// cleanup). limit selects the page size (zero selects the default,
// larger than MaxFeedLimit is clamped); cursor is the offset
// returned by a previous page, or empty for the first page.
func (s *Service) Feed(ctx context.Context, sessionID string, limit int, cursor string) (*FeedPage, error) {
	if sessionID == "" {
		return nil, errRequest(CodeInvalidInput, "sessionId is required")
	}
	if limit <= 0 {
		limit = DefaultFeedLimit
	}
	if limit > MaxFeedLimit {
		limit = MaxFeedLimit
	}
	offset := 0
	if cursor != "" {
		n, err := strconv.Atoi(cursor)
		if err != nil || n < 0 {
			return nil, errRequest(CodeInvalidInput, "cursor %q is not a valid offset", cursor)
		}
		offset = n
	}
	sess, status := s.lookup(sessionID)
	switch status {
	case lookupNotFound:
		return nil, errRequest(CodeSessionNotFound, "session %q does not exist", sessionID)
	case lookupFenced:
		return nil, errRequest(CodeSessionClosed, "session %q is closed for cleanup", sessionID)
	}
	if !sess.gate.TryLock() {
		// Busy: read the committed feed without expiring or
		// reconciling, like the busy Inspect snapshot. An
		// uncertain session still reports the fence.
		if _, _, uncertain := sess.lifecycleState(); uncertain {
			return nil, uncertainFenceError(sessionID, sess.uncertainRun())
		}
		return s.assembleFeed(ctx, sess, limit, offset)
	}
	// expireIfIdle returns nil with the gate held, or an error
	// with the gate released.
	if err := s.expireIfIdle(ctx, sess); err != nil {
		return nil, err
	}
	defer sess.gate.Unlock()
	if err := s.reconcileIfUncertain(sess); err != nil {
		return nil, err
	}
	return s.assembleFeed(ctx, sess, limit, offset)
}

// assembleFeed builds one feed page from the committed events,
// committed dialogue records and the dialogue history. The caller
// must hold the session gate or know no operation is in flight;
// the read itself takes the session mutex. The dialogue history is
// read from the DialogueService: an unconfigured service means no
// committed messages exist, so the feed is actions only.
func (s *Service) assembleFeed(ctx context.Context, sess *Session, limit, offset int) (*FeedPage, error) {
	sess.mu.Lock()
	events := make([]*ActionEvent, len(sess.events))
	for i, e := range sess.events {
		events[i] = e.clone()
	}
	turnSeq := make(map[string]int64, len(sess.records))
	for _, rec := range sess.records {
		if rec.kind == requestKindDialogue && rec.dialogueRunID != "" {
			turnSeq[rec.dialogueRunID] = rec.dialogueSequence
		}
	}
	dialogueID := sess.dialogueSessionID
	dialogue := s.cfg.Dialogue
	sess.mu.Unlock()

	var history []DialogueHistoryMessage
	if dialogue != nil {
		h, err := dialogue.History(ctx, dialogueID)
		if err != nil {
			return nil, errCandidate(CodeExecutionFailed, "dialogue history cannot be read: %v", err)
		}
		history = h
	}

	// Merge the two committed streams in committed order: action
	// events sort by their committed sequence, messages by their
	// admission sequence; at the same sequence the event comes
	// first (the event committed the state the turn was admitted
	// on). A message whose Run has no retained record — the
	// record may have been a replay, or the turn predates the
	// retained record — keeps the previous message's sequence,
	// so it never sorts before the conversation it belongs to.
	entries := make([]FeedEntry, 0, len(events)+len(history))
	ei, mi := 0, 0
	msgSeq := int64(0)
	for ei < len(events) || mi < len(history) {
		// The sequence of the next message to emit: its
		// admission sequence when its Run has a retained record,
		// else the previous message's sequence, so it never
		// sorts before the conversation it belongs to.
		nextMsgSeq := msgSeq
		if mi < len(history) {
			if seq, ok := turnSeq[history[mi].RunID]; ok {
				nextMsgSeq = seq
			}
		}
		var next FeedEntry
		switch {
		case mi >= len(history):
			next = FeedEntry{Kind: "action", Sequence: events[ei].Sequence, Event: events[ei]}
			ei++
		case ei >= len(events):
			msgSeq = nextMsgSeq
			msg := history[mi]
			next = FeedEntry{Kind: "message", Sequence: msgSeq, RunID: msg.RunID, Role: msg.Role, Text: msg.Text}
			mi++
		case events[ei].Sequence <= nextMsgSeq:
			next = FeedEntry{Kind: "action", Sequence: events[ei].Sequence, Event: events[ei]}
			ei++
		default:
			msgSeq = nextMsgSeq
			msg := history[mi]
			next = FeedEntry{Kind: "message", Sequence: msgSeq, RunID: msg.RunID, Role: msg.Role, Text: msg.Text}
			mi++
		}
		entries = append(entries, next)
	}

	// Page by offset and by encoded byte budget. The budget
	// counts the encoded entry plus a comma; a page always
	// carries at least one entry even when that entry alone
	// exceeds the budget (a single committed entry is never
	// dropped).
	page := &FeedPage{Entries: []FeedEntry{}}
	bytes := 2 // the enclosing object and array brackets
	for i := offset; i < len(entries) && len(page.Entries) < limit; i++ {
		raw, err := json.Marshal(entries[i])
		if err != nil {
			return nil, errCandidate(CodeExecutionFailed, "feed entry cannot be serialized: %v", err)
		}
		if len(page.Entries) > 0 && bytes+len(raw)+1 > MaxFeedPageBytes {
			break
		}
		bytes += len(raw) + 1
		page.Entries = append(page.Entries, entries[i])
	}
	if offset+len(page.Entries) < len(entries) {
		page.NextCursor = strconv.Itoa(offset + len(page.Entries))
	}
	return page, nil
}
