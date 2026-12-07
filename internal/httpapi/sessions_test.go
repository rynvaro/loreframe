package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/loreframe/internal/admission"
	"github.com/rynvaro/loreframe/internal/agent"
	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/player"
	"github.com/rynvaro/loreframe/internal/storage"
	"github.com/rynvaro/loreframe/internal/work"
)

// This file tests the D7 session routes and the single-service UI
// serving. The composed server runs against a minimal fake
// OpenAI-compatible endpoint (text answers, plus one propose_changes
// tool call for the creator proposal path) and real SQLite, so the
// session DTOs, error mapping, replay and admission behaviour are
// verified through actual HTTP.

// --- Fake provider ---

// fakeProviderServer is a minimal Chat Completions endpoint for
// session tests. It answers by scanning the raw request body:
//   - a tool result carrying a candidateId means the creator already
//     proposed: answer with text.
//   - "creator propose" means the creator's first turn: emit one
//     propose_changes tool call with a valid set_title operation.
//   - anything else: answer with text.
type fakeProviderServer struct {
	mu       sync.Mutex
	requests int
	server   *httptest.Server
	pause    chan struct{}
	release  chan struct{}
}

func newFakeProviderServer(t *testing.T) *fakeProviderServer {
	t.Helper()
	f := &fakeProviderServer{}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeProviderServer) handle(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.requests++
	pause, release := f.pause, f.release
	f.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	switch {
	case pause != nil && strings.Contains(string(raw), "pause activity fixture"):
		close(pause)
		select {
		case <-release:
			_, _ = w.Write([]byte(sseText("Finished responding.")))
		case <-r.Context().Done():
		}
	case strings.Contains(string(raw), "proposal rejected"):
		_, _ = w.Write([]byte(sseText("That did not work.")))
	case strings.Contains(string(raw), "creator propose bad"):
		_, _ = w.Write([]byte(sseToolCall("call_bad", "propose_changes", `{"operations":[{"op":"upsert_element","pageId":"chat","element":{"id":"bad","kind":"button","label":"Bad","actionId":"missing-action"}}]}`)))
	case strings.Contains(string(raw), "huge response"):
		_, _ = w.Write([]byte(sseText(strings.Repeat("x", 2<<20))))
	case strings.Contains(string(raw), "big please"):
		_, _ = w.Write([]byte(sseText(strings.Repeat("x", 300<<10))))
	case strings.Contains(string(raw), "candidateId") && strings.Contains(string(raw), "escape-heavy"):
		// An escape-heavy acknowledgement after a proposal: 400 KiB
		// of "<" encodes to ~2.4 MiB of JSON, past the 2 MiB wire
		// cap, although the raw text is inside the 1 MiB Run
		// output bound.
		_, _ = w.Write([]byte(sseText(strings.Repeat("<", 400<<10))))
	case strings.Contains(string(raw), "candidateId"):
		_, _ = w.Write([]byte(sseText("Proposed.")))
	case strings.Contains(string(raw), "creator propose"):
		_, _ = w.Write([]byte(sseToolCall("call_1", "propose_changes", `{"operations":[{"op":"set_title","title":"New Title"}]}`)))
	case strings.Contains(string(raw), "escape-heavy"):
		// An escape-heavy answer: 400 KiB of "<" is inside the
		// 1 MiB Run output bound but encodes past the 2 MiB wire
		// cap (Go escapes "<" as the six-byte "\u003c").
		_, _ = w.Write([]byte(sseText(strings.Repeat("<", 400<<10))))
	default:
		_, _ = w.Write([]byte(sseText("Hello there.")))
	}
}

func (f *fakeProviderServer) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

// sseChunk renders one Chat Completions streaming chunk.
func sseChunk(delta, finish string) string {
	return "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"test-model\",\"choices\":[{\"index\":0,\"delta\":" + delta + ",\"finish_reason\":" + finish + "}],\"usage\":null}\n\n"
}

// sseText renders a one-chunk text answer.
func sseText(text string) string {
	return sseChunk(`{"content":`+strconv.Quote(text)+`}`, `"stop"`) + "data: [DONE]\n\n"
}

// sseToolCall renders a one-chunk tool call answer.
func sseToolCall(callID, name, args string) string {
	argsJSON, _ := json.Marshal(args)
	delta := `{"tool_calls":[{"index":0,"id":"` + callID + `","type":"function","function":{"name":"` + name + `","arguments":` + string(argsJSON) + `}}]}`
	return sseChunk(delta, `"tool_calls"`) + "data: [DONE]\n\n"
}

// --- Composed session test server ---

// workRevisionReader adapts the work service to the player
// RevisionReader port (the same small adapter the composition root
// uses at the wiring boundary).
type workRevisionReader struct {
	svc *work.WorkService
}

func (r workRevisionReader) ReadRevision(ctx context.Context, workID, revisionID string) (*player.Revision, error) {
	rev, err := r.svc.Revision(ctx, workID, revisionID)
	if err != nil {
		var re *work.RepositoryError
		if errors.As(err, &re) && re.Code == work.CodeRevisionNotFound {
			return nil, fmt.Errorf("%w: %w", player.ErrRevisionNotFound, err)
		}
		return nil, err
	}
	return &player.Revision{WorkID: rev.WorkID, RevisionID: rev.ID, Definition: rev.Definition}, nil
}

// sessionTestServer is one live HTTP server with the full T10
// composition: the fake provider, the shared Runtime, the creator
// service and session manager, the gated dialogue adapter, the
// player service and the HTTP server. offline builds the same server
// without a Runtime: play sessions work, dialogue and creator
// messages fail fast with execution_failed.
type sessionTestServer struct {
	testServer
	provider *fakeProviderServer
	gate     *admission.Gate
}

type sessionServerOptions struct {
	debugTrace bool
	offline    bool
	webDir     string
}

func newSessionTestServer(t *testing.T, opts sessionServerOptions) *sessionTestServer {
	t.Helper()
	cat, err := assets.Load(filepath.Join("..", "..", "assets", "catalog.json"))
	if err != nil {
		t.Fatalf("load test catalog: %v", err)
	}
	store, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"), storage.WithCatalog(cat))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc, err := work.NewWorkService(store, cat)
	if err != nil {
		t.Fatalf("create test work service: %v", err)
	}
	gate := admission.NewGate(admission.Config{})
	reader := workRevisionReader{svc: svc}
	var srv *Server
	provider := newFakeProviderServer(t)
	if opts.offline {
		playerSvc, err := player.NewService(reader, player.Config{Admission: gate})
		if err != nil {
			t.Fatalf("create player service: %v", err)
		}
		srv = NewServerWithOptions(svc, cat, store.DB(), nil, ServerOptions{
			Player: playerSvc,
			WebDir: opts.webDir,
		})
	} else {
		rt, err := agent.NewRuntime(agent.ProviderConfig{
			BaseURL:    provider.server.URL,
			ModelRef:   "test-model",
			APIKey:     "test-key",
			DebugTrace: opts.debugTrace,
		})
		if err != nil {
			t.Fatalf("create runtime: %v", err)
		}
		creatorSvc, err := agent.NewCreatorService(rt, svc, store, cat)
		if err != nil {
			t.Fatalf("create creator service: %v", err)
		}
		creators, err := agent.NewCreatorSessions(creatorSvc, rt, gate, nil, 0, nil)
		if err != nil {
			t.Fatalf("create creator sessions: %v", err)
		}
		adapter, err := agent.NewDialogueAdapter(rt, reader)
		if err != nil {
			t.Fatalf("create dialogue adapter: %v", err)
		}
		gated, err := agent.NewGatedDialogue(adapter, rt, gate)
		if err != nil {
			t.Fatalf("create gated dialogue: %v", err)
		}
		playerSvc, err := player.NewService(reader, player.Config{
			Dialogue:   gated,
			Reconciler: gated,
			Admission:  gate,
		})
		if err != nil {
			t.Fatalf("create player service: %v", err)
		}
		srv = NewServerWithOptions(svc, cat, store.DB(), nil, ServerOptions{
			Player:     playerSvc,
			Creators:   creators,
			Traces:     rt.Traces(),
			DebugTrace: opts.debugTrace,
			WebDir:     opts.webDir,
		})
	}
	live := httptest.NewServer(srv.Handler())
	t.Cleanup(live.Close)
	return &sessionTestServer{
		testServer: testServer{
			t:       t,
			server:  srv,
			handler: srv.Handler(),
			live:    live,
			client:  &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
			svc:     svc,
			store:   store,
			catalog: cat,
		},
		provider: provider,
		gate:     gate,
	}
}

