package player

import (
	"context"
	"encoding/json"
	"strconv"
	"unicode/utf8"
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
	// MaxFeedChunkBytes bounds one message chunk in raw bytes. A
	// chunk encodes to at most six times its raw size (Go JSON
	// escaping of "<", ">" and "&"), so 128 KiB raw is at most
	// ~768 KiB encoded plus the entry envelope: every chunk fits
	// the page budget, and the single-entry exception can never
	// carry an entry past the HTTP cap. A 1 MiB reply splits into
	// 8 chunks.
	MaxFeedChunkBytes = 128 << 10
)

// FeedEntry is one committed feed entry: a committed dialogue
// message or a committed action event. Sequence is the committed
// state sequence the entry belongs to (the dialogue admission
// sequence for a message, the committed sequence for an action
// event); entries sort by sequence, with action events before
// messages at the same sequence. RunID is the Axiom Run that
// produced a message, or empty for an action event. MessageID is
// the stable committed message identity, carried from History;
// the opening and action events have none. ChunkIndex/ChunkTotal
// split a long message into bounded chunks that each fit the page
// budget: a whole message has both zero; a chunked message carries
// its index (0-based) and the chunk count. The client reassembles
// chunks by MessageID plus chunk index — the first chunk omits
// its index, which means 0 — never by RunID alone: one Run
// identifies both the user message and the assistant reply of
// its turn, so RunID cannot tell their chunks apart.
type FeedEntry struct {
	Kind       string       `json:"kind"`
	Sequence   int64        `json:"sequence"`
	RunID      string       `json:"runId,omitempty"`
	MessageID  string       `json:"messageId,omitempty"`
	Role       string       `json:"role,omitempty"`
	Text       string       `json:"text,omitempty"`
	Event      *ActionEvent `json:"event,omitempty"`
	ChunkIndex int          `json:"chunkIndex,omitempty"`
	ChunkTotal int          `json:"chunkTotal,omitempty"`
}

// FeedPage is one bounded page of committed feed entries, in
// committed order. NextCursor is the offset to pass for the next
// page, or empty when this page is the last.
type FeedPage struct {
	Entries    []FeedEntry `json:"entries"`
	NextCursor string      `json:"nextCursor,omitempty"`
}

