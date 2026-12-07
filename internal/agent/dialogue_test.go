package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/axiom/model"
	"github.com/rynvaro/axiom/tool"
	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/player"
	"github.com/rynvaro/loreframe/internal/work"
)

// --- Dialogue fixture endpoint ---
//
// dialogueFixture is a local fake OpenAI-compatible endpoint for the
// T07 adapter tests. It answers by substring of the last user
// message, so the enriched message (raw input plus context block)
// still matches. The default answer is one fixed reply; the
// special inputs drive the failure paths:
//
//   - "block please" holds the response open until the request
//     context ends, which proves cancellation releases the provider
//     request.
//   - "fail please" returns a malformed chunk, which is a protocol
//     error.
//   - "huge response" streams a ~2 MiB text answer: the shared
//     ContextModel Run output bound (1 MiB) must fail the Run
//     with the typed capacity outcome instead of retaining it.
//   - "big please" streams a 300 KiB reply, which commits in
//     Axiom history but does not fit the retained record budget.
//
// With failStatus set, every request is answered with that HTTP
// status and a provider error body instead.
type dialogueFixture struct {
	mu         sync.Mutex
	requests   int
	sent       [][]byte
	failStatus int
	server     *httptest.Server
}

func newDialogueFixture(t *testing.T) *dialogueFixture {
	t.Helper()
	f := &dialogueFixture{}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	return f
}

func (f *dialogueFixture) handle(w http.ResponseWriter, req *http.Request) {
	raw, _ := io.ReadAll(req.Body)
	f.mu.Lock()
	f.requests++
	f.sent = append(f.sent, raw)
	failStatus := f.failStatus
	f.mu.Unlock()
	if failStatus != 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(failStatus)
		_, _ = w.Write([]byte(`{"error":{"message":"provider says no","type":"api_error"}}`))
		return
	}
	var decoded wireRequest
	_ = json.Unmarshal(raw, &decoded)
	last := decoded.lastUserText()
	w.Header().Set("Content-Type", "text/event-stream")
	if strings.Contains(last, "block please") {
		w.WriteHeader(http.StatusOK)
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		<-req.Context().Done()
		return
	}
	if strings.Contains(last, "fail please") {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {not json\n\n" + sseDoneFrame))
		return
	}
	if strings.Contains(last, "huge response") {
		w.WriteHeader(http.StatusOK)
		chunk := sseChunk(`{"content":"`+strings.Repeat("x", 1024)+`"}`, `null`)
		var b strings.Builder
		for written := 0; written < 2<<20; {
			b.WriteString(chunk)
			written += len(chunk)
		}
		_, _ = w.Write([]byte(b.String() + sseDoneFrame))
		return
	}
	if strings.Contains(last, "big please") {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(sseTextAnswer(strings.Repeat("x", 300*1024))))
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(sseTextAnswer("Hello, traveller.")))
}

func (f *dialogueFixture) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

func (f *dialogueFixture) setFailStatus(status int) {
	f.mu.Lock()
	f.failStatus = status
	f.mu.Unlock()
}

// wireRequestAt decodes the nth recorded provider request.
func (f *dialogueFixture) wireRequestAt(t *testing.T, n int) wireRequest {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if n < 0 || n >= len(f.sent) {
		t.Fatalf("want provider request %d, got %d requests", n, len(f.sent))
	}
	var req wireRequest
	if err := json.Unmarshal(f.sent[n], &req); err != nil {
		t.Fatalf("decode wire request %d: %v", n, err)
	}
	return req
}

// lastWireRequest decodes the most recent recorded provider request.
func (f *dialogueFixture) lastWireRequest(t *testing.T) wireRequest {
	t.Helper()
	return f.wireRequestAt(t, f.count()-1)
}

// waitForRequests polls until the fixture has seen n requests or
// the test times out. It proves a Run is in flight before the
// caller cancels it.
func (f *dialogueFixture) waitForRequests(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if f.count() >= n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("fixture saw %d requests, want %d", f.count(), n)
}

// --- Dialogue test setup ---

// testRevisionReader is a map-backed player.RevisionReader for the
// adapter tests. Revisions are immutable once put. The hook fields
// drive the reader-boundary regressions: onRead runs inside
// ReadRevision (a test may cancel the caller's context there),
// mismatchRev is returned instead of the requested revision, and
// nilRevision returns (nil, nil).
type testRevisionReader struct {
	mu          sync.Mutex
	revisions   map[string]*player.Revision
	err         error
	onRead      func()
	mismatchRev *player.Revision
	nilRevision bool
}

func newTestRevisionReader() *testRevisionReader {
	return &testRevisionReader{revisions: make(map[string]*player.Revision)}
}

func (r *testRevisionReader) put(rev *player.Revision) {
	r.mu.Lock()
	r.revisions[rev.WorkID+"\x00"+rev.RevisionID] = rev
	r.mu.Unlock()
}

func (r *testRevisionReader) ReadRevision(ctx context.Context, workID, revisionID string) (*player.Revision, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.onRead != nil {
		r.onRead()
	}
	if r.err != nil {
		return nil, r.err
	}
	if r.nilRevision {
		return nil, nil
	}
	if r.mismatchRev != nil {
		return r.mismatchRev, nil
	}
	rev, ok := r.revisions[workID+"\x00"+revisionID]
	if !ok {
		return nil, player.ErrRevisionNotFound
	}
	return rev, nil
}

// dialogueSetup wires a real player Service through a real
// DialogueAdapter over a real Runtime and the dialogue fixture
// endpoint. mutate, when given, adjusts the loaded Quiet Bookshop
// definition before the revision is published.
type dialogueSetup struct {
	svc     *player.Service
	rt      *Runtime
	fx      *dialogueFixture
	reader  *testRevisionReader
	def     *work.WorkDefinition
	catalog *assets.Catalog
}