// mustCreatePlaySession creates a play session through the API.
func (ts *sessionTestServer) mustCreatePlaySession(t *testing.T, requestID, workID, revID string) player.StartResult {
	t.Helper()
	body := map[string]any{"requestId": requestID, "workId": workID, "revisionId": revID}
	status, data, _ := ts.do(t, http.MethodPost, "/api/play-sessions", body, nil)
	if status != http.StatusCreated {
		t.Fatalf("create play session: status = %d, body = %s", status, data)
	}
	var out player.StartResult
	decodeJSON(t, data, &out)
	if out.SessionID == "" || out.DialogueSessionID == "" {
		t.Fatalf("create play session: empty IDs in %s", data)
	}
	return out
}

// mustCreateCreatorSession creates a creator session through the API.
func (ts *sessionTestServer) mustCreateCreatorSession(t *testing.T, workID, requestID string) creatorSessionResponse {
	t.Helper()
	status, data, _ := ts.do(t, http.MethodPost, "/api/works/"+workID+"/creator-sessions", map[string]any{"requestId": requestID}, nil)
	if status != http.StatusCreated {
		t.Fatalf("create creator session: status = %d, body = %s", status, data)
	}
	var out creatorSessionResponse
	decodeJSON(t, data, &out)
	if out.SessionID == "" {
		t.Fatalf("create creator session: empty ID in %s", data)
	}
	return out
}

// mustCreateRichWork creates a work with a button wired to a notify
// action and a worldbook entry, and returns its IDs and head.
func (ts *sessionTestServer) mustCreateRichWork(t *testing.T, requestID, title string) (string, string) {
	t.Helper()
	w, r1 := ts.mustCreateWork(t, requestID, title)
	r2 := ts.mustManualSave(t, w, r1, requestID+"-rich", richOps)
	return w, r2
}

