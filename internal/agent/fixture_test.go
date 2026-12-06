package agent

// Fake OpenAI-compatible endpoint for deterministic integration
// tests. The fixture drives the real Axiom OpenAI adapter over a
// local HTTP server and answers from the request's messages, so the
// script follows the conversation instead of a fixed request order.
// No test in this package calls a live provider.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rynvaro/axiom"
	"github.com/rynvaro/axiom/domain"
)

// --- SSE builders ---

func sseChunk(delta, finish string) string {
	return "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"test-model\",\"choices\":[{\"index\":0,\"delta\":" + delta + ",\"finish_reason\":" + finish + "}],\"usage\":null}\n\n"
}

const sseDoneFrame = "data: [DONE]\n\n"

func sseTextAnswer(text string) string {
	return sseChunk(`{"content":`+strconv.Quote(text)+`}`, `"stop"`) + sseDoneFrame
}

func sseToolCallAnswer(callID, name, args string) string {
	argsJSON, _ := json.Marshal(args)
	delta := `{"tool_calls":[{"index":0,"id":"` + callID + `","type":"function","function":{"name":"` + name + `","arguments":` + string(argsJSON) + `}}]}`
	return sseChunk(delta, `"tool_calls"`) + sseDoneFrame
}

// --- Wire request inspection ---

// wireRequest is the subset of a Chat Completions request the fixture
// and the tests inspect: ordered messages with roles, text, tool
// calls and tool results.
type wireRequest struct {
	Model    string        `json:"model"`
	Messages []wireMessage `json:"messages"`
	Tools    []wireToolDef `json:"tools"`
}

type wireMessage struct {
	Role       string         `json:"role"`
	Content    string         `json:"content"`
	ToolCalls  []wireToolCall `json:"tool_calls"`
	ToolCallID string         `json:"tool_call_id"`
}

type wireToolCall struct {
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type wireToolDef struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

func (r wireRequest) lastUserText() string {
	for i := len(r.Messages) - 1; i >= 0; i-- {
		if r.Messages[i].Role == "user" {
			return r.Messages[i].Content
		}
	}
	return ""
}

func (r wireRequest) hasUserText(text string) bool {
	for _, m := range r.Messages {
		if m.Role == "user" && m.Content == text {
			return true
		}
	}
	return false
}

// hasToolResultSinceLastUser reports whether a tool result with the
// given content arrives after the last user message, that is, in the
// current turn. A result left in the history by an earlier turn does
// not count.
func (r wireRequest) hasToolResultSinceLastUser(text string) bool {
	lastUser := -1
	for i, m := range r.Messages {
		if m.Role == "user" {
			lastUser = i
		}
	}
	for i := lastUser + 1; i < len(r.Messages); i++ {
		if r.Messages[i].Role == "tool" && strings.Contains(r.Messages[i].Content, text) {
			return true
		}
	}
	return false
}

func (r wireRequest) hasToolMessage() bool {
	for _, m := range r.Messages {
		if m.Role == "tool" {
			return true
		}
	}
	return false
}

// --- Fixture server ---

// fixtureServer is a local HTTP SSE fixture driving the real Axiom
// adapter. Scripted behavior, keyed on the last user message:
//
//   - "hello" answers with a short text.
//   - "My favorite color is blue." is noted; "What is my favorite
//     color?" answers from the published history.
//   - "add 12 and 30" calls the calculator on the first invocation
//     and answers with the sum once the turn's tool result "42" is
//     in the request.
//   - "use echo" calls the echo tool, then answers once its result
//     is in the request.
//   - "public error" calls the failing tool; once the request carries
//     the tool result with the public message, the model corrects
//     itself by calling echo, then answers.
//   - "ordinary error" calls the failing_ordinary tool; once the
//     request carries any tool message, the model recovers with text.
//   - "loop forever" always calls echo, which never ends the Run on
//     its own: the Run step limit must stop it.
//   - "creator huge reply" streams a ~2 MiB text answer: the
//     ContextModel Run output bound (1 MiB) must fail the Run
//     with the typed capacity outcome instead of retaining it.
//   - "creator large reply" streams a ~900 KiB text answer that
//     completes: a successful Run retaining a near-cap reply,
//     for retained-representation measurement.
//   - "fail please" returns a malformed chunk (protocol error).
//   - "block please" holds the response open until the request
//     context ends, which proves cancellation releases the provider
//     request.
//
// With failStatus set, every request is answered with that HTTP
// status and a provider error body instead.
type fixtureServer struct {
	mu         sync.Mutex
	requests   int
	sent       [][]byte
	failStatus int
	server     *httptest.Server
}

func newFixtureServer(t *testing.T) *fixtureServer {
	t.Helper()
	f := &fixtureServer{}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fixtureServer) handle(w http.ResponseWriter, req *http.Request) {
	raw, _ := io.ReadAll(req.Body)
	f.mu.Lock()
	n := f.requests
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
	// "huge response" streams far more than the adapter's 16 MiB
	// per-invocation response budget: the Run must fail with
	// model_error instead of accepting an unbounded response.
	if isHugeResponse(raw) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		chunk := sseChunk(`{"content":"`+strings.Repeat("x", 1024)+`"}`, `null`)
		for written := 0; written <= (16<<20)+(1<<20); {
			n, err := w.Write([]byte(chunk))
			written += n
			if err != nil {
				return
			}
		}
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	if answerRequest(raw, n) == "BLOCK" {
		w.WriteHeader(http.StatusOK)
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		<-req.Context().Done()
		return
	}
	_, _ = w.Write([]byte(answerRequest(raw, n)))
}

func (f *fixtureServer) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

// body returns the recorded request body for the nth provider
// request, or nil when fewer requests were made.
func (f *fixtureServer) body(n int) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	if n < 0 || n >= len(f.sent) {
		return nil
	}
	return f.sent[n]
}

