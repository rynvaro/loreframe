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
// adapter tests. Revisions are immutable once put.
type testRevisionReader struct {
	mu        sync.Mutex
	revisions map[string]*player.Revision
	err       error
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
	if r.err != nil {
		return nil, r.err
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
	_, err := s.svc.SendMessage(context.Background(), sessionID, player.SendMessageRequest{RequestID: requestID, ExpectedStateSequence: seq, Input: input})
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
		t.Fatal("SendTurn(matcher error) = nil, want model_failed")
	}
	if player.ErrorCode(err) != player.CodeModelFailed {
		t.Fatalf("SendTurn(matcher error) code = %q, want %q", player.ErrorCode(err), player.CodeModelFailed)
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
		if player.ErrorCode(err) != player.CodeModelFailed {
			t.Fatalf("big turn (warm=%d): code = %q, want %q", warm, player.ErrorCode(err), player.CodeModelFailed)
		}
		if !strings.Contains(err.Error(), "context_too_large") {
			t.Fatalf("big turn (warm=%d): %v, want the context_too_large diagnostic", warm, err)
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
			name:     "completed without a final message is a confirmed failure",
			run:      testRunSnapshot(domain.RunStatusCompleted, ""),
			session:  testSessionSnapshot("", history),
			wantCode: player.CodeModelFailed,
		},
		{
			name: "completed with final missing from transcript is a confirmed failure",
			run: domain.RunSnapshot{
				Ref:    domain.RunRef{SessionID: "dlg-1", RunID: "run-1"},
				Status: domain.RunStatusCompleted,
				Transcript: []domain.Message{
					{ID: "msg-user", RunID: "run-1", Role: domain.MessageRoleUser, Text: "hello"},
				},
				FinalMessageID: "msg-gone",
			},
			session:  testSessionSnapshot("", history),
			wantCode: player.CodeModelFailed,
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
			session:  testSessionSnapshot("", history),
			wantCode: player.CodeModelFailed,
		},
		{
			name:       "failed run carries the diagnostic code",
			run:        testRunSnapshot(domain.RunStatusFailed, ""),
			session:    testSessionSnapshot("", history),
			diag:       &BuildDiagnostic{Code: "context_too_large", Message: "derived request exceeds 262144 bytes"},
			wantCode:   player.CodeModelFailed,
			wantErrMsg: "context_too_large",
		},
		{
			name:     "cancelled run is a confirmed failure",
			run:      testRunSnapshot(domain.RunStatusCancelled, ""),
			session:  testSessionSnapshot("", history),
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