// TestPlaySessionsLifecycle covers the play session routes: create,
// read, one action, one message, feed, close and the closed read.
func TestPlaySessionsLifecycle(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	w, rev := ts.mustCreateRichWork(t, "ps-1", "Play")
	start := ts.mustCreatePlaySession(t, "ps-1-create", w, rev)
	if start.WorkID != w || start.RevisionID != rev {
		t.Fatalf("start = %+v, want work %s revision %s", start, w, rev)
	}
	if start.View == nil || start.View.Page.ID != "chat" {
		t.Fatalf("start view = %+v, want the chat page", start.View)
	}

	// Read the committed snapshot.
	status, data, _ := ts.do(t, http.MethodGet, "/api/play-sessions/"+start.SessionID, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("read play session: status = %d, body = %s", status, data)
	}
	var snap player.SessionSnapshot
	decodeJSON(t, data, &snap)
	if snap.SessionID != start.SessionID || snap.State.StateSequence != 0 {
		t.Fatalf("snapshot = %+v, want session %s sequence 0", snap, start.SessionID)
	}

	// One action on the wired button.
	status, data, _ = ts.do(t, http.MethodPost, "/api/play-sessions/"+start.SessionID+"/actions",
		map[string]any{"requestId": "ps-1-act", "pageId": "chat", "elementId": "btn", "expectedStateSequence": 0}, nil)
	if status != http.StatusOK {
		t.Fatalf("activate: status = %d, body = %s", status, data)
	}
	var act player.ActionResult
	decodeJSON(t, data, &act)
	if act.Sequence != 1 || act.Event == nil {
		t.Fatalf("action = %+v, want sequence 1 with an event", act)
	}

	// One dialogue message through the fake provider.
	status, data, _ = ts.do(t, http.MethodPost, "/api/play-sessions/"+start.SessionID+"/messages",
		map[string]any{"requestId": "ps-1-msg", "expectedStateSequence": 1, "input": "hello"}, nil)
	if status != http.StatusOK {
		t.Fatalf("message: status = %d, body = %s", status, data)
	}
	var msg playMessageResponse
	decodeJSON(t, data, &msg)
	if msg.Reply.Text != "Hello there." || msg.RunID == "" || msg.StateSequence != 1 {
		t.Fatalf("message = %+v, want the provider reply at sequence 1", msg)
	}
	if msg.TraceRef != msg.RunID {
		t.Fatalf("traceRef = %q, want the run %q", msg.TraceRef, msg.RunID)
	}

	// The feed carries the authored opening once, then the
	// committed action event and both committed dialogue messages
	// (the user input and the reply).
	status, data, _ = ts.do(t, http.MethodGet, "/api/play-sessions/"+start.SessionID+"/feed", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("feed: status = %d, body = %s", status, data)
	}
	var feed player.FeedPage
	decodeJSON(t, data, &feed)
	if len(feed.Entries) != 4 {
		t.Fatalf("feed entries = %+v, want the opening, the action event and both dialogue messages", feed.Entries)
	}
	if feed.Entries[0].Kind != "opening" || feed.Entries[1].Kind != "action" || feed.Entries[2].Role != "user" || feed.Entries[3].Role != "assistant" {
		t.Fatalf("feed entries = %+v, want opening, action, user, assistant in order", feed.Entries)
	}

	// Close, then the read reports session_not_found.
	status, data, _ = ts.do(t, http.MethodDelete, "/api/play-sessions/"+start.SessionID, nil, nil)
	if status != http.StatusNoContent {
		t.Fatalf("close: status = %d, body = %s", status, data)
	}
	status, data, _ = ts.do(t, http.MethodGet, "/api/play-sessions/"+start.SessionID, nil, nil)
	if status != http.StatusNotFound {
		t.Fatalf("read after close: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data).Error.Code; got != player.CodeSessionNotFound {
		t.Fatalf("read after close code = %q, want session_not_found", got)
	}
}

// TestPlaySessionsCreateReplay covers creation retry: the same
// request ID returns the original session, and the same ID with a
// different revision conflicts.
func TestPlaySessionsCreateReplay(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	w, rev := ts.mustCreateRichWork(t, "ps-rep", "Replay")
	first := ts.mustCreatePlaySession(t, "ps-rep-create", w, rev)
	status, data, _ := ts.do(t, http.MethodPost, "/api/play-sessions",
		map[string]any{"requestId": "ps-rep-create", "workId": w, "revisionId": rev}, nil)
	if status != http.StatusCreated {
		t.Fatalf("replay create: status = %d, body = %s", status, data)
	}
	var replay player.StartResult
	decodeJSON(t, data, &replay)
	if replay.SessionID != first.SessionID {
		t.Fatalf("replay session = %s, want the original %s", replay.SessionID, first.SessionID)
	}
	rev2 := ts.mustManualSave(t, w, rev, "ps-rep-2", `[{"op":"set_title","title":"Other"}]`)
	status, data, _ = ts.do(t, http.MethodPost, "/api/play-sessions",
		map[string]any{"requestId": "ps-rep-create", "workId": w, "revisionId": rev2}, nil)
	if status != http.StatusConflict {
		t.Fatalf("conflicting create: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data).Error.Code; got != player.CodeIdempotencyConflict {
		t.Fatalf("conflicting create code = %q, want idempotency_conflict", got)
	}
}

// TestPlaySessionsNotFound covers the missing-session reads and
// writes: every route reports 404 session_not_found.
func TestPlaySessionsNotFound(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/play-sessions/missing", nil},
		{http.MethodDelete, "/api/play-sessions/missing", nil},
		{http.MethodPost, "/api/play-sessions/missing/actions", map[string]any{"requestId": "x", "pageId": "chat", "elementId": "btn", "expectedStateSequence": 0}},
		{http.MethodPost, "/api/play-sessions/missing/messages", map[string]any{"requestId": "x", "expectedStateSequence": 0, "input": "hi"}},
		{http.MethodGet, "/api/play-sessions/missing/feed", nil},
		{http.MethodGet, "/api/play-sessions/missing/traces", nil},
	} {
		status, data, _ := ts.do(t, tc.method, tc.path, tc.body, nil)
		if status != http.StatusNotFound {
			t.Fatalf("%s %s: status = %d, body = %s", tc.method, tc.path, status, data)
		}
		if got := decodeError(t, data).Error.Code; got != player.CodeSessionNotFound {
			t.Fatalf("%s %s: code = %q, want session_not_found", tc.method, tc.path, got)
		}
	}
}

// TestPlayMessagesOffline covers the offline composition: play
// sessions work (actions and reads), dialogue messages fail fast
// with execution_failed, and creator sessions are not configured.
func TestPlayMessagesOffline(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{offline: true})
	w, rev := ts.mustCreateRichWork(t, "ps-off", "Offline")
	start := ts.mustCreatePlaySession(t, "ps-off-create", w, rev)
	status, data, _ := ts.do(t, http.MethodPost, "/api/play-sessions/"+start.SessionID+"/actions",
		map[string]any{"requestId": "ps-off-act", "pageId": "chat", "elementId": "btn", "expectedStateSequence": 0}, nil)
	if status != http.StatusOK {
		t.Fatalf("offline action: status = %d, body = %s", status, data)
	}
	status, data, _ = ts.do(t, http.MethodPost, "/api/play-sessions/"+start.SessionID+"/messages",
		map[string]any{"requestId": "ps-off-msg", "expectedStateSequence": 1, "input": "hello"}, nil)
	if status != http.StatusInternalServerError {
		t.Fatalf("offline message: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data).Error.Code; got != player.CodeExecutionFailed {
		t.Fatalf("offline message code = %q, want execution_failed", got)
	}
	status, data, _ = ts.do(t, http.MethodPost, "/api/works/"+w+"/creator-sessions", map[string]any{"requestId": "off-creator"}, nil)
	if status != http.StatusInternalServerError {
		t.Fatalf("offline creator create: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data).Error.Code; got != player.CodeExecutionFailed {
		t.Fatalf("offline creator create code = %q, want execution_failed", got)
	}
}

// TestPlayTraces covers the traces route: turn traces are always
// exposed, and provider request bodies appear only when debug
// tracing is on.
func TestPlayTraces(t *testing.T) {
	for _, debug := range []bool{false, true} {
		t.Run(map[bool]string{false: "debug-off", true: "debug-on"}[debug], func(t *testing.T) {
			ts := newSessionTestServer(t, sessionServerOptions{debugTrace: debug})
			w, rev := ts.mustCreateRichWork(t, "ps-tr", "Traces")
			start := ts.mustCreatePlaySession(t, "ps-tr-create", w, rev)
			status, data, _ := ts.do(t, http.MethodPost, "/api/play-sessions/"+start.SessionID+"/messages",
				map[string]any{"requestId": "ps-tr-msg", "expectedStateSequence": 0, "input": "hello"}, nil)
			if status != http.StatusOK {
				t.Fatalf("message: status = %d, body = %s", status, data)
			}
			var msg playMessageResponse
			decodeJSON(t, data, &msg)
			status, data, _ = ts.do(t, http.MethodGet, "/api/play-sessions/"+start.SessionID+"/traces", nil, nil)
			if status != http.StatusOK {
				t.Fatalf("traces: status = %d, body = %s", status, data)
			}
			var out traceResponse
			decodeJSON(t, data, &out)
			if out.DebugTraceEnabled != debug {
				t.Fatalf("debugTraceEnabled = %v, want %v", out.DebugTraceEnabled, debug)
			}
			if len(out.Turns) != 1 || out.Turns[0].RunID != msg.RunID {
				t.Fatalf("turns = %+v, want one turn for run %s", out.Turns, msg.RunID)
			}
			if out.Turns[0].RevisionID != rev || out.Turns[0].Sequence != 0 {
				t.Fatalf("turn = %+v, want revision %s sequence 0", out.Turns[0], rev)
			}
			if debug {
				if len(out.Requests) != 1 || out.Requests[0].RunID != msg.RunID {
					t.Fatalf("requests = %+v, want one request for run %s", out.Requests, msg.RunID)
				}
				if len(out.Requests[0].RequestBody) == 0 || out.Requests[0].Unavailable {
					t.Fatalf("request = %+v, want a captured body", out.Requests[0])
				}
				// The captured body is the redacted outgoing request:
				// it names the model and carries no secret.
				var body map[string]any
				if err := json.Unmarshal(out.Requests[0].RequestBody, &body); err != nil {
					t.Fatalf("request body is not JSON: %v", err)
				}
				if body["model"] != "test-model" {
					t.Fatalf("request body model = %v, want test-model", body["model"])
				}
			} else {
				if len(out.Requests) != 0 {
					t.Fatalf("requests = %+v, want none with debug tracing off", out.Requests)
				}
			}
		})
	}
}

// TestCreatorSessionsLifecycle covers the creator session routes:
// create, read, one answer message, close and the closed read.
func TestCreatorSessionsLifecycle(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	w, rev := ts.mustCreateRichWork(t, "cs-1", "Creator")
	sess := ts.mustCreateCreatorSession(t, w, "cs-create")
	if sess.WorkID != w || sess.Attempts != 0 || sess.Pending {
		t.Fatalf("session = %+v, want work %s with no attempts", sess, w)
	}
	status, data, _ := ts.do(t, http.MethodGet, "/api/creator-sessions/"+sess.SessionID, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("read creator session: status = %d, body = %s", status, data)
	}
	var read creatorSessionResponse
	decodeJSON(t, data, &read)
	if read.SessionID != sess.SessionID {
		t.Fatalf("read = %+v, want session %s", read, sess.SessionID)
	}
	before := ts.provider.count()
	status, data, _ = ts.do(t, http.MethodPost, "/api/creator-sessions/"+sess.SessionID+"/messages",
		map[string]any{"requestId": "cs-1-msg", "baseRevisionId": rev, "input": "hello"}, nil)
	if status != http.StatusOK {
		t.Fatalf("message: status = %d, body = %s", status, data)
	}
	var out creatorMessageResponse
	decodeJSON(t, data, &out)
	if out.Outcome != string(agent.CreatorOutcomeAnswer) || out.Reply != "Hello there." {
		t.Fatalf("outcome = %+v, want answer with the provider reply", out)
	}
	if out.RunRef.RunID == "" || out.RunStatus != "completed" {
		t.Fatalf("outcome = %+v, want a completed run ref", out)
	}
	status, data, _ = ts.do(t, http.MethodGet, "/api/creator-sessions/"+sess.SessionID, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("read after message: status = %d, body = %s", status, data)
	}
	decodeJSON(t, data, &read)
	if read.Attempts != 1 {
		t.Fatalf("attempts = %d, want 1", read.Attempts)
	}
	if ts.provider.count() != before+1 {
		t.Fatalf("provider requests = %d, want one model call", ts.provider.count()-before)
	}
	status, data, _ = ts.do(t, http.MethodDelete, "/api/creator-sessions/"+sess.SessionID, nil, nil)
	if status != http.StatusNoContent {
		t.Fatalf("close: status = %d, body = %s", status, data)
	}
	status, data, _ = ts.do(t, http.MethodGet, "/api/creator-sessions/"+sess.SessionID, nil, nil)
	if status != http.StatusNotFound {
		t.Fatalf("read after close: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data).Error.Code; got != "session_not_found" {
		t.Fatalf("read after close code = %q, want session_not_found", got)
	}
}

// TestCreatorMessageProposal covers the proposal path end to end:
// TestCreatorSessionCreationIdempotent covers creator creation
// idempotency at the wire (D7 sections 4 and 7): an identical
// requestId replays the original session, the same ID with a
// different work conflicts, and a retry after close reports
// session_closed instead of resurrecting the session.
func TestCreatorSessionCreationIdempotent(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	w, _ := ts.mustCreateRichWork(t, "cs-idem", "Idempotent")
	w2, _ := ts.mustCreateRichWork(t, "cs-idem-2", "Other")
	body := map[string]any{"requestId": "cs-idem-create"}
	status, data, _ := ts.do(t, http.MethodPost, "/api/works/"+w+"/creator-sessions", body, nil)
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d, body = %s", status, data)
	}
	var first creatorSessionResponse
	decodeJSON(t, data, &first)
	status, data, _ = ts.do(t, http.MethodPost, "/api/works/"+w+"/creator-sessions", body, nil)
	if status != http.StatusCreated {
		t.Fatalf("retry create: status = %d, body = %s", status, data)
	}
	var replayed creatorSessionResponse
	decodeJSON(t, data, &replayed)
	if replayed.SessionID != first.SessionID {
		t.Fatalf("retry create = %q, want the original %q", replayed.SessionID, first.SessionID)
	}
	status, data, _ = ts.do(t, http.MethodPost, "/api/works/"+w2+"/creator-sessions", body, nil)
	if status != http.StatusConflict {
		t.Fatalf("conflict create: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data).Error.Code; got != "idempotency_conflict" {
		t.Fatalf("conflict code = %q, want idempotency_conflict", got)
	}
	status, _, _ = ts.do(t, http.MethodDelete, "/api/creator-sessions/"+first.SessionID, nil, nil)
	if status != http.StatusNoContent {
		t.Fatalf("close: status = %d", status)
	}
	status, data, _ = ts.do(t, http.MethodPost, "/api/works/"+w+"/creator-sessions", body, nil)
	if status != http.StatusConflict {
		t.Fatalf("retry after close: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data).Error.Code; got != "session_closed" {
		t.Fatalf("retry after close code = %q, want session_closed", got)
	}
}

// the fake provider proposes, the proposal is durably saved, and a
// same-request retry replays it without a new model call.
func TestCreatorMessageProposal(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	w, rev := ts.mustCreateRichWork(t, "cs-prop", "Proposal")
	sess := ts.mustCreateCreatorSession(t, w, "cs-prop-create")
	status, data, _ := ts.do(t, http.MethodPost, "/api/creator-sessions/"+sess.SessionID+"/messages",
		map[string]any{"requestId": "cs-prop-msg", "baseRevisionId": rev, "input": "creator propose"}, nil)
	if status != http.StatusOK {
		t.Fatalf("message: status = %d, body = %s", status, data)
	}
	var out creatorMessageResponse
	decodeJSON(t, data, &out)
	if out.Outcome != string(agent.CreatorOutcomeProposalSaved) || out.ProposalID == "" {
		t.Fatalf("outcome = %+v, want proposal_saved with an ID", out)
	}
	if out.ProposalStatus != string(work.ProposalPending) {
		t.Fatalf("proposalStatus = %q, want pending", out.ProposalStatus)
	}
	// The proposal is durable: the proposal route reads it.
	status, data, _ = ts.do(t, http.MethodGet, "/api/proposals/"+out.ProposalID, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("read proposal: status = %d, body = %s", status, data)
	}
	var prop proposalDetail
	decodeJSON(t, data, &prop)
	if prop.Candidate == nil || prop.Candidate.Title != "New Title" {
		t.Fatalf("proposal candidate = %+v, want the new title", prop.Candidate)
	}
	// A same-request retry replays the saved proposal, and the
	// reply is omitted on replay (the original text is not
	// retained). No new model call is made.
	before := ts.provider.count()
	status, data, _ = ts.do(t, http.MethodPost, "/api/creator-sessions/"+sess.SessionID+"/messages",
		map[string]any{"requestId": "cs-prop-msg", "baseRevisionId": rev, "input": "creator propose"}, nil)
	if status != http.StatusOK {
		t.Fatalf("replay: status = %d, body = %s", status, data)
	}
	var replay creatorMessageResponse
	decodeJSON(t, data, &replay)
	if replay.ProposalID != out.ProposalID || replay.RunRef.RunID != out.RunRef.RunID {
		t.Fatalf("replay = %+v, want the original proposal %s", replay, out.ProposalID)
	}
	if replay.Reply != "" {
		t.Fatalf("replay reply = %q, want empty (not retained)", replay.Reply)
	}
	if ts.provider.count() != before {
		t.Fatal("the durable replay made a model call")
	}
	// The same session, a missing session and a stale base are
	// covered by the durable replay: close the session, then the
	// same request still replays the saved proposal.
	status, data, _ = ts.do(t, http.MethodDelete, "/api/creator-sessions/"+sess.SessionID, nil, nil)
	if status != http.StatusNoContent {
		t.Fatalf("close: status = %d, body = %s", status, data)
	}
	status, data, _ = ts.do(t, http.MethodPost, "/api/creator-sessions/"+sess.SessionID+"/messages",
		map[string]any{"requestId": "cs-prop-msg", "baseRevisionId": rev, "input": "creator propose"}, nil)
	if status != http.StatusOK {
		t.Fatalf("replay after close: status = %d, body = %s", status, data)
	}
	var replayed creatorMessageResponse
	decodeJSON(t, data, &replayed)
	if replayed.ProposalID != out.ProposalID {
		t.Fatalf("replay after close = %+v, want the original proposal %s", replayed, out.ProposalID)
	}
	if ts.provider.count() != before {
		t.Fatal("the replay after close made a model call")
	}
}

// TestCreatorMessageStaleBase covers the stale-base rejection: after
// the head advances, a message naming the old base is rejected with
// 409 stale_revision and no model call.
func TestCreatorMessageStaleBase(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	w, rev := ts.mustCreateRichWork(t, "cs-stale", "Stale")
	sess := ts.mustCreateCreatorSession(t, w, "cs-stale-create")
	rev2 := ts.mustManualSave(t, w, rev, "cs-stale-2", `[{"op":"set_title","title":"Newer"}]`)
	before := ts.provider.count()
	status, data, _ := ts.do(t, http.MethodPost, "/api/creator-sessions/"+sess.SessionID+"/messages",
		map[string]any{"requestId": "cs-stale-msg", "baseRevisionId": rev, "input": "hello"}, nil)
	if status != http.StatusConflict {
		t.Fatalf("stale base: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data).Error.Code; got != work.CodeStaleRevision {
		t.Fatalf("stale base code = %q, want stale_revision", got)
	}
	if ts.provider.count() != before {
		t.Fatal("a stale-base rejection made a model call")
	}
	// The new base is accepted.
	status, data, _ = ts.do(t, http.MethodPost, "/api/creator-sessions/"+sess.SessionID+"/messages",
		map[string]any{"requestId": "cs-stale-msg2", "baseRevisionId": rev2, "input": "hello"}, nil)
	if status != http.StatusOK {
		t.Fatalf("current base: status = %d, body = %s", status, data)
	}
}

// TestCreatorSessionsMissing covers the missing-session creator
// paths: reads, closes and messages without a saved proposal report
// 404 session_not_found.
func TestCreatorSessionsMissing(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/creator-sessions/missing", nil},
		{http.MethodDelete, "/api/creator-sessions/missing", nil},
		{http.MethodPost, "/api/creator-sessions/missing/messages", map[string]any{"requestId": "x", "baseRevisionId": "rev", "input": "hi"}},
	} {
		status, data, _ := ts.do(t, tc.method, tc.path, tc.body, nil)
		if status != http.StatusNotFound {
			t.Fatalf("%s %s: status = %d, body = %s", tc.method, tc.path, status, data)
		}
		if got := decodeError(t, data).Error.Code; got != "session_not_found" {
			t.Fatalf("%s %s: code = %q, want session_not_found", tc.method, tc.path, got)
		}
	}
}

// TestCreatorErrorMapping covers the creator error to HTTP status
// mapping directly, including the runRef/runStatus context. The
// internal session_busy code maps to the D7 wire code busy (409):
// session_busy is the Axiom store error name, not a D7 wire code.
func TestCreatorErrorMapping(t *testing.T) {
	cases := []struct {
		code     string
		wantCode string
		status   int
	}{
		{"session_not_found", "session_not_found", http.StatusNotFound},
		{"work_not_found", "work_not_found", http.StatusNotFound},
		{"revision_not_found", "revision_not_found", http.StatusNotFound},
		{"session_closed", "session_closed", http.StatusConflict},
		{"session_busy", "busy", http.StatusConflict},
		{"stale_revision", "stale_revision", http.StatusConflict},
		{"idempotency_conflict", "idempotency_conflict", http.StatusConflict},
		{"context_too_large", "context_too_large", http.StatusUnprocessableEntity},
		{"context_build_failed", "execution_failed", http.StatusInternalServerError},
		{"capacity_exceeded", "capacity_exceeded", http.StatusTooManyRequests},
		{"model_timeout", "model_timeout", http.StatusGatewayTimeout},
		{"model_failed", "model_failed", http.StatusBadGateway},
		{"outcome_unavailable", "outcome_unavailable", http.StatusInternalServerError},
		{"storage_failed", "storage_failed", http.StatusInternalServerError},
		{"cleanup_failed", "cleanup_failed", http.StatusInternalServerError},
		{"execution_failed", "execution_failed", http.StatusInternalServerError},
		{"invalid_input", "invalid_input", http.StatusBadRequest},
	}
	for _, tc := range cases {
		ce := &agent.CreatorError{Code: tc.code, Message: "test"}
		if got := fromCreatorError(ce); got.status != tc.status || got.code != tc.wantCode {
			t.Errorf("code %s: got %d/%s, want %d/%s", tc.code, got.status, got.code, tc.status, tc.wantCode)
		}
	}
	// An unknown code fails closed as execution_failed.
	if got := fromCreatorError(&agent.CreatorError{Code: "nope", Message: "test"}); got.status != http.StatusInternalServerError || got.code != player.CodeExecutionFailed {
		t.Errorf("unknown code: got %d/%s, want 500/execution_failed", got.status, got.code)
	}
	// A Run identity is carried in the error context.
	ce := &agent.CreatorError{Code: "model_failed", Message: "test", RunRef: domain.RunRef{SessionID: "sess", RunID: "run-1"}, RunStatus: "failed"}
	got := fromCreatorError(ce)
	if got.context == nil || got.context["runRef"] == nil || got.context["runStatus"] != "failed" {
		t.Errorf("run context = %v, want runRef and runStatus failed", got.context)
	}
}

// TestPlayerErrorMapping checks the player error mapping the
// review asked for: a storage failure keeps its code (not
// execution_failed), and a Run identity is carried in the error
// context as runRef so a committed over-budget reply is
// retrievable by that exact reference.
func TestPlayerErrorMapping(t *testing.T) {
	re := &player.RuntimeError{Code: work.CodeStorageFailed, Phase: work.PhaseOperation, Message: "dialect unavailable", RunID: "run-9", SessionID: "sess-9"}
	got := fromPlayerError(re)
	if got.status != http.StatusInternalServerError || got.code != work.CodeStorageFailed {
		t.Errorf("storage_failed: got %d/%s, want 500/storage_failed", got.status, got.code)
	}
	ref, ok := got.context["runRef"].(map[string]any)
	if !ok {
		t.Fatalf("runRef = %v, want a runRef map", got.context)
	}
	if ref["sessionId"] != "sess-9" || ref["runId"] != "run-9" {
		t.Errorf("runRef = %v, want {sessionId: sess-9, runId: run-9}", ref)
	}
	// A Run-less error carries no runRef.
	got = fromPlayerError(&player.RuntimeError{Code: player.CodeModelFailed, Phase: work.PhaseOperation, Message: "nope"})
	if got.context["runRef"] != nil {
		t.Errorf("runRef = %v, want none without a Run identity", got.context["runRef"])
	}
	// A capacity error with a Run keeps its Run identity (the
	// committed over-budget reply is retrievable by it).
	got = fromPlayerError(&player.RuntimeError{Code: player.CodeCapacityExceeded, Phase: work.PhaseOperation, Message: "record budget", RunID: "run-7", SessionID: "sess-7"})
	if got.status != http.StatusTooManyRequests || got.context["runRef"] == nil {
		t.Errorf("capacity with Run: got %d/%v, want 429 with runRef", got.status, got.context)
	}
}

// TestSessionRoutesValidation covers malformed session envelopes:
// unknown fields, wrong types and missing required fields are 400s.
func TestSessionRoutesValidation(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	w, rev := ts.mustCreateRichWork(t, "sv-1", "Validation")
	start := ts.mustCreatePlaySession(t, "sv-1-create", w, rev)
	cases := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"unknown field", http.MethodPost, "/api/play-sessions", `{"requestId":"x","workId":"` + w + `","revisionId":"` + rev + `","nope":1}`},
		{"missing requestId", http.MethodPost, "/api/play-sessions", `{"workId":"` + w + `","revisionId":"` + rev + `"}`},
		{"case variant", http.MethodPost, "/api/play-sessions", `{"RequestId":"x","workId":"` + w + `","revisionId":"` + rev + `"}`},
		{"action missing element", http.MethodPost, "/api/play-sessions/" + start.SessionID + "/actions", `{"requestId":"x","pageId":"chat","expectedStateSequence":0}`},
		{"message empty input", http.MethodPost, "/api/play-sessions/" + start.SessionID + "/messages", `{"requestId":"x","expectedStateSequence":0,"input":""}`},
		{"creator empty input", http.MethodPost, "/api/creator-sessions/nope/messages", `{"requestId":"x","baseRevisionId":"` + rev + `","input":""}`},
		{"creator unknown field", http.MethodPost, "/api/creator-sessions/nope/messages", `{"requestId":"x","baseRevisionId":"` + rev + `","input":"hi","workId":"` + w + `"}`},
		{"creator create missing requestId", http.MethodPost, "/api/works/" + w + "/creator-sessions", `{}`},
		{"creator create unknown field", http.MethodPost, "/api/works/" + w + "/creator-sessions", `{"requestId":"x","workId":"` + w + `"}`},
	}
	for _, tc := range cases {
		status, data, _ := ts.do(t, tc.method, tc.path, tc.body, nil)
		if status != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, body = %s", tc.name, status, data)
		}
	}
}

// TestSessionRoutesMethodNotAllowed covers wrong methods on session
// routes: they get the D7 envelope, not the mux's bare 405.
func TestSessionRoutesMethodNotAllowed(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	for _, tc := range []struct{ method, path string }{
		{http.MethodPut, "/api/play-sessions"},
		{http.MethodPost, "/api/play-sessions/nope"},
		{http.MethodPut, "/api/play-sessions/nope/actions"},
		{http.MethodGet, "/api/play-sessions/nope/messages"},
		{http.MethodPut, "/api/creator-sessions/nope"},
		{http.MethodGet, "/api/creator-sessions/nope/messages"},
	} {
		status, data, _ := ts.do(t, tc.method, tc.path, nil, nil)
		if status != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s: status = %d, body = %s", tc.method, tc.path, status, data)
		}
		if got := decodeError(t, data).Error.Code; got != CodeMethodNotAllowed {
			t.Fatalf("%s %s: code = %q, want method_not_allowed", tc.method, tc.path, got)
		}
	}
}