// lastWireRequest decodes the most recent recorded provider request.
func (f *fixtureServer) lastWireRequest(t *testing.T) wireRequest {
	t.Helper()
	n := f.count()
	if n == 0 {
		t.Fatal("no provider request was recorded")
	}
	var req wireRequest
	if err := json.Unmarshal(f.body(n-1), &req); err != nil {
		t.Fatalf("decode last wire request: %v", err)
	}
	return req
}

// isHugeResponse reports whether the recorded provider request asks
// for the over-budget response used by the 16 MiB regression test.
func isHugeResponse(raw []byte) bool {
	var req wireRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return false
	}
	return req.lastUserText() == "huge response"
}

// answerRequest renders the fixture's SSE answer for one Chat
// Completions request body. n is the zero-based request index;
// announced tool call IDs are derived from it, so repeated
// invocations never reuse an ID.
func answerRequest(raw []byte, n int) string {
	var req wireRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return "data: {not json\n\n" + sseDoneFrame
	}
	switch scriptKey(req.lastUserText()) {
	case "hello":
		return sseTextAnswer("Hello there.")
	case "My favorite color is blue.":
		return sseTextAnswer("Noted.")
	case "What is my favorite color?":
		if req.hasUserText("My favorite color is blue.") {
			return sseTextAnswer("Your favorite color is blue.")
		}
		return sseTextAnswer("I don't know.")
	case "add 12 and 30":
		if req.hasToolResultSinceLastUser("42") {
			return sseTextAnswer("12 + 30 = 42.")
		}
		return sseToolCallAnswer(fmt.Sprintf("call_calc_%d", n), "calculator", `{"a":12,"b":30}`)
	case "use echo":
		if req.hasToolResultSinceLastUser("echo:hello") {
			return sseTextAnswer("Echo done.")
		}
		return sseToolCallAnswer(fmt.Sprintf("call_echo_%d", n), "echo", `{"text":"hello"}`)
	case "public error":
		if req.hasToolResultSinceLastUser("echo:fixed") {
			return sseTextAnswer("Corrected.")
		}
		if req.hasToolResultSinceLastUser("Tool call failed: tool_error: failing needs text") {
			return sseToolCallAnswer(fmt.Sprintf("call_echo_%d", n), "echo", `{"text":"fixed"}`)
		}
		return sseToolCallAnswer(fmt.Sprintf("call_fail_%d", n), "failing", `{}`)
	case "ordinary error":
		if req.hasToolMessage() {
			return sseTextAnswer("Recovered.")
		}
		return sseToolCallAnswer(fmt.Sprintf("call_fail_ord_%d", n), "failing_ordinary", `{}`)
	case "loop forever":
		return sseToolCallAnswer(fmt.Sprintf("call_loop_%d", n), "echo", `{"text":"again"}`)
	case "fail please":
		return "data: {not json\n\n" + sseDoneFrame
	case "block please":
		return "BLOCK"
	case "creator list":
		if req.hasToolMessage() {
			return sseTextAnswer("Listed pages.")
		}
		return sseToolCallAnswer(fmt.Sprintf("call_list_%d", n), "list_resources", `{"kind":"page"}`)
	case "creator read":
		if req.hasToolMessage() {
			return sseTextAnswer("Read it.")
		}
		return sseToolCallAnswer(fmt.Sprintf("call_read_%d", n), "read_resource", `{"kind":"page","id":"chat"}`)
	case "creator propose":
		if req.hasToolResultSinceLastUser("candidateId") {
			return sseTextAnswer("Proposed.")
		}
		return sseToolCallAnswer(fmt.Sprintf("call_prop_%d", n), "propose_changes", `{"operations":[{"op":"set_title","title":"New Title"}]}`)
	case "creator propose invalid then fix":
		if req.hasToolResultSinceLastUser("candidateId") {
			return sseTextAnswer("Fixed.")
		}
		if req.hasToolResultSinceLastUser("proposal rejected") {
			return sseToolCallAnswer(fmt.Sprintf("call_prop_fix_%d", n), "propose_changes", `{"operations":[{"op":"set_title","title":"Fixed Title"}]}`)
		}
		return sseToolCallAnswer(fmt.Sprintf("call_prop_bad_%d", n), "propose_changes", `{"operations":[{"op":"upsert_element","pageId":"chat","element":{"id":"bad","kind":"button","label":"Bad","actionId":"missing-action"}}]}`)
	case "creator propose bad schema":
		if req.hasToolResultSinceLastUser("candidateId") {
			return sseTextAnswer("Schema fixed.")
		}
		if req.hasToolResultSinceLastUser("tool_rejected") {
			return sseToolCallAnswer(fmt.Sprintf("call_prop_fix_%d", n), "propose_changes", `{"operations":[{"op":"set_title","title":"Schema Fixed"}]}`)
		}
		return sseToolCallAnswer(fmt.Sprintf("call_prop_schema_%d", n), "propose_changes", `{}`)
	case "creator add character with missing id":
		if req.hasToolResultSinceLastUser("candidateId") {
			return sseTextAnswer("Proposed a new character.")
		}
		if req.hasToolResultSinceLastUser("operations[0].id (required field missing)") {
			return sseToolCallAnswer(fmt.Sprintf("call_character_fixed_%d", n), "propose_changes", `{"operations":[{"op":"upsert_character","id":"brook","character":{"name":"Brook","persona":"A bookseller."}}]}`)
		}
		return sseToolCallAnswer(fmt.Sprintf("call_character_missing_%d", n), "propose_changes", `{"operations":[{"op":"upsert_character","character":{"name":"Brook","persona":"A bookseller."}}]}`)
	case "creator add interaction with malformed action":
		if req.hasToolResultSinceLastUser("candidateId") {
			return sseTextAnswer("Proposed a button and action.")
		}
		if req.hasToolResultSinceLastUser("reason=unknown_field,field=action") {
			return sseToolCallAnswer(fmt.Sprintf("call_action_fixed_%d", n), "propose_changes", `{"operations":[{"op":"upsert_action","id":"greet","action":{"effects":[{"kind":"notify","text":"Hello!"}]}},{"op":"upsert_element","pageId":"chat","element":{"id":"greet-button","kind":"button","label":"Say hello","actionId":"greet"}}]}`)
		}
		return sseToolCallAnswer(fmt.Sprintf("call_action_invalid_%d", n), "propose_changes", `{"operations":[{"op":"upsert_action","id":"greet","action":{"secretExampleField":"private value","effects":[{"kind":"notify","text":"Hello!"}]}}]}`)
	case "creator add stateful interaction":
		if req.hasToolResultSinceLastUser("candidateId") {
			return sseTextAnswer("Proposed a button that records the greeting.")
		}
		return sseToolCallAnswer(fmt.Sprintf("call_stateful_%d", n), "propose_changes", `{"operations":[{"op":"upsert_variable","id":"greeted","variable":{"type":"boolean","default":false}},{"op":"upsert_action","id":"greet","action":{"when":{"all":[{"variable":"greeted","equals":false}]},"effects":[{"kind":"set","variable":"greeted","value":true},{"kind":"notify","text":"Hello!"}]}},{"op":"upsert_element","pageId":"chat","element":{"id":"greet-button","kind":"button","label":"Say hello","actionId":"greet"}}]}`)
	case "creator propose bad then chat":
		if req.hasToolResultSinceLastUser("proposal rejected") {
			return sseTextAnswer("That did not work.")
		}
		return sseToolCallAnswer(fmt.Sprintf("call_prop_bad_%d", n), "propose_changes", `{"operations":[{"op":"upsert_element","pageId":"chat","element":{"id":"bad","kind":"button","label":"Bad","actionId":"missing-action"}}]}`)
	case "creator propose then break":
		if req.hasToolResultSinceLastUser("candidateId") {
			return "data: {not json\n\n" + sseDoneFrame
		}
		return sseToolCallAnswer(fmt.Sprintf("call_prop_%d", n), "propose_changes", `{"operations":[{"op":"set_title","title":"Break Title"}]}`)
	case "creator huge reply":
		var b strings.Builder
		chunk := sseChunk(`{"content":"`+strings.Repeat("x", 1024)+`"}`, `null`)
		for written := 0; written < 2<<20; {
			b.WriteString(chunk)
			written += len(chunk)
		}
		return b.String() + sseDoneFrame
	case "creator large reply":
		// Just under the 1 MiB Run output bound: a successful Run
		// that retains a near-cap reply, for retained-
		// representation measurement. The final chunk carries
		// the "stop" finish reason the adapter requires before
		// the terminal marker.
		var b strings.Builder
		chunk := sseChunk(`{"content":"`+strings.Repeat("x", 1024)+`"}`, `null`)
		for written := 0; written < 900<<10; {
			b.WriteString(chunk)
			written += len(chunk)
		}
		b.WriteString(sseChunk(`{"content":""}`, `"stop"`))
		return b.String() + sseDoneFrame
	case "creator no proposal":
		return sseTextAnswer("Just chatting.")
	case "creator repeat ids":
		if req.hasToolResultSinceLastUser("cand-2") {
			return sseTextAnswer("Done.")
		}
		if req.hasToolResultSinceLastUser("candidateId") {
			return sseToolCallAnswer("call-repeat", "propose_changes", `{"operations":[{"op":"set_title","title":"Second"}]}`)
		}
		return sseToolCallAnswer("call-repeat", "propose_changes", `{"operations":[{"op":"set_title","title":"First"}]}`)
	case "creator block":
		return "BLOCK"
	default:
		return sseTextAnswer("Hi there.")
	}
}