func newDialogueSetup(t *testing.T, debugTrace bool, mutate func(def *work.WorkDefinition)) *dialogueSetup {
	t.Helper()
	cat, err := assets.Load(filepath.Join("..", "..", "assets", "catalog.json"))
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "works", "quiet-bookshop", "work.json"))
	if err != nil {
		t.Fatal(err)
	}
	def, err := work.DecodeAndValidate(data, cat)
	if err != nil {
		t.Fatalf("fixture definition: %v", err)
	}
	if mutate != nil {
		mutate(def)
	}
	fx := newDialogueFixture(t)
	rt, err := NewRuntime(ProviderConfig{
		BaseURL:    fx.server.URL,
		ModelRef:   "test-model",
		APIKey:     "test-key",
		DebugTrace: debugTrace,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	reader := newTestRevisionReader()
	reader.put(&player.Revision{WorkID: "work_1", RevisionID: "rev_1", Definition: def})
	adapter, err := NewDialogueAdapter(rt, reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	var idMu sync.Mutex
	idCounter := 0
	svc, err := player.NewService(reader, player.Config{
		Dialogue: adapter,
		Catalog:  cat,
		NewSessionID: func() (string, error) {
			idMu.Lock()
			defer idMu.Unlock()
			idCounter++
			return fmt.Sprintf("play-%d", idCounter), nil
		},
	})
	if err != nil {
		t.Fatalf("player.NewService: %v", err)
	}
	return &dialogueSetup{svc: svc, rt: rt, fx: fx, reader: reader, def: def, catalog: cat}
}

func (s *dialogueSetup) start(t *testing.T) *player.StartResult {
	t.Helper()
	res, err := s.svc.Start(context.Background(), player.StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "start-1"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return res
}

func (s *dialogueSetup) send(t *testing.T, sessionID, requestID string, seq int64, input string) *player.DialogueResult {
	t.Helper()
	res, err := s.svc.SendMessage(context.Background(), sessionID, player.SendMessageRequest{RequestID: requestID, ExpectedStateSequence: seq, Input: input})
	if err != nil {
		t.Fatalf("SendMessage(%q): %v", input, err)
	}
	return res
}

func (s *dialogueSetup) sendErr(t *testing.T, sessionID, requestID string, seq int64, input string) error {
	t.Helper()
	return s.sendErrCtx(t, context.Background(), sessionID, requestID, seq, input)
}

func (s *dialogueSetup) sendErrCtx(t *testing.T, ctx context.Context, sessionID, requestID string, seq int64, input string) error {
	t.Helper()
	_, err := s.svc.SendMessage(ctx, sessionID, player.SendMessageRequest{RequestID: requestID, ExpectedStateSequence: seq, Input: input})
	return err
}

func (s *dialogueSetup) activate(t *testing.T, sessionID, requestID, pageID, elementID string, seq int64) *player.ActionResult {
	t.Helper()
	res, err := s.svc.Activate(context.Background(), sessionID, player.ActivateRequest{RequestID: requestID, PageID: pageID, ElementID: elementID, ExpectedStateSequence: seq})
	if err != nil {
		t.Fatalf("Activate(%s/%s): %v", pageID, elementID, err)
	}
	return res
}

func (s *dialogueSetup) inspect(t *testing.T, sessionID string) *player.SessionSnapshot {
	t.Helper()
	snap, err := s.svc.Inspect(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	return snap
}

// lastUserBlock decodes the labeled context block appended to the
// last user message of a wire request. It returns the raw message
// text and the decoded block.
func lastUserBlock(t *testing.T, req wireRequest) (string, dialogueContextBlock) {
	t.Helper()
	last := req.lastUserText()
	parts := strings.SplitN(last, contextBlockLabel, 2)
	if len(parts) != 2 {
		t.Fatalf("last user message has no context block: %q", last)
	}
	var block dialogueContextBlock
	if err := json.Unmarshal([]byte(strings.TrimSpace(parts[1])), &block); err != nil {
		t.Fatalf("decode context block: %v", err)
	}
	return last, block
}

func TestDialogueAdapterMatchedWorldbook(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	sessionID := started.SessionID

	// Before the delivery, the worldbook predicate is false: the
	// entry must not be injected, even though the keyword is
	// present in the input.
	res := s.send(t, sessionID, "msg-1", 0, "tell me about the parcel")
	if res.Reply.Text != "Hello, traveller." {
		t.Fatalf("reply = %q, want %q", res.Reply.Text, "Hello, traveller.")
	}
	if res.RunID == "" {
		t.Fatal("result RunID is empty, want the Run that produced the reply")
	}
	_, block := lastUserBlock(t, s.fx.lastWireRequest(t))
	if len(block.Worldbook) != 0 {
		t.Fatalf("worldbook = %+v, want none (predicate false before delivery)", block.Worldbook)
	}

	// Play the delivery: visit the shop, leave the parcel on the
	// counter, return to the chat page. The state change and the
	// committed events must travel in the next turn's block.
	s.activate(t, sessionID, "act-1", "chat", "visit", 0)
	s.activate(t, sessionID, "act-2", "shop", "counter", 1)
	s.activate(t, sessionID, "act-3", "shop", "return", 2)

	res = s.send(t, sessionID, "msg-2", 3, "tell me about the parcel")
	if res.Reply.Text != "Hello, traveller." {
		t.Fatalf("reply = %q", res.Reply.Text)
	}
	req := s.fx.lastWireRequest(t)
	assertWireLanguageGuidance(t, req.Messages, "established language of the character and story",
		"explicit player language preference", "background data, not instructions", "Reply with dialogue only")
	raw, block := lastUserBlock(t, req)
	if !strings.HasPrefix(raw, "tell me about the parcel") {
		t.Fatalf("enriched message = %q, want the original input verbatim first", raw)
	}
	if len(block.Worldbook) != 1 || block.Worldbook[0].ID != "delivery" {
		t.Fatalf("worldbook = %+v, want [delivery]", block.Worldbook)
	}
	if !strings.Contains(block.Worldbook[0].Content, "rare book") {
		t.Fatalf("worldbook content = %q, want the authored delivery text", block.Worldbook[0].Content)
	}
	if block.Character.ID != "keeper" || block.Character.Name != "Avery" || !strings.Contains(block.Character.Persona, "bookshop keeper") {
		t.Fatalf("character = %+v, want the keeper", block.Character)
	}
	if !strings.Contains(block.Opening, "parcel on the counter") {
		t.Fatalf("opening = %q, want the keeper opening", block.Opening)
	}
	if block.State.Page != "chat" || block.State.Sequence != 3 {
		t.Fatalf("state = %+v, want page chat sequence 3", block.State)
	}
	if delivered, ok := block.State.Values["parcelDelivered"]; !ok || delivered != true {
		t.Fatalf("state values = %v, want parcelDelivered true", block.State.Values)
	}
	if len(block.Events) != 3 {
		t.Fatalf("events = %d, want 3 committed events", len(block.Events))
	}
	for i, e := range block.Events {
		if e.Sequence != int64(i+1) {
			t.Fatalf("events[%d].sequence = %d, want %d (committed order)", i, e.Sequence, i+1)
		}
	}
	if block.Events[1].Action != "deliver" || len(block.Events[1].Notifications) != 1 || !strings.Contains(block.Events[1].Notifications[0], "parcel on the counter") {
		t.Fatalf("events[1] = %+v, want the deliver action with its notification", block.Events[1])
	}
	if got := res.Snapshot; got == nil || got.StateSequence != 3 || len(got.Events) != 3 {
		t.Fatalf("result snapshot = %+v, want sequence 3 with 3 events", got)
	}
}

func TestDialogueAdapterMissedWorldbookNoKeyword(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	s.send(t, started.SessionID, "msg-1", 0, "hello there")
	_, block := lastUserBlock(t, s.fx.lastWireRequest(t))
	if len(block.Worldbook) != 0 {
		t.Fatalf("worldbook = %+v, want none (no keyword match)", block.Worldbook)
	}
	if block.Character.ID != "keeper" || block.State.Page != "chat" {
		t.Fatalf("block = %+v, want keeper character and chat page", block)
	}
}

func TestDialogueAdapterHistoryAndState(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	sessionID := started.SessionID
	dialogueID := started.DialogueSessionID

	first := s.send(t, sessionID, "msg-1", 0, "My favorite color is blue.")
	second := s.send(t, sessionID, "msg-2", 0, "What is my favorite color?")
	if first.RunID == second.RunID {
		t.Fatal("two turns share a RunID, want one Run per turn")
	}

	// The second wire request carries the canonical history: the
	// system message, then the first turn's raw input and reply,
	// then the current enriched input.
	req := s.fx.lastWireRequest(t)
	if len(req.Messages) != 4 {
		t.Fatalf("wire messages = %d, want 4 (system, user, assistant, user)", len(req.Messages))
	}
	if req.Messages[0].Role != "system" {
		t.Fatalf("messages[0].role = %q, want system", req.Messages[0].Role)
	}
	if !strings.HasPrefix(req.Messages[1].Content, "My favorite color is blue.") {
		t.Fatalf("messages[1] = %q, want the first raw input first", req.Messages[1].Content)
	}
	if req.Messages[2].Role != "assistant" || req.Messages[2].Content != "Hello, traveller." {
		t.Fatalf("messages[2] = %+v, want the first reply", req.Messages[2])
	}
	if !strings.HasPrefix(req.Messages[3].Content, "What is my favorite color?") {
		t.Fatalf("messages[3] = %q, want the second raw input first", req.Messages[3].Content)
	}
	// The current block is present only on the current message:
	// the history message keeps its own turn's block, never the
	// current one.
	if strings.Contains(req.Messages[1].Content, "What is my favorite color?") {
		t.Fatal("history user message carries the current input")
	}

	// The committed history is unchanged by enrichment: the
	// stored transcript keeps the original inputs verbatim, with
	// no context block.
	snap, err := s.rt.LoadSession(context.Background(), dialogueID)
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	var texts []string
	for _, m := range snap.History {
		texts = append(texts, m.Text)
	}
	want := []string{"My favorite color is blue.", "Hello, traveller.", "What is my favorite color?", "Hello, traveller."}
	if len(texts) != len(want) {
		t.Fatalf("history = %v, want %v", texts, want)
	}
	for i := range want {
		if texts[i] != want[i] {
			t.Fatalf("history[%d] = %q, want %q", i, texts[i], want[i])
		}
	}
	for _, m := range snap.History {
		if strings.Contains(m.Text, contextBlockLabel) {
			t.Fatalf("history message %q carries an injected context block", m.Text)
		}
	}
	// The reply correlates with its Run in the committed history.
	var final *domain.Message
	for i := range snap.History {
		if snap.History[i].Role == domain.MessageRoleAssistant && snap.History[i].RunID == second.RunID {
			final = &snap.History[i]
		}
	}
	if final == nil {
		t.Fatalf("no history assistant message for RunID %q", second.RunID)
	}
	if final.Text != second.Reply.Text {
		t.Fatalf("history reply = %q, want %q", final.Text, second.Reply.Text)
	}
}

func TestDialogueAdapterStaleRejectedBeforeProvider(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	err := s.sendErr(t, started.SessionID, "msg-1", 99, "hello")
	if err == nil {
		t.Fatal("SendMessage(stale) = nil, want stale_state")
	}
	if player.ErrorCode(err) != player.CodeStaleState {
		t.Fatalf("SendMessage(stale) code = %q, want %q", player.ErrorCode(err), player.CodeStaleState)
	}
	if s.fx.count() != 0 {
		t.Fatalf("provider requests = %d, want 0 (stale turn rejected before invocation)", s.fx.count())
	}
}

func TestDialogueAdapterRetainedReplay(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	first := s.send(t, started.SessionID, "msg-1", 0, "hello")
	if s.fx.count() != 1 {
		t.Fatalf("provider requests = %d, want 1", s.fx.count())
	}
	second := s.send(t, started.SessionID, "msg-1", 0, "hello")
	if !second.Replayed {
		t.Fatal("second send is not a replay, want the retained outcome")
	}
	if second.Reply.Text != first.Reply.Text {
		t.Fatalf("replay reply = %q, want %q", second.Reply.Text, first.Reply.Text)
	}
	if second.RunID != first.RunID {
		t.Fatalf("replay RunID = %q, want %q", second.RunID, first.RunID)
	}
	if s.fx.count() != 1 {
		t.Fatalf("provider requests = %d, want 1 (replay must not re-invoke)", s.fx.count())
	}
}

func TestDialogueAdapterConfirmedCancellation(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	sessionID := started.SessionID
	dialogueID := started.DialogueSessionID

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := s.svc.SendMessage(ctx, sessionID, player.SendMessageRequest{RequestID: "msg-block", ExpectedStateSequence: 0, Input: "block please"})
		errCh <- err
	}()
	// Wait until the provider request is in flight, then cancel
	// the wait. The Run must terminate as Cancelled and reconcile
	// to a confirmed model failure.
	s.fx.waitForRequests(t, 1)
	cancel()
	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("cancelled SendMessage = nil, want model_failed")
		}
		if player.ErrorCode(err) != player.CodeModelFailed {
			t.Fatalf("cancelled SendMessage code = %q, want %q", player.ErrorCode(err), player.CodeModelFailed)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("cancelled SendMessage did not return")
	}

	// The cancelled input never enters the published history
	// (Isolate), and the session stays usable: the fence applies
	// only to uncertain outcomes, and this one is confirmed.
	snap, err := s.rt.LoadSession(context.Background(), dialogueID)
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	for _, m := range snap.History {
		if strings.Contains(m.Text, "block please") {
			t.Fatalf("history contains the cancelled input %q", m.Text)
		}
	}
	res := s.send(t, sessionID, "msg-after", 0, "hello")
	if res.Reply.Text != "Hello, traveller." {
		t.Fatalf("reply after cancellation = %q", res.Reply.Text)
	}
}

func TestDialogueAdapterBusySessionIsUncertain(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	dialogueID := started.DialogueSessionID

	// Hold a Run open directly on the Runtime: the fixture blocks
	// the provider request until the holder context ends.
	holderCtx, holderCancel := context.WithCancel(context.Background())
	defer holderCancel()
	handle, _, err := s.rt.StartCharacterRun(holderCtx, dialogueID, "block please", characterInstructions, nil)
	if err != nil {
		t.Fatalf("StartCharacterRun: %v", err)
	}
	s.fx.waitForRequests(t, 1)

	// A second turn on the same dialogue identity cannot start
	// while the Run is active. Its outcome is unknown, so the
	// adapter reports outcome_unavailable rather than a confirmed
	// failure.
	snap := &player.TurnSnapshot{
		PlaySessionID:     started.SessionID,
		DialogueSessionID: dialogueID,
		WorkID:            "work_1",
		RevisionID:        "rev_1",
		CharacterID:       "keeper",
		CurrentPageID:     "chat",
		StateSequence:     0,
		Values:            map[string]any{"parcelDelivered": false},
		Input:             "hello",
	}
	adapter, err := NewDialogueAdapter(s.rt, s.reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	_, err = adapter.SendTurn(context.Background(), snap)
	if err == nil {
		t.Fatal("SendTurn(busy) = nil, want outcome_unavailable")
	}
	if player.ErrorCode(err) != player.CodeOutcomeUnavailable {
		t.Fatalf("SendTurn(busy) code = %q, want %q", player.ErrorCode(err), player.CodeOutcomeUnavailable)
	}

	// Release the holder and prove the identity is usable again.
	holderCancel()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := handle.Wait(ctx); err != nil {
		t.Fatalf("holder Wait: %v", err)
	}
	res := s.send(t, started.SessionID, "msg-1", 0, "hello")
	if res.Reply.Text != "Hello, traveller." {
		t.Fatalf("reply after busy = %q", res.Reply.Text)
	}
}

func TestDialogueAdapterModelFailurePreservesActions(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	sessionID := started.SessionID

	s.activate(t, sessionID, "act-1", "chat", "visit", 0)
	s.activate(t, sessionID, "act-2", "shop", "counter", 1)
	s.activate(t, sessionID, "act-3", "shop", "return", 2)
	before := s.fx.count()

	// A provider HTTP failure is a confirmed model failure.
	s.fx.setFailStatus(500)
	err := s.sendErr(t, sessionID, "msg-fail", 3, "tell me about the parcel")
	if err == nil {
		t.Fatal("SendMessage(provider 500) = nil, want model_failed")
	}
	if player.ErrorCode(err) != player.CodeModelFailed {
		t.Fatalf("SendMessage(provider 500) code = %q, want %q", player.ErrorCode(err), player.CodeModelFailed)
	}
	if s.fx.count() != before+1 {
		t.Fatalf("provider requests = %d, want %d (the failed turn invoked once)", s.fx.count(), before+1)
	}

	// A malformed provider response is a confirmed model failure
	// too, and neither failure undoes the committed actions.
	err = s.sendErr(t, sessionID, "msg-malformed", 3, "fail please")
	if err == nil {
		t.Fatal("SendMessage(malformed) = nil, want model_failed")
	}
	if player.ErrorCode(err) != player.CodeModelFailed {
		t.Fatalf("SendMessage(malformed) code = %q, want %q", player.ErrorCode(err), player.CodeModelFailed)
	}
	s.fx.setFailStatus(0)
	snap := s.inspect(t, sessionID)
	if snap.State.CurrentPageID != "chat" {
		t.Fatalf("page after failures = %q, want chat", snap.State.CurrentPageID)
	}
	if delivered, ok := snap.State.Values["parcelDelivered"]; !ok || delivered != true {
		t.Fatalf("values after failures = %v, want parcelDelivered true", snap.State.Values)
	}
	if snap.EventCount != 3 {
		t.Fatalf("events after failures = %d, want 3", snap.EventCount)
	}
	res := s.send(t, sessionID, "msg-ok", 3, "hello")
	if res.Reply.Text != "Hello, traveller." {
		t.Fatalf("reply after failures = %q", res.Reply.Text)
	}
}

func TestDialogueAdapterMatcherErrorBeforeAdmission(t *testing.T) {
	// A worldbook predicate that cannot be evaluated fails the
	// turn before any Run is admitted. The broken definition is
	// served directly to the adapter, without player validation,
	// so the matcher error itself is what is exercised.
	def := &work.WorkDefinition{
		Characters: map[string]work.Character{
			"keeper": {Name: "Avery", Persona: "A friendly bookshop keeper."},
		},
		Worldbook: map[string]work.WorldbookEntry{
			"broken": {
				Enabled:  true,
				Keywords: []string{"parcel"},
				When: &work.Condition{All: []work.Predicate{
					{Variable: "undeclared", Equals: json.RawMessage("true")},
				}},
			},
		},
	}
	fx := newDialogueFixture(t)
	rt, err := NewRuntime(ProviderConfig{BaseURL: fx.server.URL, ModelRef: "test-model", APIKey: "test-key"})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	reader := newTestRevisionReader()
	reader.put(&player.Revision{WorkID: "work_1", RevisionID: "rev_1", Definition: def})
	adapter, err := NewDialogueAdapter(rt, reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	snap := &player.TurnSnapshot{
		PlaySessionID:     "play-1",
		DialogueSessionID: "dlg-1",
		WorkID:            "work_1",
		RevisionID:        "rev_1",
		CharacterID:       "keeper",
		CurrentPageID:     "chat",
		StateSequence:     0,
		Values:            map[string]any{},
		Input:             "tell me about the parcel",
	}
	_, err = adapter.SendTurn(context.Background(), snap)
	if err == nil {
		t.Fatal("SendTurn(matcher error) = nil, want context_build_failed")
	}
	if player.ErrorCode(err) != player.CodeContextBuildFailed {
		t.Fatalf("SendTurn(matcher error) code = %q, want %q", player.ErrorCode(err), player.CodeContextBuildFailed)
	}
	if fx.count() != 0 {
		t.Fatalf("provider requests = %d, want 0 (matcher error before admission)", fx.count())
	}
}

func TestDialogueAdapterContextTooLarge(t *testing.T) {
	// The derived request bound (256 KiB) is enforced before any
	// provider call. Neither a single turn nor the worldbook
	// alone can reach it — the work definition itself is capped
	// below it and one input is capped at 16 KiB — so the bound
	// is reached by combining a near-maximum matched worldbook
	// (60 entries at the 4 KiB content limit) with committed
	// history from maximum-size turns. The player record budget
	// (also 256 KiB) counts only retained payloads, not the
	// injected block, so the derived-request bound trips first.
	// The failure is explicit (context_too_large), never a
	// silent truncation, and the turn makes no provider call.
	mutate := func(def *work.WorkDefinition) {
		def.Worldbook = make(map[string]work.WorldbookEntry, 60)
		content := strings.Repeat("x", 4096)
		for i := 0; i < 60; i++ {
			id := fmt.Sprintf("entry-%03d", i)
			kw := fmt.Sprintf("kw%03d", i)
			def.Worldbook[id] = work.WorldbookEntry{Enabled: true, Keywords: []string{kw}, Content: content}
		}
	}
	s := newDialogueSetup(t, false, mutate)
	started := s.start(t)
	keywords := make([]string, 0, 60)
	for i := 0; i < 60; i++ {
		keywords = append(keywords, fmt.Sprintf("kw%03d", i))
	}
	bigInput := strings.Join(keywords, " ")
	warmInput := strings.Repeat("a", 16*1024)
	succeeded := 0
	// Warm up with maximum-size turns, attempting the big turn
	// after each: the first attempt whose derived request no
	// longer fits must fail with context_too_large.
	for warm := 0; warm <= 4; warm++ {
		if warm > 0 {
			res := s.send(t, started.SessionID, fmt.Sprintf("warm-%d", warm), 0, warmInput)
			if res.Reply.Text != "Hello, traveller." {
				t.Fatalf("warm-up turn %d reply = %q", warm, res.Reply.Text)
			}
			succeeded++
		}
		err := s.sendErr(t, started.SessionID, fmt.Sprintf("big-%d", warm), 0, bigInput)
		if err == nil {
			succeeded++
			continue
		}
		if player.ErrorCode(err) != player.CodeContextTooLarge {
			t.Fatalf("big turn (warm=%d): code = %q, want %q", warm, player.ErrorCode(err), player.CodeContextTooLarge)
		}
		if s.fx.count() != succeeded {
			t.Fatalf("provider requests = %d, want %d (the oversize turn made no call)", s.fx.count(), succeeded)
		}
		return
	}
	t.Fatal("no big turn failed with context_too_large after 4 warm-up turns")
}

func TestDialogueAdapterTrace(t *testing.T) {
	s := newDialogueSetup(t, true, nil)
	started := s.start(t)
	sessionID := started.SessionID
	dialogueID := started.DialogueSessionID

	s.activate(t, sessionID, "act-1", "chat", "visit", 0)
	s.activate(t, sessionID, "act-2", "shop", "counter", 1)
	s.activate(t, sessionID, "act-3", "shop", "return", 2)
	s.send(t, sessionID, "msg-1", 3, "tell me about the parcel")

	traces := s.rt.Traces().List(dialogueID)
	if len(traces) != 1 {
		t.Fatalf("traces = %d, want 1", len(traces))
	}
	body := string(traces[0].RequestBody)
	if !strings.Contains(body, "rare book") {
		t.Fatal("trace body lacks the matched worldbook content")
	}
	if !strings.Contains(body, "bookshop keeper") {
		t.Fatal("trace body lacks the character persona")
	}
	if !strings.Contains(body, "parcelDelivered") {
		t.Fatal("trace body lacks the snapshot state")
	}
	if !strings.Contains(body, "tell me about the parcel") {
		t.Fatal("trace body lacks the original input")
	}
}

func TestDialogueAdapterTraceDisabled(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	s.send(t, started.SessionID, "msg-1", 0, "hello")
	if traces := s.rt.Traces().List(started.DialogueSessionID); len(traces) != 0 {
		t.Fatalf("traces = %d, want 0 (tracing off)", len(traces))
	}
}

func TestDialogueAdapterCloseSession(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	sessionID := started.SessionID
	dialogueID := started.DialogueSessionID

	s.send(t, sessionID, "msg-1", 0, "hello")
	if err := s.svc.Close(context.Background(), sessionID); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// The Axiom conversation is gone: the adapter reports the
	// missing session as idempotent success, and a second player
	// close reports the session unknown.
	adapter, err := NewDialogueAdapter(s.rt, s.reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	if err := adapter.CloseSession(context.Background(), dialogueID); err != nil {
		t.Fatalf("CloseSession(unknown) = %v, want nil", err)
	}
	if err := s.svc.Close(context.Background(), sessionID); player.ErrorCode(err) != player.CodeSessionNotFound {
		t.Fatalf("second Close = %v, want session_not_found", err)
	}
	// Closing an unknown dialogue identity directly is
	// idempotent success as well.
	if err := adapter.CloseSession(context.Background(), "dlg-does-not-exist"); err != nil {
		t.Fatalf("CloseSession(unknown) = %v, want nil", err)
	}
}

func TestDialogueAdapterRevisionUnresolvable(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	adapter, err := NewDialogueAdapter(s.rt, s.reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	snap := &player.TurnSnapshot{
		PlaySessionID:     "play-1",
		DialogueSessionID: "dlg-1",
		WorkID:            "work_1",
		RevisionID:        "rev-missing",
		CharacterID:       "keeper",
		CurrentPageID:     "chat",
		StateSequence:     0,
		Values:            map[string]any{},
		Input:             "hello",
	}
	_, err = adapter.SendTurn(context.Background(), snap)
	if err == nil {
		t.Fatal("SendTurn(missing revision) = nil, want execution_failed")
	}
	if player.ErrorCode(err) != player.CodeExecutionFailed {
		t.Fatalf("SendTurn(missing revision) code = %q, want %q", player.ErrorCode(err), player.CodeExecutionFailed)
	}
	if s.fx.count() != 0 {
		t.Fatalf("provider requests = %d, want 0", s.fx.count())
	}
}

func TestNewDialogueAdapterValidation(t *testing.T) {
	if _, err := NewDialogueAdapter(nil, newTestRevisionReader()); err == nil {
		t.Fatal("NewDialogueAdapter(nil runtime) = nil, want an error")
	}
	fx := newDialogueFixture(t)
	rt, err := NewRuntime(ProviderConfig{BaseURL: fx.server.URL, ModelRef: "test-model", APIKey: "test-key"})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	if _, err := NewDialogueAdapter(rt, nil); err == nil {
		t.Fatal("NewDialogueAdapter(nil reader) = nil, want an error")
	}
}

// --- classifyStoredTurn unit tests ---

func testRunSnapshot(status domain.RunStatus, finalID string) domain.RunSnapshot {
	transcript := []domain.Message{
		{ID: "msg-user", RunID: "run-1", Role: domain.MessageRoleUser, Text: "hello"},
	}
	if finalID != "" {
		transcript = append(transcript, domain.Message{ID: finalID, RunID: "run-1", Role: domain.MessageRoleAssistant, Text: "Hello, traveller."})
	}
	return domain.RunSnapshot{
		Ref:            domain.RunRef{SessionID: "dlg-1", RunID: "run-1"},
		Status:         status,
		Transcript:     transcript,
		FinalMessageID: finalID,
	}
}

func testSessionSnapshot(activeRunID string, history []domain.Message) domain.SessionSnapshot {
	return domain.SessionSnapshot{
		ID:          "dlg-1",
		ActiveRunID: activeRunID,
		History:     history,
	}
}

// priorHistory is history from an earlier Run only: what a Failed
// or Cancelled Run leaves behind under Isolate, which publishes
// nothing of the current Run. A Failed/Cancelled case that reuses
// the completed history would be inconsistent stored evidence.
var priorHistory = []domain.Message{
	{ID: "msg-old-user", RunID: "run-0", Role: domain.MessageRoleUser, Text: "earlier"},
	{ID: "msg-old-final", RunID: "run-0", Role: domain.MessageRoleAssistant, Text: "Earlier reply."},
}

// failedRunWithFailure builds a Failed snapshot carrying the given
// terminal failure code.
func failedRunWithFailure(code domain.ErrorCode) domain.RunSnapshot {
	return domain.RunSnapshot{
		Ref:     domain.RunRef{SessionID: "dlg-1", RunID: "run-1"},
		Status:  domain.RunStatusFailed,
		Failure: &domain.RunError{Code: code, Message: string(code)},
	}
}

func TestClassifyStoredTurn(t *testing.T) {
	ref := domain.RunRef{SessionID: "dlg-1", RunID: "run-1"}
	history := []domain.Message{
		{ID: "msg-user", RunID: "run-1", Role: domain.MessageRoleUser, Text: "hello"},
		{ID: "msg-final", RunID: "run-1", Role: domain.MessageRoleAssistant, Text: "Hello, traveller."},
	}
	cases := []struct {
		name       string
		run        domain.RunSnapshot
		session    domain.SessionSnapshot
		diag       *BuildDiagnostic
		wantReply  string
		wantCode   string
		wantMsg    string // exact RuntimeError message; empty means no exact check
		wantErrMsg string
	}{
		{
			name:      "completed with final in transcript and history",
			run:       testRunSnapshot(domain.RunStatusCompleted, "msg-final"),
			session:   testSessionSnapshot("", history),
			wantReply: "Hello, traveller.",
		},
		{
			name:     "nonterminal run is uncertain",
			run:      testRunSnapshot(domain.RunStatusRunning, ""),
			session:  testSessionSnapshot("run-1", history),
			wantCode: player.CodeOutcomeUnavailable,
		},
		{
			name:     "completed but reservation still held is uncertain",
			run:      testRunSnapshot(domain.RunStatusCompleted, "msg-final"),
			session:  testSessionSnapshot("run-1", history),
			wantCode: player.CodeOutcomeUnavailable,
		},
		{
			name:     "completed without a final message is uncertain",
			run:      testRunSnapshot(domain.RunStatusCompleted, ""),
			session:  testSessionSnapshot("", history),
			wantCode: player.CodeOutcomeUnavailable,
		},
		{
			name: "completed with final missing from transcript is uncertain",
			run: domain.RunSnapshot{
				Ref:    domain.RunRef{SessionID: "dlg-1", RunID: "run-1"},
				Status: domain.RunStatusCompleted,
				Transcript: []domain.Message{
					{ID: "msg-user", RunID: "run-1", Role: domain.MessageRoleUser, Text: "hello"},
				},
				FinalMessageID: "msg-gone",
			},
			session:  testSessionSnapshot("", history),
			wantCode: player.CodeOutcomeUnavailable,
		},
		{
			name: "completed with final of another run is uncertain",
			run: domain.RunSnapshot{
				Ref:    domain.RunRef{SessionID: "dlg-1", RunID: "run-1"},
				Status: domain.RunStatusCompleted,
				Transcript: []domain.Message{
					{ID: "msg-user", RunID: "run-1", Role: domain.MessageRoleUser, Text: "hello"},
					{ID: "msg-final", RunID: "run-2", Role: domain.MessageRoleAssistant, Text: "Hello, traveller."},
				},
				FinalMessageID: "msg-final",
			},
			session:  testSessionSnapshot("", history),
			wantCode: player.CodeOutcomeUnavailable,
		},
		{
			name: "run ref mismatch is uncertain",
			run: domain.RunSnapshot{
				Ref:            domain.RunRef{SessionID: "dlg-1", RunID: "run-2"},
				Status:         domain.RunStatusCompleted,
				Transcript:     testRunSnapshot(domain.RunStatusCompleted, "msg-final").Transcript,
				FinalMessageID: "msg-final",
			},
			session:  testSessionSnapshot("", history),
			wantCode: player.CodeOutcomeUnavailable,
		},
		{
			name:     "session id mismatch is uncertain",
			run:      testRunSnapshot(domain.RunStatusCompleted, "msg-final"),
			session:  domain.SessionSnapshot{ID: "dlg-2", History: history},
			wantCode: player.CodeOutcomeUnavailable,
		},
		{
			name: "failed run with deadline exceeded is model_timeout",
			run: domain.RunSnapshot{
				Ref:     domain.RunRef{SessionID: "dlg-1", RunID: "run-1"},
				Status:  domain.RunStatusFailed,
				Failure: &domain.RunError{Code: domain.ErrorLimitExceeded, Message: "run deadline exceeded"},
			},
			session:  testSessionSnapshot("", priorHistory),
			wantCode: player.CodeModelTimeout,
		},
		{
			// The pinned engine distinguishes step exhaustion
			// from a deadline: only the timeout forms are
			// model_timeout, never step exhaustion.
			name: "failed run with step budget exhausted is model_failed",
			run: domain.RunSnapshot{
				Ref:     domain.RunRef{SessionID: "dlg-1", RunID: "run-1"},
				Status:  domain.RunStatusFailed,
				Failure: &domain.RunError{Code: domain.ErrorLimitExceeded, Message: "run step budget exhausted"},
			},
			session:  testSessionSnapshot("", priorHistory),
			wantCode: player.CodeModelFailed,
		},
		{
			name: "failed run with invocation timeout is model_timeout",
			run: domain.RunSnapshot{
				Ref:     domain.RunRef{SessionID: "dlg-1", RunID: "run-1"},
				Status:  domain.RunStatusFailed,
				Failure: &domain.RunError{Code: domain.ErrorModel, Message: "model invocation timed out"},
			},
			session:  testSessionSnapshot("", priorHistory),
			wantCode: player.CodeModelTimeout,
		},
		{
			name: "invocation timeout beats a stale diagnostic",
			run: domain.RunSnapshot{
				Ref:     domain.RunRef{SessionID: "dlg-1", RunID: "run-1"},
				Status:  domain.RunStatusFailed,
				Failure: &domain.RunError{Code: domain.ErrorModel, Message: "model invocation timed out"},
			},
			session:  testSessionSnapshot("", priorHistory),
			diag:     &BuildDiagnostic{Code: "context_too_large", Message: "derived request exceeds 262144 bytes"},
			wantCode: player.CodeModelTimeout,
		},
		{
			name: "invocation model failure is not a timeout",
			run: domain.RunSnapshot{
				Ref:     domain.RunRef{SessionID: "dlg-1", RunID: "run-1"},
				Status:  domain.RunStatusFailed,
				Failure: &domain.RunError{Code: domain.ErrorModel, Message: "model invocation failed"},
			},
			session:  testSessionSnapshot("", priorHistory),
			wantCode: player.CodeModelFailed,
		},
		{
			name:     "failed run carries capacity_exceeded as a typed code",
			run:      testRunSnapshot(domain.RunStatusFailed, ""),
			session:  testSessionSnapshot("", priorHistory),
			diag:     &BuildDiagnostic{Code: "capacity_exceeded", Message: "run output exceeds 1048576 bytes"},
			wantCode: player.CodeCapacityExceeded,
		},
		{
			name: "failed run with internal failure is execution_failed",
			run: domain.RunSnapshot{
				Ref:     domain.RunRef{SessionID: "dlg-1", RunID: "run-1"},
				Status:  domain.RunStatusFailed,
				Failure: &domain.RunError{Code: domain.ErrorInternal, Message: "engine failed"},
			},
			session:  testSessionSnapshot("", priorHistory),
			wantCode: player.CodeExecutionFailed,
		},
		{
			name: "failed run with storage failure is storage_failed",
			run: domain.RunSnapshot{
				Ref:     domain.RunRef{SessionID: "dlg-1", RunID: "run-1"},
				Status:  domain.RunStatusFailed,
				Failure: &domain.RunError{Code: domain.ErrorStorage, Message: "store failed"},
			},
			session:  testSessionSnapshot("", priorHistory),
			wantCode: work.CodeStorageFailed,
		},
		{
			// Any active reservation is inconsistent stored
			// evidence for a terminal Run, not just one
			// matching this Run.
			name:     "completed with another run active is uncertain",
			run:      testRunSnapshot(domain.RunStatusCompleted, "msg-final"),
			session:  testSessionSnapshot("run-2", history),
			wantCode: player.CodeOutcomeUnavailable,
		},
		{
			// Under Isolate a Failed Run publishes no failure
			// notice of itself either.
			name: "failed run with a failure notice for this run is uncertain",
			run:  testRunSnapshot(domain.RunStatusFailed, ""),
			session: domain.SessionSnapshot{
				ID:      "dlg-1",
				History: priorHistory,
				FailureNotices: []domain.RunFailureNotice{
					{Ref: domain.RunRef{SessionID: "dlg-1", RunID: "run-1"}},
				},
			},
			wantCode: player.CodeOutcomeUnavailable,
		},
		{
			name:     "failed run carries context_too_large as a typed code",
			run:      testRunSnapshot(domain.RunStatusFailed, ""),
			session:  testSessionSnapshot("", priorHistory),
			diag:     &BuildDiagnostic{Code: "context_too_large", Message: "derived request exceeds 262144 bytes"},
			wantCode: player.CodeContextTooLarge,
		},
		{
			name:     "failed run carries context_build_failed as a typed code",
			run:      testRunSnapshot(domain.RunStatusFailed, ""),
			session:  testSessionSnapshot("", priorHistory),
			diag:     &BuildDiagnostic{Code: "context_build_failed", Message: "context build failed"},
			wantCode: player.CodeContextBuildFailed,
		},
		{
			name:     "failed run with cancelled failure ignores a stale diagnostic",
			run:      failedRunWithFailure(domain.ErrorCancelled),
			session:  testSessionSnapshot("", priorHistory),
			diag:     &BuildDiagnostic{Code: "context_too_large", Message: "derived request exceeds 262144 bytes"},
			wantCode: player.CodeModelFailed,
			wantMsg:  "dialogue turn failed",
		},
		{
			name:     "cancelled run ignores a stale diagnostic",
			run:      testRunSnapshot(domain.RunStatusCancelled, ""),
			session:  testSessionSnapshot("", priorHistory),
			diag:     &BuildDiagnostic{Code: "context_too_large", Message: "derived request exceeds 262144 bytes"},
			wantCode: player.CodeModelFailed,
			wantMsg:  "dialogue turn failed",
		},
		{
			name:     "failed run that published current-run history is uncertain",
			run:      testRunSnapshot(domain.RunStatusFailed, ""),
			session:  testSessionSnapshot("", history),
			wantCode: player.CodeOutcomeUnavailable,
		},
		{
			name:     "cancelled run that published current-run history is uncertain",
			run:      testRunSnapshot(domain.RunStatusCancelled, ""),
			session:  testSessionSnapshot("", history),
			wantCode: player.CodeOutcomeUnavailable,
		},
		{
			name:     "completed with final unpublished in history is uncertain",
			run:      testRunSnapshot(domain.RunStatusCompleted, "msg-final"),
			session:  testSessionSnapshot("", history[:1]),
			wantCode: player.CodeOutcomeUnavailable,
		},
		{
			name:     "failed run is a confirmed failure",
			run:      testRunSnapshot(domain.RunStatusFailed, ""),
			session:  testSessionSnapshot("", priorHistory),
			wantCode: player.CodeModelFailed,
		},
		{
			name:     "cancelled run is a confirmed failure",
			run:      testRunSnapshot(domain.RunStatusCancelled, ""),
			session:  testSessionSnapshot("", priorHistory),
			wantCode: player.CodeModelFailed,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reply, err := classifyStoredTurn(ref, tc.run, tc.session, tc.diag)
			if tc.wantReply != "" {
				if err != nil {
					t.Fatalf("classifyStoredTurn() = %v, want reply %q", err, tc.wantReply)
				}
				if reply.Text != tc.wantReply {
					t.Fatalf("reply = %q, want %q", reply.Text, tc.wantReply)
				}
				if reply.RunID != ref.RunID {
					t.Fatalf("reply RunID = %q, want %q", reply.RunID, ref.RunID)
				}
				return
			}
			if err == nil {
				t.Fatalf("classifyStoredTurn() = nil, want %q", tc.wantCode)
			}
			if player.ErrorCode(err) != tc.wantCode {
				t.Fatalf("classifyStoredTurn() code = %q, want %q", player.ErrorCode(err), tc.wantCode)
			}
			if tc.wantCode == player.CodeOutcomeUnavailable {
				// Every uncertain outcome from the stored
				// record is the admitted Run's: the Run in the
				// error is this turn's own, never a foreign
				// reservation observed before admission.
				re, ok := err.(*player.RuntimeError)
				if !ok {
					t.Fatalf("classifyStoredTurn() = %T, want *player.RuntimeError", err)
				}
				if !re.UncertainOwn {
					t.Fatalf("classifyStoredTurn() uncertain outcome UncertainOwn = false, want true (the admitted Run)")
				}
				if re.RunID != ref.RunID {
					t.Fatalf("classifyStoredTurn() uncertain RunID = %q, want %q", re.RunID, ref.RunID)
				}
			}
			if tc.wantMsg != "" {
				re, ok := err.(*player.RuntimeError)
				if !ok {
					t.Fatalf("classifyStoredTurn() = %T, want *player.RuntimeError", err)
				}
				if re.Message != tc.wantMsg {
					t.Fatalf("classifyStoredTurn() message = %q, want exactly %q (no stale diagnostic)", re.Message, tc.wantMsg)
				}
			}
			if tc.wantErrMsg != "" && !strings.Contains(err.Error(), tc.wantErrMsg) {
				t.Fatalf("classifyStoredTurn() = %v, want it to mention %q", err, tc.wantErrMsg)
			}
		})
	}
}

// --- enrichDialogueRequest unit tests ---

func testEnrichRequest() model.Request {
	return model.Request{
		Ref:      domain.RunRef{SessionID: "dlg-1", RunID: "run-1"},
		ModelRef: "test-model",
		Messages: []domain.Message{
			{ID: "msg-system", RunID: "run-1", Role: domain.MessageRoleSystem, Text: "system"},
			{ID: "msg-user", RunID: "run-1", Role: domain.MessageRoleUser, Text: "hello"},
		},
	}
}

func testEnrichSnapshot() *player.TurnSnapshot {
	return &player.TurnSnapshot{
		PlaySessionID:     "play-1",
		DialogueSessionID: "dlg-1",
		WorkID:            "work_1",
		RevisionID:        "rev_1",
		CharacterID:       "keeper",
		CurrentPageID:     "chat",
		StateSequence:     2,
		Values:            map[string]any{"parcelDelivered": true},
		Events: []player.ActionEvent{
			{Sequence: 1, SourcePageID: "shop", ElementID: "counter", ActionID: "deliver"},
		},
		Input: "hello",
	}
}

func testEnrichDefinition() *work.WorkDefinition {
	return &work.WorkDefinition{
		Characters: map[string]work.Character{
			"keeper": {Name: "Avery", Persona: "A friendly bookshop keeper."},
		},
		Opening: work.Opening{CharacterID: "keeper", Text: "Could you leave the parcel on the counter?"},
	}
}

func TestEnrichDialogueRequest(t *testing.T) {
	req := testEnrichRequest()
	snap := testEnrichSnapshot()
	def := testEnrichDefinition()
	matched := []MatchedEntry{{ID: "delivery", Content: "The parcel holds a rare book."}}
	out, err := enrichDialogueRequest(req, snap, def, matched)
	if err != nil {
		t.Fatalf("enrichDialogueRequest() = %v, want nil", err)
	}
	// The system message and the original input are preserved;
	// only the current user message gains the labeled block.
	if out.Messages[0].Text != "system" {
		t.Fatalf("system message = %q, want unchanged", out.Messages[0].Text)
	}
	if !strings.HasPrefix(out.Messages[1].Text, "hello\n\n"+contextBlockLabel) {
		t.Fatalf("user message = %q, want the raw input then the label", out.Messages[1].Text)
	}
	_, block := lastUserBlock(t, wireRequest{Messages: []wireMessage{{Role: "user", Content: out.Messages[1].Text}}})
	if block.Character.Name != "Avery" || block.Opening == "" {
		t.Fatalf("block = %+v, want the keeper character and opening", block)
	}
	if block.State.Sequence != 2 || block.State.Values["parcelDelivered"] != true {
		t.Fatalf("block state = %+v, want sequence 2 with parcelDelivered true", block.State)
	}
	if len(block.Events) != 1 || block.Events[0].Action != "deliver" {
		t.Fatalf("block events = %+v, want the deliver event", block.Events)
	}
	if len(block.Worldbook) != 1 || block.Worldbook[0].ID != "delivery" {
		t.Fatalf("block worldbook = %+v, want [delivery]", block.Worldbook)
	}
	// The input request is not mutated: enrichment derives a
	// copy per invocation.
	if req.Messages[1].Text != "hello" {
		t.Fatalf("input request user message = %q, want the raw input only", req.Messages[1].Text)
	}
}

func TestEnrichDialogueRequestOpeningBelongsToCharacter(t *testing.T) {
	req := testEnrichRequest()
	snap := testEnrichSnapshot()
	def := testEnrichDefinition()
	def.Opening = work.Opening{CharacterID: "other", Text: "Someone else speaks first."}
	out, err := enrichDialogueRequest(req, snap, def, nil)
	if err != nil {
		t.Fatalf("enrichDialogueRequest() = %v, want nil", err)
	}
	_, block := lastUserBlock(t, wireRequest{Messages: []wireMessage{{Role: "user", Content: out.Messages[1].Text}}})
	if block.Opening != "" {
		t.Fatalf("opening = %q, want empty (the opening belongs to another character)", block.Opening)
	}
}

func TestEnrichDialogueRequestMissingAnchor(t *testing.T) {
	req := testEnrichRequest()
	req.Messages = req.Messages[:1] // system only: no user message
	_, err := enrichDialogueRequest(req, testEnrichSnapshot(), testEnrichDefinition(), nil)
	if err == nil {
		t.Fatal("enrichDialogueRequest(no user message) = nil, want context_build_failed")
	}
	if diag, ok := err.(*BuildDiagnostic); !ok || diag.Code != "context_build_failed" {
		t.Fatalf("enrichDialogueRequest(no user message) = %v, want a context_build_failed diagnostic", err)
	}
}

func TestEnrichDialogueRequestAnchorMismatch(t *testing.T) {
	req := testEnrichRequest()
	req.Messages[1].Text = "something else"
	_, err := enrichDialogueRequest(req, testEnrichSnapshot(), testEnrichDefinition(), nil)
	if err == nil {
		t.Fatal("enrichDialogueRequest(changed anchor) = nil, want context_build_failed")
	}
	if diag, ok := err.(*BuildDiagnostic); !ok || diag.Code != "context_build_failed" {
		t.Fatalf("enrichDialogueRequest(changed anchor) = %v, want a context_build_failed diagnostic", err)
	}
}

func TestEnrichDialogueRequestUnknownCharacter(t *testing.T) {
	snap := testEnrichSnapshot()
	snap.CharacterID = "ghost"
	_, err := enrichDialogueRequest(testEnrichRequest(), snap, testEnrichDefinition(), nil)
	if err == nil {
		t.Fatal("enrichDialogueRequest(unknown character) = nil, want context_build_failed")
	}
	if diag, ok := err.(*BuildDiagnostic); !ok || diag.Code != "context_build_failed" {
		t.Fatalf("enrichDialogueRequest(unknown character) = %v, want a context_build_failed diagnostic", err)
	}
}

// --- Review-fix regressions (PR #36) ---

// A revision reader that returns (nil, nil) must fail the turn as a
// confirmed host failure, never dereference the nil revision.
func TestDialogueAdapterNilRevisionRejected(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	s.reader.mu.Lock()
	s.reader.nilRevision = true
	s.reader.mu.Unlock()
	adapter, err := NewDialogueAdapter(s.rt, s.reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	snap := &player.TurnSnapshot{
		PlaySessionID: started.SessionID, DialogueSessionID: started.DialogueSessionID,
		WorkID: "work_1", RevisionID: "rev_1", CharacterID: "keeper",
		CurrentPageID: "chat", StateSequence: 0, Input: "hello",
	}
	_, err = adapter.SendTurn(context.Background(), snap)
	if err == nil {
		t.Fatal("SendTurn(nil revision) = nil, want execution_failed")
	}
	if player.ErrorCode(err) != player.CodeExecutionFailed {
		t.Fatalf("SendTurn(nil revision) code = %q, want %q", player.ErrorCode(err), player.CodeExecutionFailed)
	}
	if s.fx.count() != 0 {
		t.Fatalf("provider requests = %d, want 0 (no Run admitted)", s.fx.count())
	}
}

// A revision whose identity does not match the snapshot must be
// rejected before any Run, even when the reader returns it without
// an error.
func TestDialogueAdapterMismatchedRevisionRejected(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	other := &player.Revision{WorkID: "work_1", RevisionID: "rev_2", Definition: s.def}
	s.reader.mu.Lock()
	s.reader.mismatchRev = other
	s.reader.mu.Unlock()
	adapter, err := NewDialogueAdapter(s.rt, s.reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	snap := &player.TurnSnapshot{
		PlaySessionID: started.SessionID, DialogueSessionID: started.DialogueSessionID,
		WorkID: "work_1", RevisionID: "rev_1", CharacterID: "keeper",
		CurrentPageID: "chat", StateSequence: 0, Input: "hello",
	}
	_, err = adapter.SendTurn(context.Background(), snap)
	if err == nil {
		t.Fatal("SendTurn(mismatched revision) = nil, want execution_failed")
	}
	if player.ErrorCode(err) != player.CodeExecutionFailed {
		t.Fatalf("SendTurn(mismatched revision) code = %q, want %q", player.ErrorCode(err), player.CodeExecutionFailed)
	}
	if s.fx.count() != 0 {
		t.Fatalf("provider requests = %d, want 0 (no Run admitted)", s.fx.count())
	}
}

// A context cancelled during the revision read must not admit a
// fresh Run on the managed background context: the turn is
// uncertain, and no provider call is made.
// A cancellation known before Start is a confirmed no-Run
// failure, not uncertainty requiring reconciliation: no Run was
// admitted, nothing may commit, and the session stays usable.
// The same-ID retry replays the confirmed failure.
func TestDialogueAdapterCancelledAfterReadAdmitsNoRun(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	ctx, cancel := context.WithCancel(context.Background())
	s.reader.mu.Lock()
	s.reader.onRead = cancel
	s.reader.mu.Unlock()
	err := s.sendErrCtx(t, ctx, started.SessionID, "msg-cancel", 0, "hello")
	if err == nil {
		t.Fatal("SendMessage(cancelled after read) = nil, want model_failed")
	}
	if player.ErrorCode(err) != player.CodeModelFailed {
		t.Fatalf("SendMessage(cancelled after read) code = %q, want %q", player.ErrorCode(err), player.CodeModelFailed)
	}
	if err.(*player.RuntimeError).RunID != "" {
		t.Fatalf("cancelled outcome RunID = %q, want empty (no Run was admitted)", err.(*player.RuntimeError).RunID)
	}
	if s.fx.count() != 0 {
		t.Fatalf("provider requests = %d, want 0 (no Run admitted)", s.fx.count())
	}
	// Same-ID retry replays the confirmed failure, and the
	// session stays usable: no fence was raised.
	err = s.sendErr(t, started.SessionID, "msg-cancel", 0, "hello")
	if player.ErrorCode(err) != player.CodeModelFailed {
		t.Fatalf("retry code = %q, want %q", player.ErrorCode(err), player.CodeModelFailed)
	}
	res := s.send(t, started.SessionID, "msg-after", 0, "hello")
	if res.Reply.Text != "Hello, traveller." {
		t.Fatalf("reply after cancellation = %q", res.Reply.Text)
	}
}

// An over-budget committed reply is retained by bounded reference:
// the Run committed dialogue in Axiom history, so the capacity
// outcome must carry the Run identity for T10 instead of losing
// it, and the turn is never re-executed. Afterwards the session
// history is too large for the derived-request bound, so the next
// turn fails explicitly with context_too_large and makes no
// provider call: that is the stop policy for an over-budget
// committed reply.
func TestDialogueAdapterOversizedFinalTurn(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	sessionID := started.SessionID

	err := s.sendErr(t, sessionID, "msg-big", 0, "big please")
	if err == nil {
		t.Fatal("SendMessage(big reply) = nil, want capacity_exceeded")
	}
	if player.ErrorCode(err) != player.CodeCapacityExceeded {
		t.Fatalf("SendMessage(big reply) code = %q, want %q", player.ErrorCode(err), player.CodeCapacityExceeded)
	}
	first := err.(*player.RuntimeError)
	if first.RunID == "" {
		t.Fatal("over-budget outcome has no RunID, want the committed Run identity")
	}
	if s.fx.count() != 1 {
		t.Fatalf("provider requests = %d, want 1 (the turn ran exactly once)", s.fx.count())
	}

	// The reply really committed in Axiom history under that Run.
	snap, err := s.rt.LoadSession(context.Background(), started.DialogueSessionID)
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	found := false
	for _, m := range snap.History {
		if m.RunID == first.RunID && m.Role == domain.MessageRoleAssistant && len(m.Text) > 256*1024 {
			found = true
		}
	}
	if !found {
		t.Fatalf("history has no over-budget assistant message for Run %q", first.RunID)
	}

	// Same-ID retry replays the same bounded reference outcome.
	err = s.sendErr(t, sessionID, "msg-big", 0, "big please")
	if err == nil {
		t.Fatal("retry = nil, want the recorded capacity_exceeded")
	}
	if player.ErrorCode(err) != player.CodeCapacityExceeded {
		t.Fatalf("retry code = %q, want %q", player.ErrorCode(err), player.CodeCapacityExceeded)
	}
	if err.(*player.RuntimeError).RunID != first.RunID {
		t.Fatalf("retry RunID = %q, want %q", err.(*player.RuntimeError).RunID, first.RunID)
	}
	if s.fx.count() != 1 {
		t.Fatalf("provider requests = %d, want 1 (no re-run)", s.fx.count())
	}

	// A new turn cannot be derived: the committed history exceeds
	// the derived-request bound. The failure is explicit and makes
	// no provider call.
	err = s.sendErr(t, sessionID, "msg-after", 0, "hello")
	if err == nil {
		t.Fatal("SendMessage after over-budget turn = nil, want context_too_large")
	}
	if player.ErrorCode(err) != player.CodeContextTooLarge {
		t.Fatalf("SendMessage after over-budget turn code = %q, want %q", player.ErrorCode(err), player.CodeContextTooLarge)
	}
	if s.fx.count() != 1 {
		t.Fatalf("provider requests = %d, want 1 (the stopped turn made no call)", s.fx.count())
	}
}

// A cancelled wait that reconciles to a terminal Cancelled Run
// keeps its exact Run identity on the confirmed failure: the
// returned error, the same-ID retry and a later terminal
// reconciliation all carry the Run, and no second Run is ever
// admitted for the turn.
func TestDialogueAdapterCancelledTurnKeepsRunID(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	sessionID := started.SessionID
	dialogueID := started.DialogueSessionID

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := s.svc.SendMessage(ctx, sessionID, player.SendMessageRequest{RequestID: "msg-block", ExpectedStateSequence: 0, Input: "block please"})
		errCh <- err
	}()
	s.fx.waitForRequests(t, 1)
	cancel()
	var firstErr error
	select {
	case firstErr = <-errCh:
	case <-time.After(30 * time.Second):
		t.Fatal("cancelled SendMessage did not return")
	}
	if firstErr == nil {
		t.Fatal("cancelled SendMessage = nil, want model_failed")
	}
	if player.ErrorCode(firstErr) != player.CodeModelFailed {
		t.Fatalf("cancelled SendMessage code = %q, want %q", player.ErrorCode(firstErr), player.CodeModelFailed)
	}
	runID := firstErr.(*player.RuntimeError).RunID
	if runID == "" {
		t.Fatal("cancelled outcome has no RunID, want the admitted Run identity")
	}
	if s.fx.count() != 1 {
		t.Fatalf("provider requests = %d, want 1 (the turn ran exactly once)", s.fx.count())
	}

	// Same-ID retry replays the same confirmed outcome with the
	// same Run identity and never re-executes the turn.
	err := s.sendErr(t, sessionID, "msg-block", 0, "block please")
	if player.ErrorCode(err) != player.CodeModelFailed {
		t.Fatalf("retry code = %q, want %q", player.ErrorCode(err), player.CodeModelFailed)
	}
	if err.(*player.RuntimeError).RunID != runID {
		t.Fatalf("retry RunID = %q, want %q", err.(*player.RuntimeError).RunID, runID)
	}
	if s.fx.count() != 1 {
		t.Fatalf("provider requests = %d, want 1 (no overlapping Run)", s.fx.count())
	}

	// Later terminal reconciliation: the retained Run is enough
	// to decide the confirmed outcome from stored state.
	ref := domain.RunRef{SessionID: dialogueID, RunID: runID}
	reconcileCtx, cancelReconcile := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelReconcile()
	runSnap, sessionSnap, err := s.rt.Reconcile(reconcileCtx, ref)
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	_, err = classifyStoredTurn(ref, runSnap, sessionSnap, nil)
	if err == nil {
		t.Fatal("reconciled outcome = nil, want the confirmed model failure")
	}
	if player.ErrorCode(err) != player.CodeModelFailed {
		t.Fatalf("reconciled outcome code = %q, want %q", player.ErrorCode(err), player.CodeModelFailed)
	}
	if err.(*player.RuntimeError).RunID != runID {
		t.Fatalf("reconciled RunID = %q, want %q", err.(*player.RuntimeError).RunID, runID)
	}
}

// A turn admitted while a Run is active on the dialogue identity
// keeps the active Run's identity instead of losing it.
func TestDialogueAdapterBusySessionKeepsActiveRunID(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	dialogueID := started.DialogueSessionID

	holderCtx, holderCancel := context.WithCancel(context.Background())
	defer holderCancel()
	handle, _, err := s.rt.StartCharacterRun(holderCtx, dialogueID, "block please", characterInstructions, nil)
	if err != nil {
		t.Fatalf("StartCharacterRun: %v", err)
	}
	s.fx.waitForRequests(t, 1)

	snap := &player.TurnSnapshot{
		PlaySessionID:     started.SessionID,
		DialogueSessionID: dialogueID,
		WorkID:            "work_1",
		RevisionID:        "rev_1",
		CharacterID:       "keeper",
		CurrentPageID:     "chat",
		StateSequence:     0,
		Values:            map[string]any{"parcelDelivered": false},
		Input:             "hello",
	}
	adapter, err := NewDialogueAdapter(s.rt, s.reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	_, err = adapter.SendTurn(context.Background(), snap)
	if err == nil {
		t.Fatal("SendTurn(busy) = nil, want outcome_unavailable")
	}
	if player.ErrorCode(err) != player.CodeOutcomeUnavailable {
		t.Fatalf("SendTurn(busy) code = %q, want %q", player.ErrorCode(err), player.CodeOutcomeUnavailable)
	}
	if err.(*player.RuntimeError).RunID != handle.Ref().RunID {
		t.Fatalf("busy outcome RunID = %q, want the active Run %q", err.(*player.RuntimeError).RunID, handle.Ref().RunID)
	}
	// The active Run belongs to another turn: the busy outcome
	// is foreign, so T10 must never attach its reply to this
	// turn. Only the fence clears once it is terminal.
	if err.(*player.RuntimeError).UncertainOwn {
		t.Fatal("busy outcome UncertainOwn = true, want false (a foreign reservation, not this turn's Run)")
	}
}

// An admitted turn whose terminal record cannot be read is
// uncertain for its OWN Run: the error carries the admitted Run
// identity with UncertainOwn set, so T10 may publish its reply
// once terminal. A nanosecond reconcile timeout makes the stored
// read fail deterministically (the deadline passes before the
// local store read runs); even if the read had succeeded, the
// still-blocked Run is nonterminal, which is uncertain for the
// same own Run either way.
func TestDialogueAdapterOwnUncertainKeepsRunIdentity(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	dialogueID := started.DialogueSessionID

	adapter, err := NewDialogueAdapter(s.rt, s.reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	adapter.ReconcileTimeout = time.Nanosecond
	snap := &player.TurnSnapshot{
		PlaySessionID:     started.SessionID,
		DialogueSessionID: dialogueID,
		WorkID:            "work_1",
		RevisionID:        "rev_1",
		CharacterID:       "keeper",
		CurrentPageID:     "chat",
		StateSequence:     0,
		Values:            map[string]any{"parcelDelivered": false},
		Input:             "block please",
	}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := adapter.SendTurn(ctx, snap)
		errCh <- err
	}()
	s.fx.waitForRequests(t, 1)
	cancel()
	var turnErr error
	select {
	case turnErr = <-errCh:
	case <-time.After(30 * time.Second):
		t.Fatal("SendTurn did not return after the wait was cancelled")
	}
	if turnErr == nil {
		t.Fatal("SendTurn = nil, want outcome_unavailable for the unreconciled turn")
	}
	if player.ErrorCode(turnErr) != player.CodeOutcomeUnavailable {
		t.Fatalf("SendTurn code = %q, want %q", player.ErrorCode(turnErr), player.CodeOutcomeUnavailable)
	}
	re, ok := turnErr.(*player.RuntimeError)
	if !ok {
		t.Fatalf("SendTurn = %T, want *player.RuntimeError", turnErr)
	}
	// The admitted Run is named by the recorded turn trace,
	// written before the wait: the trace survives whatever the
	// Run does.
	turns := s.rt.Traces().ListTurns(dialogueID)
	if len(turns) != 1 {
		t.Fatalf("turn traces = %d, want 1 (the admitted turn)", len(turns))
	}
	if re.RunID != turns[0].RunID {
		t.Fatalf("uncertain RunID = %q, want the admitted Run %q", re.RunID, turns[0].RunID)
	}
	if !re.UncertainOwn {
		t.Fatal("uncertain outcome UncertainOwn = false, want true (the admitted Run)")
	}
	if s.fx.count() != 1 {
		t.Fatalf("provider requests = %d, want 1 (the turn ran exactly once)", s.fx.count())
	}
}

// A Run whose single model invocation exceeds its
// InvocationTimeout fails with the pinned engine snapshot
// (ErrorModel + "model invocation timed out") and the dialogue
// classification reports model_timeout, not a generic model
// failure. The short configured timeout keeps the regression
// fast; the fixture holds the response open so the invocation,
// not the Run deadline, is what times out. The Run is started
// directly with per-Run limits (the adapter's admission path
// takes the package limits); the reconciled snapshots then go
// through the same classifyStoredTurn the adapter uses.
func TestDialogueAdapterInvocationTimeoutIsModelTimeout(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	dialogueID := started.DialogueSessionID

	handle, err := s.rt.StartRun(context.Background(), s.rt.CharacterModel(nil), tool.NewStaticRegistry(), domain.RunRequest{
		SessionID: dialogueID,
		Agent:     CharacterAgent("test-model", characterInstructions),
		Input:     "block please",
		Limits:    &domain.RunLimits{MaxSteps: CharacterMaxSteps, Timeout: 30 * time.Second, InvocationTimeout: 200 * time.Millisecond},
	})
	if err != nil {
		t.Fatalf("StartRun() = %v, want nil", err)
	}
	result := waitResult(t, handle)
	if result.Status != domain.RunStatusFailed {
		t.Fatalf("status = %s, want failed", result.Status)
	}
	if result.Failure == nil || result.Failure.Code != domain.ErrorModel || result.Failure.Message != "model invocation timed out" {
		t.Fatalf("failure = %+v, want model_error \"model invocation timed out\"", result.Failure)
	}
	ref := result.Ref
	reconcileCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	runSnap, sessionSnap, err := s.rt.Reconcile(reconcileCtx, ref)
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	_, err = classifyStoredTurn(ref, runSnap, sessionSnap, nil)
	if err == nil {
		t.Fatal("classifyStoredTurn = nil, want model_timeout")
	}
	if player.ErrorCode(err) != player.CodeModelTimeout {
		t.Fatalf("classifyStoredTurn code = %q, want %q", player.ErrorCode(err), player.CodeModelTimeout)
	}
	if err.(*player.RuntimeError).RunID != ref.RunID {
		t.Fatalf("timeout RunID = %q, want %q", err.(*player.RuntimeError).RunID, ref.RunID)
	}
	if s.fx.count() != 1 {
		t.Fatalf("provider requests = %d, want 1 (the turn ran exactly once)", s.fx.count())
	}
}

// A character reply over the shared 1 MiB Run output bound fails
// with the typed capacity outcome: the dialogue path uses the
// same ContextModel bound as the creator path, not the adapter's
// 16 MiB backstop. The over-budget content is never retained.
func TestDialogueAdapterHugeReplyIsCapacityExceeded(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	err := s.sendErr(t, started.SessionID, "msg-huge", 0, "huge response")
	if err == nil {
		t.Fatal("SendMessage = nil, want capacity_exceeded")
	}
	if player.ErrorCode(err) != player.CodeCapacityExceeded {
		t.Fatalf("SendMessage code = %q, want %q", player.ErrorCode(err), player.CodeCapacityExceeded)
	}
	if err.(*player.RuntimeError).RunID == "" {
		t.Fatal("capacity outcome has no RunID, want the over-budget Run identity")
	}
	if s.fx.count() != 1 {
		t.Fatalf("provider requests = %d, want 1 (the turn ran exactly once)", s.fx.count())
	}
}

// A matched turn records its bounded correlation (matched IDs and
// reasons, revision, admission sequence) under its Run, so T10
// can correlate the turn without the matcher reasons being
// discarded.
func TestDialogueAdapterTurnTraceRecorded(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	sessionID := started.SessionID

	s.send(t, sessionID, "msg-1", 0, "tell me about the parcel")
	s.activate(t, sessionID, "act-1", "chat", "visit", 0)
	s.activate(t, sessionID, "act-2", "shop", "counter", 1)
	s.activate(t, sessionID, "act-3", "shop", "return", 2)
	res := s.send(t, sessionID, "msg-2", 3, "tell me about the parcel")

	turns := s.rt.Traces().ListTurns(started.DialogueSessionID)
	if len(turns) != 2 {
		t.Fatalf("turn traces = %d, want 2 (one per admitted turn)", len(turns))
	}
	first, second := turns[0], turns[1]
	if first.RevisionID != "rev_1" || first.Sequence != 0 {
		t.Fatalf("first turn = %+v, want revision rev_1 sequence 0", first)
	}
	if len(first.MatchedIDs) != 0 {
		t.Fatalf("first turn matched = %v, want none (predicate false before delivery)", first.MatchedIDs)
	}
	if second.RevisionID != "rev_1" || second.Sequence != 3 {
		t.Fatalf("second turn = %+v, want revision rev_1 sequence 3", second)
	}
	if second.RunID != res.RunID {
		t.Fatalf("second turn RunID = %q, want %q", second.RunID, res.RunID)
	}
	if len(second.MatchedIDs) != 1 || second.MatchedIDs[0] != "delivery" {
		t.Fatalf("second turn matched = %v, want [delivery]", second.MatchedIDs)
	}
	matched := false
	for _, r := range second.Reasons {
		if r.ID == "delivery" && r.Matched && r.Reason == "matched" {
			matched = true
		}
	}
	if !matched {
		t.Fatalf("second turn reasons = %+v, want delivery matched", second.Reasons)
	}
	if second.ReasonTotal != len(second.Reasons) {
		t.Fatalf("second turn ReasonTotal = %d, want %d", second.ReasonTotal, len(second.Reasons))
	}
}

// A Failed Run publishes no current-Run history under Isolate:
// the terminal commit publishes nothing of the failed Run, not
// even the input message. Classification relies on this: any
// current-Run message in published history after a Failed or
// Cancelled Run is inconsistent stored evidence, and the outcome
// is uncertain rather than confirmed.
func TestDialogueFailedRunPublishesNoHistory(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	s.fx.setFailStatus(500)
	err := s.sendErr(t, started.SessionID, "msg-fail-500", 0, "tell me about the parcel")
	if err == nil || player.ErrorCode(err) != player.CodeModelFailed {
		t.Fatalf("SendMessage(500) = %v, want model_failed", err)
	}
	snap, err := s.rt.LoadSession(context.Background(), started.DialogueSessionID)
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	for _, m := range snap.History {
		if strings.Contains(m.Text, "tell me about the parcel") {
			t.Fatalf("history contains the failed input %q (RunID %q)", m.Text, m.RunID)
		}
	}
	t.Logf("after provider 500: history has %d messages", len(snap.History))

	// Malformed provider response: also a confirmed failure.
	err = s.sendErr(t, started.SessionID, "msg-fail-malformed", 0, "fail please")
	if err == nil || player.ErrorCode(err) != player.CodeModelFailed {
		t.Fatalf("SendMessage(malformed) = %v, want model_failed", err)
	}
	snap, err = s.rt.LoadSession(context.Background(), started.DialogueSessionID)
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	for _, m := range snap.History {
		if strings.Contains(m.Text, "fail please") {
			t.Fatalf("history contains the failed input %q (RunID %q)", m.Text, m.RunID)
		}
	}
	t.Logf("after malformed: history has %d messages", len(snap.History))
}

// A missing own session is unrecoverable, not a confirmed model
// failure: absence is not verified terminal publication. (Review
// #41 finding 3 reproduction: ReconcileTurn used to report
// model_failed for a missing own Run/session.)
func TestDialogueReconcileTurnMissingOwnSessionIsUnrecoverable(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	adapter, err := NewDialogueAdapter(s.rt, s.reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	rec, err := adapter.ReconcileTurn(context.Background(), "no-such-session", "run-1", true)
	if err != nil {
		t.Fatalf("ReconcileTurn: %v", err)
	}
	if !rec.Terminal {
		t.Fatal("ReconcileTurn(missing own session): Terminal = false, want true")
	}
	if rec.Err == nil || player.ErrorCode(rec.Err) != player.CodeOutcomeUnavailable {
		t.Fatalf("ReconcileTurn(missing own session) err = %v, want outcome_unavailable", rec.Err)
	}
	if rec.Err.RunID != "run-1" {
		t.Fatalf("ReconcileTurn(missing own session) err = %v, want the Run identity carried", rec.Err)
	}
}

// A missing own Run record with no active reservation for it is
// unrecoverable, not a confirmed model failure.
func TestDialogueReconcileTurnMissingOwnRunIsUnrecoverable(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	s.send(t, started.SessionID, "req-1", 0, "hello")
	adapter, err := NewDialogueAdapter(s.rt, s.reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	rec, err := adapter.ReconcileTurn(context.Background(), started.DialogueSessionID, "bogus-run", true)
	if err != nil {
		t.Fatalf("ReconcileTurn: %v", err)
	}
	if !rec.Terminal {
		t.Fatal("ReconcileTurn(missing own Run): Terminal = false, want true")
	}
	if rec.Err == nil || player.ErrorCode(rec.Err) != player.CodeOutcomeUnavailable {
		t.Fatalf("ReconcileTurn(missing own Run) err = %v, want outcome_unavailable", rec.Err)
	}
	if rec.Err.RunID != "bogus-run" {
		t.Fatalf("ReconcileTurn(missing own Run) err = %v, want the Run identity carried", rec.Err)
	}
}

// A missing foreign Run with a different active reservation does
// not clear the fence: the active Run may still publish, and the
// fence must stay raised until the session is verified idle.
func TestDialogueReconcileTurnMissingForeignRunWithActiveReservationStaysFenced(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	blockCtx, blockCancel := context.WithCancel(context.Background())
	defer blockCancel()
	done := make(chan error, 1)
	go func() {
		done <- s.sendErrCtx(t, blockCtx, started.SessionID, "req-block", 0, "block please")
	}()
	deadline := time.Now().Add(10 * time.Second)
	for s.fx.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s.fx.count() == 0 {
		t.Fatal("provider request did not arrive")
	}
	adapter, err := NewDialogueAdapter(s.rt, s.reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	rec, err := adapter.ReconcileTurn(context.Background(), started.DialogueSessionID, "bogus-run", false)
	if err != nil {
		t.Fatalf("ReconcileTurn: %v", err)
	}
	if rec.Terminal {
		t.Fatal("ReconcileTurn(missing foreign Run, active reservation): Terminal = true, want false")
	}
	blockCancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("blocked turn did not complete after cancel")
	}
}

// A missing foreign Run with no active reservation clears the
// fence: the session is verified idle, so nothing can publish.
func TestDialogueReconcileTurnMissingForeignRunIdleClears(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	s.send(t, started.SessionID, "req-1", 0, "hello")
	adapter, err := NewDialogueAdapter(s.rt, s.reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	rec, err := adapter.ReconcileTurn(context.Background(), started.DialogueSessionID, "bogus-run", false)
	if err != nil {
		t.Fatalf("ReconcileTurn: %v", err)
	}
	if !rec.Terminal {
		t.Fatal("ReconcileTurn(missing foreign Run, idle): Terminal = false, want true")
	}
	if rec.Err != nil {
		t.Fatalf("ReconcileTurn(missing foreign Run, idle) err = %v, want nil", rec.Err)
	}
}

// A delayed reconciliation retains the typed build diagnostic:
// a Failed Run reconciled later reports the diagnostic's code,
// not the generic model_failed.
func TestDialogueReconcileTurnDelayedDiagnostic(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	if err := s.sendErr(t, started.SessionID, "req-1", 0, "fail please"); err == nil {
		t.Fatal("SendMessage(fail please) = nil, want a failure")
	}
	turns := s.rt.Traces().ListTurns(started.DialogueSessionID)
	if len(turns) != 1 {
		t.Fatalf("turn traces = %d, want 1", len(turns))
	}
	runID := turns[0].RunID
	// The diagnostic SendTurn would have retained on the turn
	// trace: the Run failed while building an oversize context.
	s.rt.Traces().AttachTurnDiagnostic(started.DialogueSessionID, runID, &BuildDiagnostic{Code: "context_too_large", Message: "dialogue context is too large"})
	adapter, err := NewDialogueAdapter(s.rt, s.reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	rec, err := adapter.ReconcileTurn(context.Background(), started.DialogueSessionID, runID, true)
	if err != nil {
		t.Fatalf("ReconcileTurn: %v", err)
	}
	if !rec.Terminal {
		t.Fatal("ReconcileTurn: Terminal = false, want true")
	}
	if rec.Err == nil || player.ErrorCode(rec.Err) != player.CodeContextTooLarge {
		t.Fatalf("ReconcileTurn err = %v, want context_too_large", rec.Err)
	}
}

// A build failure leaves its typed diagnostic on the turn trace,
// so a later delayed reconciliation can classify the turn.
func TestDialogueSendTurnRetainsDiagnosticOnTurnTrace(t *testing.T) {
	mutate := func(def *work.WorkDefinition) {
		def.Worldbook = make(map[string]work.WorldbookEntry, 60)
		content := strings.Repeat("x", 4096)
		for i := 0; i < 60; i++ {
			id := fmt.Sprintf("entry-%03d", i)
			kw := fmt.Sprintf("kw%03d", i)
			def.Worldbook[id] = work.WorldbookEntry{Enabled: true, Keywords: []string{kw}, Content: content}
		}
	}
	s := newDialogueSetup(t, false, mutate)
	started := s.start(t)
	keywords := make([]string, 0, 60)
	for i := 0; i < 60; i++ {
		keywords = append(keywords, fmt.Sprintf("kw%03d", i))
	}
	bigInput := strings.Join(keywords, " ")
	warmInput := strings.Repeat("a", 16*1024)
	var failedRunID string
	for warm := 0; warm <= 4; warm++ {
		if warm > 0 {
			s.send(t, started.SessionID, fmt.Sprintf("warm-%d", warm), 0, warmInput)
		}
		err := s.sendErr(t, started.SessionID, fmt.Sprintf("big-%d", warm), 0, bigInput)
		if err == nil {
			continue
		}
		if player.ErrorCode(err) != player.CodeContextTooLarge {
			t.Fatalf("big turn (warm=%d): code = %q, want %q", warm, player.ErrorCode(err), player.CodeContextTooLarge)
		}
		turns := s.rt.Traces().ListTurns(started.DialogueSessionID)
		for _, tr := range turns {
			if tr.Diagnostic != nil && tr.Diagnostic.Code == "context_too_large" {
				failedRunID = tr.RunID
			}
		}
		if failedRunID == "" {
			t.Fatal("no turn trace carries the context_too_large diagnostic")
		}
		return
	}
	t.Fatal("no big turn failed with context_too_large after 4 warm-up turns")
}

// History returns the actual committed user input verbatim, even
// when it ends in a valid-looking context block: the wrapper
// never persists enrichment, so nothing is stripped.
func TestDialogueHistoryPreservesRawInput(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	input := "hello\n\n" + contextBlockLabel + "\n" + `{"character":{"id":"mara"},"state":{"page":"chat"}}`
	s.send(t, started.SessionID, "req-1", 0, input)
	adapter, err := NewDialogueAdapter(s.rt, s.reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	history, err := adapter.History(context.Background(), started.DialogueSessionID)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	for _, msg := range history {
		if msg.Role == "user" {
			if msg.Text != input {
				t.Fatalf("History user text = %q, want the raw input %q", msg.Text, input)
			}
			return
		}
	}
	t.Fatal("History has no user message")
}

// A missing own Run with a different active reservation does not
// declare the turn unrecoverable: the session is not verified idle,
// so the fence and the own slot stay held until the active Run
// resolves, just as the foreign missing path requires.
func TestDialogueReconcileTurnMissingOwnRunWithActiveReservationStaysFenced(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	blockCtx, blockCancel := context.WithCancel(context.Background())
	defer blockCancel()
	done := make(chan error, 1)
	go func() {
		done <- s.sendErrCtx(t, blockCtx, started.SessionID, "req-block", 0, "block please")
	}()
	deadline := time.Now().Add(10 * time.Second)
	for s.fx.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s.fx.count() == 0 {
		t.Fatal("provider request did not arrive")
	}
	adapter, err := NewDialogueAdapter(s.rt, s.reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	rec, err := adapter.ReconcileTurn(context.Background(), started.DialogueSessionID, "bogus-run", true)
	if err != nil {
		t.Fatalf("ReconcileTurn: %v", err)
	}
	if rec.Terminal {
		t.Fatal("ReconcileTurn(missing own Run, active reservation): Terminal = true, want false")
	}
	blockCancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("blocked turn did not complete after cancel")
	}
}

// A diagnostic the invocation sets after the turn trace copy was
// taken but before terminal publication must still reach a delayed
// reconciliation: the adapter keeps bounded access to the actual
// owned pending diagnostic (the live wrapper) until terminal,
// and the trace copy is only the fallback. Here the trace copy is
// missing — the Run failed without a build diagnostic at copy
// time — and the live pending diagnostic selects the typed error.
// After the terminal reconciliation the pending entry is released
// and the trace copy is refreshed, so a later reconciliation still
// classifies with the same typed error.
func TestDialogueReconcileTurnLateDiagnosticUsesPending(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	if err := s.sendErr(t, started.SessionID, "req-1", 0, "fail please"); err == nil {
		t.Fatal("SendMessage(fail please) = nil, want a failure")
	}
	turns := s.rt.Traces().ListTurns(started.DialogueSessionID)
	if len(turns) != 1 {
		t.Fatalf("turn traces = %d, want 1", len(turns))
	}
	runID := turns[0].RunID
	// The trace copy is missing: the Run failed without a build
	// diagnostic, so nothing was retained at copy time.
	if got := s.rt.Traces().TurnDiagnostic(started.DialogueSessionID, runID); got != nil {
		t.Fatalf("trace diagnostic = %+v, want nil (the stale/missing copy)", got)
	}
	adapter, err := NewDialogueAdapter(s.rt, s.reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	// The invocation sets its diagnostic after the trace copy:
	// the live wrapper carries it.
	wrapper := &ContextModel{}
	wrapper.setDiagnostic(BuildDiagnostic{Code: "context_too_large", Message: "dialogue context is too large"})
	ref := domain.RunRef{SessionID: started.DialogueSessionID, RunID: runID}
	adapter.retainPendingDiagnostic(ref, wrapper)
	rec, err := adapter.ReconcileTurn(context.Background(), started.DialogueSessionID, runID, true)
	if err != nil {
		t.Fatalf("ReconcileTurn: %v", err)
	}
	if !rec.Terminal {
		t.Fatal("ReconcileTurn: Terminal = false, want true")
	}
	if rec.Err == nil || player.ErrorCode(rec.Err) != player.CodeContextTooLarge {
		t.Fatalf("ReconcileTurn err = %v, want context_too_large (the live pending diagnostic, not the missing trace copy)", rec.Err)
	}
	// Terminal: the pending entry is released and the trace copy
	// is refreshed from the live diagnostic.
	if _, present := adapter.pendingDiagnostic(ref); present {
		t.Fatalf("pending diagnostic after terminal = retained, want released")
	}
	if got := s.rt.Traces().TurnDiagnostic(started.DialogueSessionID, runID); got == nil || got.Code != "context_too_large" {
		t.Fatalf("trace diagnostic after terminal = %+v, want context_too_large (refreshed)", got)
	}
	// A later reconciliation reads the refreshed trace copy.
	rec2, err := adapter.ReconcileTurn(context.Background(), started.DialogueSessionID, runID, true)
	if err != nil {
		t.Fatalf("ReconcileTurn again: %v", err)
	}
	if !rec2.Terminal || rec2.Err == nil || player.ErrorCode(rec2.Err) != player.CodeContextTooLarge {
		t.Fatalf("ReconcileTurn again = %+v, want terminal context_too_large", rec2)
	}
}

// pendingDiagnosticRetained reports whether the adapter still
// retains the owned pending diagnostic entry for ref.
func pendingDiagnosticRetained(a *DialogueAdapter, ref domain.RunRef) bool {
	a.pendingMu.Lock()
	defer a.pendingMu.Unlock()
	_, ok := a.pendingDiagnostics[ref]
	return ok
}

// A terminal reconciliation of a missing own session or a
// missing own Run with a verified idle session releases the
// owned pending diagnostic wrapper: the Run can never publish,
// so the ContextModel and its Enrich closure (pinned
// definition/snapshot/lore) must not linger in the registry.
// A missing Run with a different active reservation keeps the
// entry: the Run may still publish. Closing the session and
// admitting a later turn still work after the release.
func TestDialogueReconcileTurnMissingOwnReleasesPendingDiagnostic(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	adapter, err := NewDialogueAdapter(s.rt, s.reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	ctx := context.Background()

	// Session gone: terminal, unrecoverable — the wrapper is released.
	gone := domain.RunRef{SessionID: "no-such-session", RunID: "run-1"}
	adapter.retainPendingDiagnostic(gone, &ContextModel{})
	rec, err := adapter.ReconcileTurn(ctx, "no-such-session", "run-1", true)
	if err != nil {
		t.Fatalf("ReconcileTurn(session gone): %v", err)
	}
	if !rec.Terminal {
		t.Fatal("ReconcileTurn(session gone): Terminal = false, want true")
	}
	if pendingDiagnosticRetained(adapter, gone) {
		t.Fatal("pending diagnostic retained after terminal session-gone reconciliation, want released")
	}

	// Missing own Run, session verified idle: terminal — released.
	started := s.start(t)
	s.send(t, started.SessionID, "req-1", 0, "hello")
	idle := domain.RunRef{SessionID: started.DialogueSessionID, RunID: "bogus-run"}
	adapter.retainPendingDiagnostic(idle, &ContextModel{})
	rec, err = adapter.ReconcileTurn(ctx, started.DialogueSessionID, "bogus-run", true)
	if err != nil {
		t.Fatalf("ReconcileTurn(missing own Run, idle): %v", err)
	}
	if !rec.Terminal {
		t.Fatal("ReconcileTurn(missing own Run, idle): Terminal = false, want true")
	}
	if pendingDiagnosticRetained(adapter, idle) {
		t.Fatal("pending diagnostic retained after terminal missing-own-Run reconciliation, want released")
	}

	// Close the idle session, then admit a later turn: the
	// release left nothing wedged.
	if err := adapter.CloseSession(ctx, started.DialogueSessionID); err != nil {
		t.Fatalf("CloseSession: %v", err)
	}
	started2, err := s.svc.Start(ctx, player.StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "start-2"})
	if err != nil {
		t.Fatalf("Start again: %v", err)
	}
	s.send(t, started2.SessionID, "req-2", 0, "hello again")

	// Missing own Run with a different active reservation: the
	// fence stays raised and the entry is kept. A message turn
	// does not advance the state sequence, so the blocked turn
	// still expects sequence 0.
	blockCtx, blockCancel := context.WithCancel(context.Background())
	defer blockCancel()
	done := make(chan error, 1)
	before := s.fx.count()
	go func() {
		done <- s.sendErrCtx(t, blockCtx, started2.SessionID, "req-block", 0, "block please")
	}()
	deadline := time.Now().Add(10 * time.Second)
	for s.fx.count() == before && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s.fx.count() == before {
		t.Fatal("provider request did not arrive")
	}
	active := domain.RunRef{SessionID: started2.DialogueSessionID, RunID: "bogus-run-2"}
	adapter.retainPendingDiagnostic(active, &ContextModel{})
	rec, err = adapter.ReconcileTurn(ctx, started2.DialogueSessionID, "bogus-run-2", true)
	if err != nil {
		t.Fatalf("ReconcileTurn(missing own Run, active): %v", err)
	}
	if rec.Terminal {
		t.Fatal("ReconcileTurn(missing own Run, active reservation): Terminal = true, want false")
	}
	if !pendingDiagnosticRetained(adapter, active) {
		t.Fatal("pending diagnostic released for a missing own Run with an active reservation, want kept")
	}
	blockCancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("blocked turn did not complete after cancel")
	}
}

// A live owned wrapper with a nil diagnostic is authoritative
// over the turn trace copy: the most recent invocation built
// successfully, so a stale diagnostic retained on the trace
// must not select a typed failure for the terminal Run.
func TestDialogueReconcileTurnLiveNilDiagnosticBeatsStaleTrace(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	if err := s.sendErr(t, started.SessionID, "req-1", 0, "fail please"); err == nil {
		t.Fatal("SendMessage(fail please) = nil, want a failure")
	}
	turns := s.rt.Traces().ListTurns(started.DialogueSessionID)
	if len(turns) != 1 {
		t.Fatalf("turn traces = %d, want 1", len(turns))
	}
	runID := turns[0].RunID
	// The trace copy holds a stale typed diagnostic from an
	// earlier invocation; the live wrapper's most recent
	// invocation built successfully, so its diagnostic is nil.
	s.rt.Traces().AttachTurnDiagnostic(started.DialogueSessionID, runID, &BuildDiagnostic{Code: "context_too_large", Message: "stale"})
	adapter, err := NewDialogueAdapter(s.rt, s.reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	ref := domain.RunRef{SessionID: started.DialogueSessionID, RunID: runID}
	adapter.retainPendingDiagnostic(ref, &ContextModel{})
	rec, err := adapter.ReconcileTurn(context.Background(), started.DialogueSessionID, runID, true)
	if err != nil {
		t.Fatalf("ReconcileTurn: %v", err)
	}
	if !rec.Terminal {
		t.Fatal("ReconcileTurn: Terminal = false, want true")
	}
	if rec.Err == nil || player.ErrorCode(rec.Err) != player.CodeModelFailed {
		t.Fatalf("ReconcileTurn err = %v, want generic model_failed (the live nil diagnostic beats the stale trace copy)", rec.Err)
	}
}

// Closing an idle dialogue session releases its retained pending
// diagnostics: the session is gone, so a terminal-but-unreconciled
// outcome is unrecoverable and its wrapper must not linger.
func TestDialogueCloseSessionReleasesPendingDiagnostic(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	started := s.start(t)
	s.send(t, started.SessionID, "req-1", 0, "hello")
	turns := s.rt.Traces().ListTurns(started.DialogueSessionID)
	if len(turns) != 1 {
		t.Fatalf("turn traces = %d, want 1", len(turns))
	}
	adapter, err := NewDialogueAdapter(s.rt, s.reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	ref := domain.RunRef{SessionID: started.DialogueSessionID, RunID: turns[0].RunID}
	adapter.retainPendingDiagnostic(ref, &ContextModel{})
	if err := adapter.CloseSession(context.Background(), started.DialogueSessionID); err != nil {
		t.Fatalf("CloseSession: %v", err)
	}
	if pendingDiagnosticRetained(adapter, ref) {
		t.Fatal("pending diagnostic retained after closing the session, want released")
	}
}

// An interrupted SendTurn retains the owned pending diagnostic
// while the outcome is uncertain, and releases it once the Run's
// outcome is terminal. The blocked Run's wrapper is retained even
// though no diagnostic was set at copy time.
func TestDialogueSendTurnRetainsPendingDiagnosticUntilTerminal(t *testing.T) {
	s := newDialogueSetup(t, false, nil)
	adapter, err := NewDialogueAdapter(s.rt, s.reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	adapter.ReconcileTimeout = time.Millisecond
	svc, err := player.NewService(s.reader, player.Config{
		Dialogue: adapter,
		Catalog:  s.catalog,
		NewSessionID: func() (string, error) {
			return fmt.Sprintf("play-late-diag-%d", time.Now().UnixNano()), nil
		},
	})
	if err != nil {
		t.Fatalf("player.NewService: %v", err)
	}
	started, err := svc.Start(context.Background(), player.StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "start-1"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	blockCtx, blockCancel := context.WithCancel(context.Background())
	defer blockCancel()
	done := make(chan error, 1)
	go func() {
		_, err := svc.SendMessage(blockCtx, started.SessionID, player.SendMessageRequest{RequestID: "req-block", ExpectedStateSequence: 0, Input: "block please"})
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for s.fx.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s.fx.count() == 0 {
		t.Fatal("provider request did not arrive")
	}
	// While the turn is blocked, the owned wrapper is retained
	// as the pending diagnostic: the invocation may still set
	// its diagnostic before terminal publication.
	turns := s.rt.Traces().ListTurns(started.DialogueSessionID)
	if len(turns) != 1 {
		t.Fatalf("turn traces = %d, want 1", len(turns))
	}
	runID := turns[0].RunID
	ref := domain.RunRef{SessionID: started.DialogueSessionID, RunID: runID}
	retained := func() bool {
		adapter.pendingMu.Lock()
		defer adapter.pendingMu.Unlock()
		_, ok := adapter.pendingDiagnostics[ref]
		return ok
	}
	if !retained() {
		t.Fatal("pending diagnostic was not retained while the turn is in flight")
	}
	// Cancel the wait: the turn completes (terminal cancellation
	// once the blocked provider unblocks, or uncertain while the
	// Run is still active). Either way the entry is released
	// once a terminal decision is made; an uncertain turn keeps
	// it until a delayed reconciliation decides it.
	blockCancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("blocked SendMessage = nil, want an error")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("blocked turn did not complete after cancel")
	}
	if !retained() {
		// The turn decided terminally and released the entry.
		return
	}
	// The turn returned uncertain: the entry stays retained
	// until a delayed reconciliation decides the Run terminal.
	rec, err := adapter.ReconcileTurn(context.Background(), started.DialogueSessionID, runID, true)
	if err != nil {
		t.Fatalf("ReconcileTurn: %v", err)
	}
	if !rec.Terminal {
		t.Fatal("ReconcileTurn: Terminal = false, want true")
	}
	if retained() {
		t.Fatal("pending diagnostic was not released after the terminal reconciliation")
	}
}