// TestStaticServing covers the single-service UI: the built files
// are served from the web directory, API paths never fall through
// to static files, and an absent directory disables the UI while
// the API keeps working.
func TestStaticServing(t *testing.T) {
	root := t.TempDir()
	webDir := filepath.Join(root, "web")
	if err := os.MkdirAll(filepath.Join(webDir, "assets"), 0o755); err != nil {
		t.Fatalf("mkdir assets: %v", err)
	}
	if err := os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<html>UI</html>"), 0o644); err != nil {
		t.Fatalf("write index: %v", err)
	}
	if err := os.WriteFile(filepath.Join(webDir, "assets", "app.js"), []byte("console.log(1)"), 0o644); err != nil {
		t.Fatalf("write app.js: %v", err)
	}
	// A file outside the web directory must never be served, even
	// though it sits next to it.
	if err := os.WriteFile(filepath.Join(root, "secret.txt"), []byte("SECRET"), 0o644); err != nil {
		t.Fatalf("write secret: %v", err)
	}
	ts := newSessionTestServer(t, sessionServerOptions{webDir: webDir})
	if !ts.server.WebEnabled() {
		t.Fatal("WebEnabled = false, want true")
	}
	status, data, headers := ts.do(t, http.MethodGet, "/", nil, nil)
	if status != http.StatusOK || string(data) != "<html>UI</html>" {
		t.Fatalf("GET /: status = %d, body = %s", status, data)
	}
	if ct := headers.Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Fatalf("GET / content type = %q, want text/html", ct)
	}
	status, data, headers = ts.do(t, http.MethodGet, "/assets/app.js", nil, nil)
	if status != http.StatusOK || string(data) != "console.log(1)" {
		t.Fatalf("GET /assets/app.js: status = %d, body = %s", status, data)
	}
	if ct := headers.Get("Content-Type"); ct != "text/javascript; charset=utf-8" {
		t.Fatalf("GET /assets/app.js content type = %q, want text/javascript", ct)
	}
	// HEAD serves headers only.
	status, data, _ = ts.do(t, http.MethodHead, "/", nil, nil)
	if status != http.StatusOK || len(data) != 0 {
		t.Fatalf("HEAD /: status = %d, body = %q", status, data)
	}
	// A missing file is a typed 404, not a bare one.
	status, data, _ = ts.do(t, http.MethodGet, "/missing.js", nil, nil)
	if status != http.StatusNotFound {
		t.Fatalf("GET /missing.js: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data).Error.Code; got != CodeNotFound {
		t.Fatalf("GET /missing.js code = %q, want not_found", got)
	}
	// A file outside the web directory is a typed 404, never its
	// content: the path is confined to the web directory.
	status, data, _ = ts.do(t, http.MethodGet, "/secret.txt", nil, nil)
	if status != http.StatusNotFound || strings.Contains(string(data), "SECRET") {
		t.Fatalf("GET /secret.txt: status = %d, body = %s", status, data)
	}
	// A traversal attempt is cleaned by the mux to /secret.txt and
	// is a typed 404 there, never the outside file.
	status, data, headers = ts.do(t, http.MethodGet, "/../secret.txt", nil, nil)
	if status != http.StatusTemporaryRedirect {
		t.Fatalf("GET /../secret.txt: status = %d, body = %s", status, data)
	}
	if loc := headers.Get("Location"); loc != "/secret.txt" {
		t.Fatalf("GET /../secret.txt location = %q, want /secret.txt", loc)
	}
	status, data, _ = ts.do(t, http.MethodGet, "/secret.txt", nil, nil)
	if status != http.StatusNotFound {
		t.Fatalf("GET /secret.txt after redirect: status = %d, body = %s", status, data)
	}
	// Unknown API paths never fall through to static files.
	status, data, _ = ts.do(t, http.MethodGet, "/api/unknown", nil, nil)
	if status != http.StatusNotFound {
		t.Fatalf("GET /api/unknown: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data).Error.Code; got != CodeNotFound {
		t.Fatalf("GET /api/unknown code = %q, want not_found", got)
	}
	// A write to the UI root is a 405, not a static write.
	status, _, _ = ts.do(t, http.MethodPost, "/", nil, nil)
	if status != http.StatusMethodNotAllowed {
		t.Fatalf("POST /: status = %d, want 405", status)
	}
}

// A symlink inside the web directory pointing outside it must not
// serve the outside file, and a symlink to an outside directory
// must not serve through it either. Normal serving still works
// through the same handler.
func TestStaticServingSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	webDir := filepath.Join(root, "web")
	if err := os.MkdirAll(webDir, 0o755); err != nil {
		t.Fatalf("mkdir web: %v", err)
	}
	if err := os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<html>UI</html>"), 0o644); err != nil {
		t.Fatalf("write index: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret.txt"), []byte("SECRET"), 0o644); err != nil {
		t.Fatalf("write secret: %v", err)
	}
	if err := os.Symlink(filepath.Join(root, "secret.txt"), filepath.Join(webDir, "escape.txt")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := os.Symlink(root, filepath.Join(webDir, "outside")); err != nil {
		t.Fatalf("symlink dir: %v", err)
	}
	ts := newSessionTestServer(t, sessionServerOptions{webDir: webDir})
	status, data, _ := ts.do(t, http.MethodGet, "/escape.txt", nil, nil)
	if status != http.StatusNotFound || strings.Contains(string(data), "SECRET") {
		t.Fatalf("GET /escape.txt: status = %d, body = %s, want a typed 404 without the outside content", status, data)
	}
	status, data, _ = ts.do(t, http.MethodGet, "/outside/secret.txt", nil, nil)
	if status != http.StatusNotFound || strings.Contains(string(data), "SECRET") {
		t.Fatalf("GET /outside/secret.txt: status = %d, body = %s, want a typed 404", status, data)
	}
	status, data, _ = ts.do(t, http.MethodGet, "/", nil, nil)
	if status != http.StatusOK || string(data) != "<html>UI</html>" {
		t.Fatalf("GET /: status = %d, body = %s", status, data)
	}
}