// scriptKey is the fixture script selector: the first line of the last
// user message. Creator inputs carry an appended host-data block after
// a blank line, so the script key is the first line, not the whole
// text; character inputs are single-line, so their behavior is
// unchanged.
func scriptKey(text string) string {
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		return text[:i]
	}
	return text
}

// --- Representative tools ---

// calculatorDefinition is a representative supported tool schema:
// an object with typed properties, required fields and a description.
// It exercises the Axiom-supported JSON Schema subset without being
// a Loreframe operation schema (T08 owns the real creator schemas).
func calculatorDefinition() domain.ToolDefinition {
	return domain.ToolDefinition{
		Name:        "calculator",
		Description: "Adds two integers and returns the sum.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"a":{"type":"integer","description":"First addend."},"b":{"type":"integer","description":"Second addend."}},"required":["a","b"],"additionalProperties":false}`),
	}
}

func echoDefinition() domain.ToolDefinition {
	return domain.ToolDefinition{
		Name:        "echo",
		Description: "Echoes the given text with an echo: prefix.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string","enum":["hello","fixed","again"],"description":"Text to echo."}},"required":["text"],"additionalProperties":false}`),
	}
}

func failingDefinition() domain.ToolDefinition {
	return domain.ToolDefinition{
		Name:        "failing",
		Description: "Always fails with a safe public message.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
	}
}

func failingOrdinaryDefinition() domain.ToolDefinition {
	return domain.ToolDefinition{
		Name:        "failing_ordinary",
		Description: "Always fails with an ordinary internal error.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
	}
}

type calculatorExecutor struct{}

func (calculatorExecutor) Execute(ctx context.Context, call domain.ToolCall) (string, error) {
	var args struct {
		A int `json:"a"`
		B int `json:"b"`
	}
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
		return "", err
	}
	return strconv.Itoa(args.A + args.B), nil
}

type echoExecutor struct{}

func (echoExecutor) Execute(ctx context.Context, call domain.ToolCall) (string, error) {
	var args struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
		return "", err
	}
	return "echo:" + args.Text, nil
}

// --- Test helpers ---

const testTimeout = 10 * time.Second

func testRuntime(t *testing.T, fixture *fixtureServer, debugTrace bool) *Runtime {
	t.Helper()
	rt, err := NewRuntime(ProviderConfig{
		BaseURL:    fixture.server.URL,
		ModelRef:   "test-model",
		APIKey:     "test-key",
		DebugTrace: debugTrace,
	})
	if err != nil {
		t.Fatalf("NewRuntime() = %v, want nil", err)
	}
	return rt
}

func waitResult(t *testing.T, handle axiom.RunHandle) domain.RunResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	result, err := handle.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait() = %v, want nil", err)
	}
	return result
}