// Feed returns one page of the committed feed of a play session:
// the authored opening once, then committed action events and
// committed dialogue messages, in committed order. It is
// read-only inspection: it never starts a Run and never changes
// session state, except that it expires an idle session and
// reconciles a fenced uncertain outcome first, like Inspect. An
// uncertain session whose Run is still active or unverifiable
// reports outcome_unavailable; a closed session reports
// session_not_found (or session_closed when fenced for cleanup);
// a session with an operation in flight reports busy, so the
// feed is never assembled from a snapshot that races with a
// publishing Run. limit selects the page size (zero selects the
// default, larger than MaxFeedLimit is clamped); cursor is the
// offset returned by a previous page, or empty for the first page.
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
		// Busy: the feed is not assembled without the gate. A
		// turn sequence snapshot taken before the history read
		// would race with the operation in flight, so a message
		// could publish under the previous sequence and offset
		// pages could reorder or duplicate. Lifecycle errors
		// come first, like the busy Inspect path.
		closed, fenced, uncertain := sess.lifecycleState()
		if closed {
			return nil, errRequest(CodeSessionNotFound, "session %q does not exist", sessionID)
		}
		if fenced || sess.isClosing() {
			return nil, errRequest(CodeSessionClosed, "session %q is closed for cleanup", sessionID)
		}
		if uncertain {
			return nil, uncertainFenceError(sess, sess.uncertainRun())
		}
		return nil, errOperation(CodeBusy, "session %q has an operation in flight", sessionID)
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
// must hold the session gate, so the turn sequence snapshot and
// the history read are coherent: no operation is in flight while
// they are taken. The dialogue history is read from the
// DialogueService: an unconfigured service means no committed
// messages exist, so the feed is actions only (plus the opening).
func (s *Service) assembleFeed(ctx context.Context, sess *Session, limit, offset int) (*FeedPage, error) {
	sess.mu.Lock()
	events := make([]*ActionEvent, len(sess.events))
	for i, e := range sess.events {
		events[i] = e.clone()
	}
	// Only verified own admitted records correlate a message
	// with its admission sequence: a foreign failed record keeps
	// outcome_unavailable as its final error and must never
	// supply the sequence for a Run another turn admitted, and
	// an own uncertain record has no published message yet.
	turnSeq := make(map[string]int64, len(sess.records))
	for _, rec := range sess.records {
		if rec.kind != requestKindDialogue || rec.dialogueRunID == "" {
			continue
		}
		if rec.err != nil && rec.err.Code == CodeOutcomeUnavailable {
			continue
		}
		turnSeq[rec.dialogueRunID] = rec.dialogueSequence
	}
	dialogueID := sess.dialogueSessionID
	opening := sess.def.Opening.Text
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

	// Messages without a verified own admitted record are
	// withheld, not published under a guessed sequence: their
	// correlation is unknown, and a guessed sequence would
	// reorder or duplicate offset pages. They appear on a later
	// page once their record lands.
	messages := make([]DialogueHistoryMessage, 0, len(history))
	for _, msg := range history {
		if _, ok := turnSeq[msg.RunID]; ok {
			messages = append(messages, msg)
		}
	}

	// Merge the two committed streams in committed order: action
	// events sort by their committed sequence, messages by their
	// admission sequence; at the same sequence the event comes
	// first (the event committed the state the turn was admitted
	// on). The authored opening leads the feed exactly once, at
	// sequence 0, before any committed entry.
	entries := make([]FeedEntry, 0, len(events)+len(messages)+1)
	if opening != "" {
		entries = append(entries, FeedEntry{Kind: "opening", Sequence: 0, Role: "assistant", Text: opening})
	}
	ei, mi := 0, 0
	for ei < len(events) || mi < len(messages) {
		// The sequence of the next message to emit: its
		// verified admission sequence.
		nextMsgSeq := int64(0)
		if mi < len(messages) {
			nextMsgSeq = turnSeq[messages[mi].RunID]
		}
		var next FeedEntry
		switch {
		case mi >= len(messages):
			next = FeedEntry{Kind: "action", Sequence: events[ei].Sequence, Event: events[ei]}
			ei++
		case ei >= len(events):
			msg := messages[mi]
			next = FeedEntry{Kind: "message", Sequence: nextMsgSeq, RunID: msg.RunID, MessageID: msg.MessageID, Role: msg.Role, Text: msg.Text}
			mi++
		case events[ei].Sequence <= nextMsgSeq:
			next = FeedEntry{Kind: "action", Sequence: events[ei].Sequence, Event: events[ei]}
			ei++
		default:
			msg := messages[mi]
			next = FeedEntry{Kind: "message", Sequence: nextMsgSeq, RunID: msg.RunID, MessageID: msg.MessageID, Role: msg.Role, Text: msg.Text}
			mi++
		}
		entries = append(entries, next)
	}

	// Split long messages into bounded chunks before paging, so
	// the single-entry exception can never carry an entry past
	// the page budget: a chunked message is still one committed
	// message, reassembled by the client from its chunks by
	// MessageID plus chunk index (the first index omitted means
	// 0), never by RunID alone. The chunked list is
	// deterministic, so offset paging stays stable.
	chunked := make([]FeedEntry, 0, len(entries))
	for _, e := range entries {
		chunked = append(chunked, chunkFeedEntry(e)...)
	}
	entries = chunked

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

// chunkFeedEntry splits one entry's text into raw-byte chunks of
// at most MaxFeedChunkBytes, aligned to UTF-8 boundaries. Entries
// without text (action events) and short messages pass through
// unchanged, with ChunkIndex/ChunkTotal zero: a whole message
// carries no chunk fields. A chunked message keeps its RunID,
// MessageID, sequence and role on every chunk, so the client
// reassembles its chunks by MessageID plus chunk index (the first
// chunk's index is omitted, which means 0). RunID alone cannot
// identify a message's chunks: one Run identifies both the user
// message and the assistant reply of its turn.
func chunkFeedEntry(e FeedEntry) []FeedEntry {
	if len(e.Text) <= MaxFeedChunkBytes {
		return []FeedEntry{e}
	}
	parts := splitUTF8(e.Text, MaxFeedChunkBytes)
	out := make([]FeedEntry, 0, len(parts))
	for i, part := range parts {
		c := e
		c.Text = part
		c.ChunkIndex = i
		c.ChunkTotal = len(parts)
		out = append(out, c)
	}
	return out
}

// splitUTF8 splits s into pieces of at most size raw bytes, each
// cut at a UTF-8 rune boundary. A piece is never empty.
func splitUTF8(s string, size int) []string {
	var parts []string
	for len(s) > size {
		cut := size
		for cut > 0 && s[cut]&0xC0 == 0x80 {
			cut--
		}
		if cut == 0 {
			// The first rune alone is longer than the chunk:
			// impossible for valid UTF-8 (at most 4 bytes), but
			// take one rune rather than loop forever.
			_, w := utf8.DecodeRuneInString(s)
			cut = w
		}
		parts = append(parts, s[:cut])
		s = s[cut:]
	}
	if len(s) > 0 {
		parts = append(parts, s)
	}
	return parts
}