// A file over the 16 MiB static limit fails closed with 500
// storage_failed instead of being served, even when the size is
// only known at read time.
func TestStaticServingOversizeFile(t *testing.T) {
	root := t.TempDir()
	webDir := filepath.Join(root, "web")
	if err := os.MkdirAll(webDir, 0o755); err != nil {
		t.Fatalf("mkdir web: %v", err)
	}
	if err := os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<html>UI</html>"), 0o644); err != nil {
		t.Fatalf("write index: %v", err)
	}
	if err := os.WriteFile(filepath.Join(webDir, "big.bin"), make([]byte, maxStaticFileBytes+1), 0o644); err != nil {
		t.Fatalf("write big: %v", err)
	}
	ts := newSessionTestServer(t, sessionServerOptions{webDir: webDir})
	status, data, _ := ts.do(t, http.MethodGet, "/big.bin", nil, nil)
	if status != http.StatusInternalServerError {
		t.Fatalf("GET /big.bin: status = %d, body = %.100s, want 500", status, data)
	}
	if got := decodeError(t, data).Error.Code; got != work.CodeStorageFailed {
		t.Fatalf("GET /big.bin code = %q, want storage_failed", got)
	}
}

// TestStaticServingDisabled covers backend-only verification: with
// no web directory, the UI root is a typed 404 and the API still
// works.
func TestStaticServingDisabled(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	if ts.server.WebEnabled() {
		t.Fatal("WebEnabled = true, want false")
	}
	status, data, _ := ts.do(t, http.MethodGet, "/", nil, nil)
	if status != http.StatusNotFound {
		t.Fatalf("GET /: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data).Error.Code; got != CodeNotFound {
		t.Fatalf("GET / code = %q, want not_found", got)
	}
	w, rev := ts.mustCreateRichWork(t, "ss-off", "NoUI")
	start := ts.mustCreatePlaySession(t, "ss-off-create", w, rev)
	if start.SessionID == "" {
		t.Fatal("play session creation failed with the UI disabled")
	}
}

// TestSessionRoutesHostGuard covers the outer Host guard on a
// session route: a foreign Host is rejected with 403 before any
// handler runs.
func TestSessionRoutesHostGuard(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	// Rebuild the handler with an explicit allowlist by calling the
	// live server through a Host the allowlist rejects: the test
	// server has no allowlist, so build one directly.
	cat := ts.catalog
	svc := ts.svc
	srv := NewServerWithOptions(svc, cat, ts.store.DB(), []string{"127.0.0.1:1"}, ServerOptions{})
	req := httptest.NewRequest(http.MethodPost, "/api/play-sessions", strings.NewReader(`{"requestId":"x","workId":"w","revisionId":"r"}`))
	req.Host = "evil.example"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("foreign Host: status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var e errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || e.Error.Code != CodeForbidden {
		t.Fatalf("foreign Host envelope = %s, want forbidden", rec.Body.String())
	}
}

// A completed creator Run whose final proposal attempt failed is
// a D7 422 error with the known runRef/runStatus, not an HTTP 200
// outcome. (Review #41 finding 4 reproduction:
// summarizeCreatorOutcome returned 200 no_valid_candidate.)
func TestCreatorMessageNoValidCandidateIs422(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	w, rev := ts.mustCreateRichWork(t, "cs-nvc", "NoValid")
	sess := ts.mustCreateCreatorSession(t, w, "cs-nvc-create")
	status, data, _ := ts.do(t, http.MethodPost, "/api/creator-sessions/"+sess.SessionID+"/messages",
		map[string]any{"requestId": "cs-nvc-msg", "baseRevisionId": rev, "input": "creator propose bad then chat"}, nil)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("message: status = %d, body = %s", status, data)
	}
	env := decodeError(t, data)
	if env.Error.Code != "no_valid_candidate" {
		t.Fatalf("error code = %q, want no_valid_candidate", env.Error.Code)
	}
	ref, ok := env.Error.Context["runRef"].(map[string]any)
	if !ok || ref["runId"] == "" || ref["sessionId"] == "" {
		t.Fatalf("runRef = %v, want a known session/run identity", env.Error.Context["runRef"])
	}
	if env.Error.Context["runStatus"] != "completed" {
		t.Fatalf("runStatus = %v, want completed", env.Error.Context["runStatus"])
	}
}

// A creator context that grows past the derived-request bound
// reports 422 context_too_large through the real fake-provider
// HTTP path, not a mapper-only case.
func TestCreatorMessageContextTooLargeIs422(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	w, rev := ts.mustCreateRichWork(t, "cs-ctl", "TooLarge")
	sess := ts.mustCreateCreatorSession(t, w, "cs-ctl-create")
	big := strings.Repeat("a", 16*1024)
	for i := 0; i < 32; i++ {
		status, data, _ := ts.do(t, http.MethodPost, "/api/creator-sessions/"+sess.SessionID+"/messages",
			map[string]any{"requestId": fmt.Sprintf("cs-ctl-%d", i), "baseRevisionId": rev, "input": big}, nil)
		if status == http.StatusUnprocessableEntity {
			env := decodeError(t, data)
			if env.Error.Code != "context_too_large" {
				t.Fatalf("turn %d error code = %q, want context_too_large", i, env.Error.Code)
			}
			return
		}
		if status != http.StatusOK {
			t.Fatalf("turn %d: status = %d, body = %s", i, status, data)
		}
	}
	t.Fatal("no turn failed with context_too_large after 32 attempts")
}

// A committed over-budget reply is distinguished from a failed
// output cap: the error is capacity_exceeded WITH the Run
// reference, and the reply is retrievable from the feed by that
// exact reference.
func TestPlayerOverBudgetReplyCarriesRunRef(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	w, rev := ts.mustCreateRichWork(t, "ps-big", "Big")
	start := ts.mustCreatePlaySession(t, "ps-big-create", w, rev)
	status, data, _ := ts.do(t, http.MethodPost, "/api/play-sessions/"+start.SessionID+"/messages",
		map[string]any{"requestId": "ps-big-msg", "expectedStateSequence": 0, "input": "big please"}, nil)
	if status != http.StatusTooManyRequests {
		t.Fatalf("message: status = %d, body = %s", status, data)
	}
	env := decodeError(t, data)
	if env.Error.Code != player.CodeCapacityExceeded {
		t.Fatalf("error code = %q, want capacity_exceeded", env.Error.Code)
	}
	ref, ok := env.Error.Context["runRef"].(map[string]any)
	if !ok || ref["runId"] == "" || ref["sessionId"] == "" {
		t.Fatalf("runRef = %v, want the committed Run reference", env.Error.Context["runRef"])
	}
	runID, _ := ref["runId"].(string)
	status, data, _ = ts.do(t, http.MethodGet, "/api/play-sessions/"+start.SessionID+"/feed", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("feed: status = %d, body = %s", status, data)
	}
	var feed player.FeedPage
	decodeJSON(t, data, &feed)
	// The reply is chunked (300 KiB at 128 KiB per chunk): the
	// chunks for this Run reassemble to the committed reply.
	var rebuilt strings.Builder
	chunks := 0
	for _, e := range feed.Entries {
		if e.RunID == runID && e.Kind == "message" && e.Role == "assistant" {
			rebuilt.WriteString(e.Text)
			chunks++
		}
	}
	if rebuilt.Len() != 300*1024 {
		t.Fatalf("over-budget reply = %d bytes, want %d", rebuilt.Len(), 300*1024)
	}
	if chunks != 3 {
		t.Fatalf("chunks = %d, want 3 (300 KiB at 128 KiB per chunk)", chunks)
	}
}

// A session holding a near-cap reply keeps every read route
// bounded: the feed, the traces and the session inspection each
// return 200 with a body inside the 2 MiB HTTP cap.
func TestAggregateReadsStayBounded(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{debugTrace: true})
	w, rev := ts.mustCreateRichWork(t, "ps-agg", "Aggregate")
	start := ts.mustCreatePlaySession(t, "ps-agg-create", w, rev)
	status, data, _ := ts.do(t, http.MethodPost, "/api/play-sessions/"+start.SessionID+"/messages",
		map[string]any{"requestId": "ps-agg-msg", "expectedStateSequence": 0, "input": "big please"}, nil)
	if status != http.StatusTooManyRequests {
		t.Fatalf("message: status = %d, body = %s", status, data)
	}
	for _, route := range []string{
		"/api/play-sessions/" + start.SessionID + "/feed",
		"/api/play-sessions/" + start.SessionID + "/traces",
		"/api/play-sessions/" + start.SessionID,
	} {
		status, data, _ := ts.do(t, http.MethodGet, route, nil, nil)
		if status != http.StatusOK {
			t.Fatalf("GET %s: status = %d, body = %.200s", route, status, data)
		}
		if len(data) > MaxHTTPResponseBytes {
			t.Fatalf("GET %s: body = %d bytes, want at most the %d HTTP cap", route, len(data), MaxHTTPResponseBytes)
		}
	}
}

// A failed output cap is the same code but a different outcome:
// the Run failed, so no reply is committed for its Run.
func TestPlayerFailedOutputCapHasNoCommittedReply(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	w, rev := ts.mustCreateRichWork(t, "ps-huge", "Huge")
	start := ts.mustCreatePlaySession(t, "ps-huge-create", w, rev)
	status, data, _ := ts.do(t, http.MethodPost, "/api/play-sessions/"+start.SessionID+"/messages",
		map[string]any{"requestId": "ps-huge-msg", "expectedStateSequence": 0, "input": "huge response"}, nil)
	if status != http.StatusTooManyRequests {
		t.Fatalf("message: status = %d, body = %s", status, data)
	}
	env := decodeError(t, data)
	if env.Error.Code != player.CodeCapacityExceeded {
		t.Fatalf("error code = %q, want capacity_exceeded", env.Error.Code)
	}
	var runID string
	if ref, ok := env.Error.Context["runRef"].(map[string]any); ok {
		runID, _ = ref["runId"].(string)
	}
	status, data, _ = ts.do(t, http.MethodGet, "/api/play-sessions/"+start.SessionID+"/feed", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("feed: status = %d, body = %s", status, data)
	}
	var feed player.FeedPage
	decodeJSON(t, data, &feed)
	for _, e := range feed.Entries {
		if runID != "" && e.RunID == runID && e.Kind == "message" && e.Role == "assistant" {
			t.Fatalf("feed = %+v, want no committed reply for the failed Run %s", feed.Entries, runID)
		}
	}
}

// creatorWorkID distinguishes an actually missing revision from
// a storage failure and from a cancelled context: only the
// genuinely missing revision reports session_not_found.
// (Review #41 finding 4 reproduction: every revision lookup
// failure became session_not_found, including storage errors.)
func TestCreatorWorkIDDistinguishesLookupFailures(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	_, rev := ts.mustCreateRichWork(t, "cw-1", "Work")
	srv := ts.server
	ctx := context.Background()
	// A genuinely missing revision: session_not_found.
	if _, err := srv.creatorWorkID(ctx, "no-such-session", "no-such-revision"); !isCreatorCode(err, "session_not_found") {
		t.Fatalf("creatorWorkID(missing revision) = %v, want session_not_found", err)
	}
	// A cancelled context: the caller's cancellation, not a
	// missing session.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := srv.creatorWorkID(cancelled, "no-such-session", rev); !errors.Is(err, context.Canceled) {
		t.Fatalf("creatorWorkID(cancelled) = %v, want context.Canceled", err)
	}
	// A storage failure: close the store, then the lookup fails
	// in the database, not in the revision table.
	if err := ts.store.Close(); err != nil {
		t.Fatalf("store.Close: %v", err)
	}
	if _, err := srv.creatorWorkID(ctx, "no-such-session", rev); !isCreatorCode(err, "storage_failed") {
		t.Fatalf("creatorWorkID(closed store) = %v, want storage_failed", err)
	}
}

// expectedStateSequence is a required optimistic-concurrency field
// (D7 section 7): a play message or action without it must be
// rejected before any model call, not admitted at the initial
// state. An explicit zero is valid; a stale value is rejected.
func TestPlayExpectedStateSequenceRequired(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	w, rev := ts.mustCreateRichWork(t, "ps-seq", "Sequence")
	start := ts.mustCreatePlaySession(t, "ps-seq-create", w, rev)
	msgURL := "/api/play-sessions/" + start.SessionID + "/messages"
	actURL := "/api/play-sessions/" + start.SessionID + "/actions"

	// Messages: a missing, null or wrong-typed sequence is
	// rejected with no provider call.
	before := ts.provider.count()
	for _, body := range []string{
		`{"requestId":"ps-seq-m1","input":"hello"}`,
		`{"requestId":"ps-seq-m2","expectedStateSequence":null,"input":"hello"}`,
		`{"requestId":"ps-seq-m3","expectedStateSequence":"0","input":"hello"}`,
		`{"requestId":"ps-seq-m4","expectedStateSequence":0.5,"input":"hello"}`,
	} {
		status, data, _ := ts.do(t, http.MethodPost, msgURL, body, nil)
		if status != http.StatusBadRequest {
			t.Fatalf("message %s: status = %d, body = %s, want 400", body, status, data)
		}
	}
	if got := ts.provider.count(); got != before {
		t.Fatalf("provider calls = %d, want %d: rejected messages must not reach the model", got, before)
	}

	// Actions: the same three rejections, with no state change.
	for _, body := range []string{
		`{"requestId":"ps-seq-a1","pageId":"chat","elementId":"btn"}`,
		`{"requestId":"ps-seq-a2","pageId":"chat","elementId":"btn","expectedStateSequence":null}`,
		`{"requestId":"ps-seq-a3","pageId":"chat","elementId":"btn","expectedStateSequence":"0"}`,
	} {
		status, data, _ := ts.do(t, http.MethodPost, actURL, body, nil)
		if status != http.StatusBadRequest {
			t.Fatalf("action %s: status = %d, body = %s, want 400", body, status, data)
		}
	}

	// An explicit zero is valid: the action commits and advances
	// the sequence to 1.
	status, data, _ := ts.do(t, http.MethodPost, actURL,
		`{"requestId":"ps-seq-a4","pageId":"chat","elementId":"btn","expectedStateSequence":0}`, nil)
	if status != http.StatusOK {
		t.Fatalf("explicit zero action: status = %d, body = %s, want 200", status, data)
	}

	// A stale zero is now rejected for both routes, and the
	// current sequence is admitted.
	status, data, _ = ts.do(t, http.MethodPost, msgURL,
		`{"requestId":"ps-seq-m5","expectedStateSequence":0,"input":"hello"}`, nil)
	if status != http.StatusConflict {
		t.Fatalf("stale message: status = %d, body = %s, want 409", status, data)
	}
	status, data, _ = ts.do(t, http.MethodPost, msgURL,
		`{"requestId":"ps-seq-m6","expectedStateSequence":1,"input":"hello"}`, nil)
	if status != http.StatusOK {
		t.Fatalf("current message: status = %d, body = %s, want 200", status, data)
	}
	status, data, _ = ts.do(t, http.MethodPost, actURL,
		`{"requestId":"ps-seq-a5","pageId":"chat","elementId":"btn","expectedStateSequence":0}`, nil)
	if status != http.StatusConflict {
		t.Fatalf("stale action: status = %d, body = %s, want 409", status, data)
	}
	status, data, _ = ts.do(t, http.MethodPost, actURL,
		`{"requestId":"ps-seq-a6","pageId":"chat","elementId":"btn","expectedStateSequence":1}`, nil)
	if status != http.StatusOK {
		t.Fatalf("current action: status = %d, body = %s, want 200", status, data)
	}
}

// A creator answer whose final text is inside the 1 MiB Run
// output bound but encodes past the 2 MiB wire cap (400 KiB of
// "<" becomes ~2.4 MiB of JSON) must fail with a typed capacity
// error carrying the Run identity — not a storage_failed on every
// attempt with no way to retrieve the completed Run — and an
// exact retry must replay that error without a new model call.
func TestCreatorEscapeHeavyReplyIsCapacityExceeded(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	w, rev := ts.mustCreateRichWork(t, "cs-esc", "Escape")
	sess := ts.mustCreateCreatorSession(t, w, "cs-esc-1")
	before := ts.provider.count()
	status, data, _ := ts.do(t, http.MethodPost, "/api/creator-sessions/"+sess.SessionID+"/messages",
		map[string]any{"requestId": "cs-esc-msg", "baseRevisionId": rev, "input": "escape-heavy"}, nil)
	if status != http.StatusTooManyRequests {
		t.Fatalf("message: status = %d, body = %s, want 429", status, data)
	}
	env := decodeError(t, data)
	if env.Error.Code != player.CodeCapacityExceeded {
		t.Fatalf("error code = %q, want capacity_exceeded", env.Error.Code)
	}
	ref, ok := env.Error.Context["runRef"].(map[string]any)
	if !ok || ref["runId"] == "" || ref["sessionId"] == "" {
		t.Fatalf("runRef = %v, want the completed Run reference", env.Error.Context["runRef"])
	}
	if got := ts.provider.count(); got != before+1 {
		t.Fatalf("provider calls = %d, want %d: the Run ran exactly once", got, before+1)
	}
	// An exact retry replays the recorded capacity error: same
	// code, same Run, no new model call.
	status, data, _ = ts.do(t, http.MethodPost, "/api/creator-sessions/"+sess.SessionID+"/messages",
		map[string]any{"requestId": "cs-esc-msg", "baseRevisionId": rev, "input": "escape-heavy"}, nil)
	if status != http.StatusTooManyRequests {
		t.Fatalf("retry: status = %d, body = %s, want 429", status, data)
	}
	retry := decodeError(t, data)
	if retry.Error.Code != player.CodeCapacityExceeded {
		t.Fatalf("retry code = %q, want capacity_exceeded", retry.Error.Code)
	}
	if got := ts.provider.count(); got != before+1 {
		t.Fatalf("provider calls after retry = %d, want %d", got, before+1)
	}
}

// A saved proposal whose acknowledgement text cannot fit the wire
// cap stays returnable: the durable proposal and its reference are
// the outcome, and the acknowledgement is omitted rather than
// failing the first response.
func TestCreatorEscapeHeavyProposalAckKeepsProposal(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	w, rev := ts.mustCreateRichWork(t, "cs-esc-prop", "Escape Proposal")
	sess := ts.mustCreateCreatorSession(t, w, "cs-esc-prop-1")
	status, data, _ := ts.do(t, http.MethodPost, "/api/creator-sessions/"+sess.SessionID+"/messages",
		map[string]any{"requestId": "cs-esc-prop-msg", "baseRevisionId": rev, "input": "escape-heavy creator propose"}, nil)
	if status != http.StatusOK {
		t.Fatalf("message: status = %d, body = %s, want 200", status, data)
	}
	var out creatorMessageResponse
	decodeJSON(t, data, &out)
	if out.Outcome != string(agent.CreatorOutcomeProposalSaved) || out.ProposalID == "" {
		t.Fatalf("outcome = %+v, want proposal_saved with an ID", out)
	}
	if out.Reply != "" {
		t.Fatalf("reply = %d bytes, want the unreturnable acknowledgement omitted", len(out.Reply))
	}
	// The proposal itself is durable and readable.
	status, data, _ = ts.do(t, http.MethodGet, "/api/proposals/"+out.ProposalID, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("read proposal: status = %d, body = %s", status, data)
	}
	// An exact retry replays the saved proposal with no new model
	// call.
	before := ts.provider.count()
	status, data, _ = ts.do(t, http.MethodPost, "/api/creator-sessions/"+sess.SessionID+"/messages",
		map[string]any{"requestId": "cs-esc-prop-msg", "baseRevisionId": rev, "input": "escape-heavy creator propose"}, nil)
	if status != http.StatusOK {
		t.Fatalf("replay: status = %d, body = %s, want 200", status, data)
	}
	var replay creatorMessageResponse
	decodeJSON(t, data, &replay)
	if replay.ProposalID != out.ProposalID {
		t.Fatalf("replay proposal = %q, want %q", replay.ProposalID, out.ProposalID)
	}
	if got := ts.provider.count(); got != before {
		t.Fatalf("provider calls after replay = %d, want %d", got, before)
	}
}

func TestApplicationShellRoutes(t *testing.T) {
	webDir := t.TempDir()
	const shell = "<html>application shell</html>"
	if err := os.WriteFile(filepath.Join(webDir, "index.html"), []byte(shell), 0o644); err != nil {
		t.Fatal(err)
	}
	ts := newSessionTestServer(t, sessionServerOptions{webDir: webDir})
	for _, route := range []string{"/", "/studio", "/studio/new", "/studio/new/manual", "/studio/drafts/draft_1", "/studio/new/resume/draft_1", "/studio/works/work_A-1", "/assets", "/play/work_A-1", "/play/" + strings.Repeat("a", work.MaxIDLength)} {
		t.Run(route, func(t *testing.T) {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				status, body, headers := ts.do(t, method, route, nil, nil)
				want := shell
				if method == http.MethodHead {
					want = ""
				}
				if status != http.StatusOK || string(body) != want ||
					!strings.HasPrefix(headers.Get("Content-Type"), "text/html") {
					t.Fatalf("%s %s: status=%d, body=%q", method, route, status, body)
				}
			}
			status, _, headers := ts.do(t, http.MethodPost, route, nil, nil)
			if status != http.StatusMethodNotAllowed || headers.Get("Allow") != "GET, HEAD" {
				t.Fatalf("POST %s: status=%d, allow=%q", route, status, headers.Get("Allow"))
			}
		})
	}
	for _, route := range []string{
		"/studio/", "/studio/extra", "/%73tudio", "/studio/new/", "/studio/works/-bad",
		"/studio/works/a%2Fb", "/studio/works/a/b", "/studio/drafts/a%2Fb", "/studio/drafts/a/extra", "/studio/new/resume/", "/studio/new/resume/a%2Fb", "/studio/new/resume/a/b", "/%61ssets", "/assets/", "/play", "/play/", "/play//valid",
		"/play/-starts-with-hyphen", "/play/a.b", "/play/a/b", "/play/a%2Fb", "/play/%61",
		"/play/" + strings.Repeat("a", work.MaxIDLength+1), "/unrecognized", "/assets/missing.js",
		"/api/unknown", "/play/../studio",
	} {
		status, body, _ := ts.do(t, http.MethodGet, route, nil, nil)
		if status != http.StatusNotFound || decodeError(t, body).Error.Code != CodeNotFound {
			t.Fatalf("GET %s: status=%d, body=%q", route, status, body)
		}
	}
	disabled := newSessionTestServer(t, sessionServerOptions{})
	for _, route := range []string{"/", "/studio", "/studio/new", "/studio/works/work_1", "/assets", "/play/work_1"} {
		status, body, _ := disabled.do(t, http.MethodGet, route, nil, nil)
		if status != http.StatusNotFound || decodeError(t, body).Error.Code != CodeNotFound {
			t.Fatalf("disabled GET %s: status=%d, body=%q", route, status, body)
		}
	}
}
