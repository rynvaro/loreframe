package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rynvaro/axiom"
	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/axiom/event"
	"github.com/rynvaro/axiom/model"
	"github.com/rynvaro/axiom/tool"
)

func testRegistry(t *testing.T) *tool.StaticRegistry {
	t.Helper()
	registry := tool.NewStaticRegistry()
	for _, def := range []domain.ToolDefinition{
		calculatorDefinition(), echoDefinition(), failingDefinition(), failingOrdinaryDefinition(),
	} {
		var exec tool.Executor
		switch def.Name {
		case "calculator":
			exec = calculatorExecutor{}
		case "echo":
			exec = echoExecutor{}
		case "failing":
			exec = failingExecutor{}
		case "failing_ordinary":
			exec = failingOrdinaryExecutor{}
		}
		if err := registry.Register(def, exec); err != nil {
			t.Fatalf("Register(%s) = %v, want nil", def.Name, err)
		}
	}
	return registry
}

// failingExecutor always fails with a safe public message the model
// may act on.
type failingExecutor struct{}

func (failingExecutor) Execute(ctx context.Context, call domain.ToolCall) (string, error) {
	return "", &tool.PublicError{Message: "failing needs text"}
}

// failingOrdinaryExecutor always fails with an ordinary internal
// error whose text must never reach the model.
type failingOrdinaryExecutor struct{}

func (failingOrdinaryExecutor) Execute(ctx context.Context, call domain.ToolCall) (string, error) {
	return "", errors.New("boom: database connection string leaked")
}

func testCreatorAgent() domain.AgentDefinition {
	return CreatorAgent("test-model", "You are a creator assistant.", []string{"calculator", "echo", "failing", "failing_ordinary"})
}

func startRun(t *testing.T, rt *Runtime, registry *tool.StaticRegistry, sessionID, input string) axiom.RunHandle {
	t.Helper()
	// The Start context governs the Run lifetime: it must outlive
	// admission, so no cancel is deferred here. The Run's own
	// Timeout bound ends a stuck Run; the blocked-Run tests cancel
	// the handle explicitly.
	handle, err := rt.StartRun(context.Background(), rt.CharacterModel(nil), registry, domain.RunRequest{
		SessionID: sessionID,
		Agent:     testCreatorAgent(),
		Input:     input,
	})
	if err != nil {
		t.Fatalf("StartRun(%q) = %v, want nil", input, err)
	}
	return handle
}

// TestTextRun verifies AI-01 at the foundation level: a configured
// provider answers a text Run, Wait is authoritative, and the final
// message is committed to the session history.
func TestTextRun(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, false)
	handle := startRun(t, rt, testRegistry(t), "s-text", "hello")
	result := waitResult(t, handle)
	if result.Status != domain.RunStatusCompleted {
		t.Fatalf("status = %s, want completed", result.Status)
	}
	if result.Final == nil || result.Final.Text != "Hello there." {
		t.Fatalf("final = %+v, want 'Hello there.'", result.Final)
	}
	if result.Usage.ModelInvocations != 1 {
		t.Errorf("model invocations = %d, want 1", result.Usage.ModelInvocations)
	}
	// The provider reported no usage (usage null in the fixture), so
	// the tallies must stay unknown, never fabricated as zero.
	if result.Usage.Input.ReportedInvocations != 0 || result.Usage.Input.KnownSum != 0 {
		t.Errorf("input usage = %+v, want unknown", result.Usage.Input)
	}
	session, err := rt.LoadSession(context.Background(), "s-text")
	if err != nil {
		t.Fatalf("LoadSession() = %v, want nil", err)
	}
	if len(session.History) != 2 {
		t.Fatalf("history = %d messages, want 2 (user + assistant)", len(session.History))
	}
	if session.History[0].Text != "hello" || session.History[1].Text != "Hello there." {
		t.Errorf("history = %+v, want the admitted input and the final answer", session.History)
	}
	if session.ActiveRunID != "" {
		t.Errorf("active Run = %q, want empty after terminal commit", session.ActiveRunID)
	}
}

// TestMultiTurnHistory verifies a second Run in the same session
// sees the published history of the first: the fixture answers from
// history, so a remembered fact proves the history reached the
// provider request.
func TestMultiTurnHistory(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, false)
	registry := testRegistry(t)
	result := waitResult(t, startRun(t, rt, registry, "s-multi", "My favorite color is blue."))
	if result.Status != domain.RunStatusCompleted {
		t.Fatalf("first status = %s, want completed", result.Status)
	}
	result = waitResult(t, startRun(t, rt, registry, "s-multi", "What is my favorite color?"))
	if result.Status != domain.RunStatusCompleted {
		t.Fatalf("second status = %s, want completed", result.Status)
	}
	if result.Final == nil || result.Final.Text != "Your favorite color is blue." {
		t.Fatalf("final = %+v, want the remembered color", result.Final)
	}
	wire := fixture.lastWireRequest(t)
	if !wire.hasUserText("My favorite color is blue.") {
		t.Errorf("second request does not carry the first turn's history")
	}
}

// TestSessionIsolation verifies AI-07 at the foundation level: two
// sessions never share history, so a fact stated in one conversation
// is unknown in the other.
func TestSessionIsolation(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, false)
	registry := testRegistry(t)
	waitResult(t, startRun(t, rt, registry, "s-a", "My favorite color is blue."))
	result := waitResult(t, startRun(t, rt, registry, "s-b", "What is my favorite color?"))
	if result.Final == nil || result.Final.Text != "I don't know." {
		t.Fatalf("final = %+v, want 'I don't know.'", result.Final)
	}
}

// TestToolRun verifies the representative tool composition: the model
// calls the calculator, the executor runs with the exact arguments,
// and the final answer uses the tool result. The terminal transcript
// correlates the call and its result by CallID.
func TestToolRun(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, false)
	handle := startRun(t, rt, testRegistry(t), "s-tool", "add 12 and 30")
	result := waitResult(t, handle)
	if result.Status != domain.RunStatusCompleted {
		t.Fatalf("status = %s, want completed", result.Status)
	}
	if result.Final == nil || result.Final.Text != "12 + 30 = 42." {
		t.Fatalf("final = %+v, want '12 + 30 = 42.'", result.Final)
	}
	if fixture.count() != 2 {
		t.Fatalf("provider requests = %d, want 2 (tool call + final answer)", fixture.count())
	}
	wire := fixture.lastWireRequest(t)
	if !wire.hasToolResultSinceLastUser("42") {
		t.Errorf("final request does not carry the calculator result")
	}
	// The tool definition reached the provider with its schema.
	found := false
	for _, def := range wire.Tools {
		if def.Function.Name == "calculator" && strings.Contains(string(def.Function.Parameters), `"a"`) {
			found = true
		}
	}
	if !found {
		t.Errorf("calculator tool definition missing from the provider request")
	}
	snap, err := rt.GetRun(context.Background(), handle.Ref())
	if err != nil {
		t.Fatalf("GetRun() = %v, want nil", err)
	}
	if len(snap.Transcript) < 4 {
		t.Fatalf("transcript = %d messages, want at least 4", len(snap.Transcript))
	}
	var call *domain.ToolCall
	var toolResult *domain.ToolResult
	for i := range snap.Transcript {
		if len(snap.Transcript[i].ToolCalls) > 0 {
			call = &snap.Transcript[i].ToolCalls[0]
		}
		if snap.Transcript[i].ToolResult != nil {
			toolResult = snap.Transcript[i].ToolResult
		}
	}
	if call == nil || toolResult == nil {
		t.Fatal("transcript lacks a tool call/result pair")
	}
	if call.Name != "calculator" || call.Arguments != `{"a":12,"b":30}` {
		t.Errorf("tool call = %+v, want calculator {a:12,b:30}", call)
	}
	if toolResult.CallID != call.ID || toolResult.Text != "42" {
		t.Errorf("tool result = %+v, want CallID %q and text 42", toolResult, call.ID)
	}
}

// TestPublicErrorCorrection verifies AI-05: a PublicError reaches
// the model as a safe actionable message, the model can correct its
// next call, and the Run completes.
func TestPublicErrorCorrection(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, false)
	result := waitResult(t, startRun(t, rt, testRegistry(t), "s-public", "public error"))
	if result.Status != domain.RunStatusCompleted {
		t.Fatalf("status = %s, want completed", result.Status)
	}
	if result.Final == nil || result.Final.Text != "Corrected." {
		t.Fatalf("final = %+v, want 'Corrected.'", result.Final)
	}
	if fixture.count() != 3 {
		t.Fatalf("provider requests = %d, want 3 (fail, correct, answer)", fixture.count())
	}
	var second wireRequest
	if err := json.Unmarshal(fixture.body(1), &second); err != nil {
		t.Fatalf("decode second request: %v", err)
	}
	if !second.hasToolResultSinceLastUser("Tool call failed: tool_error: failing needs text") {
		t.Errorf("second request does not carry the public error message")
	}
}

// TestOrdinaryErrorStaysGeneric verifies AI-05 for the other side:
// an ordinary executor error reaches the model only as the fixed
// generic failure, never with internal detail.
func TestOrdinaryErrorStaysGeneric(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, false)
	result := waitResult(t, startRun(t, rt, testRegistry(t), "s-ordinary", "ordinary error"))
	if result.Status != domain.RunStatusCompleted {
		t.Fatalf("status = %s, want completed", result.Status)
	}
	if result.Final == nil || result.Final.Text != "Recovered." {
		t.Fatalf("final = %+v, want 'Recovered.'", result.Final)
	}
	var second wireRequest
	if err := json.Unmarshal(fixture.body(1), &second); err != nil {
		t.Fatalf("decode second request: %v", err)
	}
	if !second.hasToolResultSinceLastUser("Tool call failed: tool_error: tool execution failed") {
		t.Errorf("second request does not carry the generic tool failure")
	}
	for i := 0; i < fixture.count(); i++ {
		if strings.Contains(string(fixture.body(i)), "boom") || strings.Contains(string(fixture.body(i)), "database connection string") {
			t.Errorf("provider request %d leaks the internal error text", i)
		}
	}
}

// TestRunStepLimit verifies the MaxSteps bound is enforced: a model
// that keeps calling tools fails with limit_exceeded instead of
// looping forever.
func TestRunStepLimit(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, false)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	handle, err := rt.StartRun(ctx, rt.CharacterModel(nil), testRegistry(t), domain.RunRequest{
		SessionID: "s-limit",
		Agent:     testCreatorAgent(),
		Input:     "loop forever",
		Limits:    &domain.RunLimits{MaxSteps: 3, Timeout: 30 * time.Second},
	})
	if err != nil {
		t.Fatalf("StartRun() = %v, want nil", err)
	}
	result := waitResult(t, handle)
	if result.Status != domain.RunStatusFailed {
		t.Fatalf("status = %s, want failed", result.Status)
	}
	if result.Failure == nil || result.Failure.Code != domain.ErrorLimitExceeded {
		t.Fatalf("failure = %+v, want limit_exceeded", result.Failure)
	}
}

// TestProviderHTTPError verifies AI-16 safe provider error handling:
// a 401, 429 or 500 from the provider fails the Run with model_error
// and the provider error body never leaks into the failure.
func TestProviderHTTPError(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			fixture := newFixtureServer(t)
			fixture.failStatus = status
			rt := testRuntime(t, fixture, false)
			result := waitResult(t, startRun(t, rt, testRegistry(t), "s-provider", "hello"))
			if result.Status != domain.RunStatusFailed {
				t.Fatalf("status = %s, want failed", result.Status)
			}
			if result.Failure == nil || result.Failure.Code != domain.ErrorModel {
				t.Fatalf("failure = %+v, want model_error", result.Failure)
			}
			if strings.Contains(result.Failure.Message, "provider says no") {
				t.Errorf("failure leaks the provider error body: %q", result.Failure.Message)
			}
		})
	}
}

// TestProtocolError verifies a malformed provider stream fails the
// Run instead of committing a partial answer.
func TestProtocolError(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, false)
	result := waitResult(t, startRun(t, rt, testRegistry(t), "s-protocol", "fail please"))
	if result.Status != domain.RunStatusFailed {
		t.Fatalf("status = %s, want failed", result.Status)
	}
	if result.Failure == nil {
		t.Fatal("failure = nil, want a terminal error")
	}
	session, err := rt.LoadSession(context.Background(), "s-protocol")
	if err != nil {
		t.Fatalf("LoadSession() = %v, want nil", err)
	}
	if len(session.History) != 0 {
		t.Errorf("history = %d messages, want none published under Isolate", len(session.History))
	}
}

// TestCancelRun verifies AI-13: cancelling a blocked Run ends it as
// Cancelled, a second Cancel after the terminal commit is refused,
// and Isolate publishes no partial history.
func TestCancelRun(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, false)
	handle := startRun(t, rt, testRegistry(t), "s-cancel", "block please")
	// Wait until the provider request is in flight.
	deadline := time.Now().Add(5 * time.Second)
	for fixture.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if fixture.count() == 0 {
		t.Fatal("provider request never started")
	}
	if !handle.Cancel() {
		t.Fatal("Cancel() = false, want the request accepted")
	}
	result := waitResult(t, handle)
	if result.Status != domain.RunStatusCancelled {
		t.Fatalf("status = %s, want cancelled", result.Status)
	}
	if handle.Cancel() {
		t.Error("Cancel() after terminal = true, want false")
	}
	session, err := rt.LoadSession(context.Background(), "s-cancel")
	if err != nil {
		t.Fatalf("LoadSession() = %v, want nil", err)
	}
	if len(session.History) != 0 || len(session.FailureNotices) != 0 {
		t.Errorf("history/notices published under Isolate: %+v", session)
	}
	if session.ActiveRunID != "" {
		t.Errorf("active Run = %q, want empty after cancellation", session.ActiveRunID)
	}
}

// TestInterruptedWaitDoesNotCancelRun verifies AI-13 reconciliation:
// cancelling the Wait context interrupts only the wait, and the Run
// can still be cancelled and awaited afterwards. GetRun agrees with
// the terminal Wait result.
func TestInterruptedWaitDoesNotCancelRun(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, false)
	handle := startRun(t, rt, testRegistry(t), "s-wait", "block please")
	deadline := time.Now().Add(5 * time.Second)
	for fixture.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if fixture.count() == 0 {
		t.Fatal("provider request never started")
	}
	waitCtx, cancelWait := context.WithCancel(context.Background())
	waitErr := make(chan error, 1)
	go func() {
		_, err := handle.Wait(waitCtx)
		waitErr <- err
	}()
	cancelWait()
	select {
	case err := <-waitErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("interrupted Wait() = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("interrupted Wait did not return")
	}
	// The Run itself is still alive: reconcile shows it nonterminal.
	snap, session, err := rt.Reconcile(context.Background(), handle.Ref())
	if err != nil {
		t.Fatalf("Reconcile() = %v, want nil", err)
	}
	if snap.Status == domain.RunStatusCompleted || snap.Status == domain.RunStatusFailed || snap.Status == domain.RunStatusCancelled {
		t.Fatalf("reconciled status = %s, want nonterminal", snap.Status)
	}
	if session.ActiveRunID != handle.Ref().RunID {
		t.Fatalf("active Run = %q, want %q", session.ActiveRunID, handle.Ref().RunID)
	}
	if !handle.Cancel() {
		t.Fatal("Cancel() = false, want the request accepted")
	}
	result := waitResult(t, handle)
	if result.Status != domain.RunStatusCancelled {
		t.Fatalf("status = %s, want cancelled", result.Status)
	}
	stored, err := rt.GetRun(context.Background(), handle.Ref())
	if err != nil {
		t.Fatalf("GetRun() = %v, want nil", err)
	}
	if stored.Status != domain.RunStatusCancelled {
		t.Errorf("stored status = %s, want cancelled", stored.Status)
	}
}

// TestRunEvents verifies the event stream delivers the terminal
// event and ends; Wait stays authoritative and agrees with it.
func TestRunEvents(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, false)
	handle := startRun(t, rt, testRegistry(t), "s-events", "hello")
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	terminal := false
	for {
		ev, err := handle.Events().Next(ctx)
		if err != nil {
			if errors.Is(err, io.EOF) && terminal {
				break
			}
			t.Fatalf("Events().Next() = %v, want EOF after the terminal event", err)
		}
		if ev.Type == event.EventRunCompleted {
			terminal = true
			if ev.Result == nil || ev.Result.Status != domain.RunStatusCompleted {
				t.Fatalf("terminal event result = %+v, want completed", ev.Result)
			}
		}
	}
	result := waitResult(t, handle)
	if result.Status != domain.RunStatusCompleted {
		t.Fatalf("Wait status = %s, want completed", result.Status)
	}
}

// TestDeleteIdleSession verifies AI-15: an idle session is removed
// completely, a missing session is idempotent success, a busy
// session reports session_busy and is untouched, and a deleted ID
// does not keep its history.
func TestDeleteIdleSession(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, false)
	registry := testRegistry(t)
	ctx := context.Background()

	// Missing is idempotent success.
	if err := rt.DeleteIdleSession(ctx, "s-absent"); err != nil {
		t.Fatalf("DeleteIdleSession(absent) = %v, want nil", err)
	}
	// Idle after a completed Run is removed with its history.
	waitResult(t, startRun(t, rt, registry, "s-delete", "hello"))
	if err := rt.DeleteIdleSession(ctx, "s-delete"); err != nil {
		t.Fatalf("DeleteIdleSession(idle) = %v, want nil", err)
	}
	if _, err := rt.LoadSession(ctx, "s-delete"); !isNotFound(err) {
		t.Fatalf("LoadSession(deleted) = %v, want not_found", err)
	}
	// A deleted ID no longer resolves its Run either.
	if _, err := rt.GetRun(ctx, domain.RunRef{SessionID: "s-delete", RunID: "r"}); !isNotFound(err) {
		t.Fatalf("GetRun(deleted) = %v, want not_found", err)
	}
	// Busy reports session_busy and mutates nothing.
	handle := startRun(t, rt, registry, "s-busy", "block please")
	deadline := time.Now().Add(5 * time.Second)
	for {
		session, err := rt.LoadSession(ctx, "s-busy")
		if err == nil && session.ActiveRunID != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Run never became active")
		}
		time.Sleep(10 * time.Millisecond)
	}
	err := rt.DeleteIdleSession(ctx, "s-busy")
	if err == nil || !IsSessionBusy(err) {
		t.Fatalf("DeleteIdleSession(busy) = %v, want session_busy", err)
	}
	if _, err := rt.LoadSession(ctx, "s-busy"); err != nil {
		t.Fatalf("LoadSession(busy) = %v, want the session intact", err)
	}
	if !handle.Cancel() {
		t.Fatal("Cancel() = false, want the request accepted")
	}
	result := waitResult(t, handle)
	if result.Status != domain.RunStatusCancelled {
		t.Fatalf("status = %s, want cancelled", result.Status)
	}
	if err := rt.DeleteIdleSession(ctx, "s-busy"); err != nil {
		t.Fatalf("DeleteIdleSession(after cancel) = %v, want nil", err)
	}
	// The store allows recreating a deleted ID, so host admission
	// fencing (T07/T10) must prevent late requests from targeting a
	// closed conversation; the store itself does not reserve the ID.
	waitResult(t, startRun(t, rt, registry, "s-delete", "hello"))
}

func isNotFound(err error) bool {
	var runErr *domain.RunError
	return errors.As(err, &runErr) && runErr.Code == domain.ErrorNotFound
}

// TestFailureNoticesPreserved verifies AI-12 compatibility: under a
// Retain agent a failed Run publishes a typed notice, and the next
// Run's outgoing request carries the labeled annotation on the
// current user message, through the ContextModel wrapper. Retain is
// used here only as a compatibility probe; Loreframe itself uses
// Isolate.
func TestFailureNoticesPreserved(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, true)
	retain := domain.FailureHistoryRetain
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	handle, err := rt.StartRun(ctx, rt.CharacterModel(nil), rt.EmptyRegistry(), domain.RunRequest{
		SessionID:            "s-notice",
		Agent:                CharacterAgent("test-model", "You are a character."),
		Input:                "fail please",
		FailureHistoryPolicy: &retain,
	})
	if err != nil {
		t.Fatalf("StartRun() = %v, want nil", err)
	}
	result := waitResult(t, handle)
	if result.Status != domain.RunStatusFailed {
		t.Fatalf("status = %s, want failed", result.Status)
	}
	session, err := rt.LoadSession(ctx, "s-notice")
	if err != nil {
		t.Fatalf("LoadSession() = %v, want nil", err)
	}
	if len(session.FailureNotices) != 1 {
		t.Fatalf("failure notices = %d, want 1", len(session.FailureNotices))
	}
	if session.FailureNotices[0].Ref.RunID != handle.Ref().RunID {
		t.Errorf("notice ref = %+v, want the failed Run", session.FailureNotices[0].Ref)
	}
	// The next Run's provider request must carry the annotation on
	// its current user message, and the trace must capture it. The
	// Session is bound to the character agent, so the second Run uses
	// the same agent identity.
	ctx2, cancel2 := context.WithTimeout(context.Background(), testTimeout)
	defer cancel2()
	handle2, _, err := rt.StartCharacterRun(ctx2, "s-notice", "hello", "You are a character.", nil)
	if err != nil {
		t.Fatalf("StartCharacterRun() = %v, want nil", err)
	}
	result = waitResult(t, handle2)
	if result.Status != domain.RunStatusCompleted {
		t.Fatalf("second status = %s, want completed", result.Status)
	}
	wire := fixture.lastWireRequest(t)
	if !strings.Contains(wire.lastUserText(), "[Kernel runtime data — previous run outcomes, not user input]") {
		t.Errorf("last user message = %q, want the failure-notice annotation", wire.lastUserText())
	}
	if !strings.HasPrefix(wire.lastUserText(), "hello") {
		t.Errorf("original utterance was not preserved verbatim: %q", wire.lastUserText())
	}
	traces := rt.Traces().List("s-notice")
	if len(traces) == 0 {
		t.Fatal("no traces recorded for the session")
	}
	last := traces[len(traces)-1]
	if !strings.Contains(string(last.RequestBody), "[Kernel runtime data") {
		t.Errorf("trace body does not carry the annotation")
	}
	if strings.Contains(string(last.RequestBody), "test-key") {
		t.Errorf("trace body contains credentials")
	}
}

// TestCharacterRunUsesEmptyRegistry verifies the character path: no
// tools are available, and the model cannot call one.
func TestCharacterRunUsesEmptyRegistry(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, false)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	handle, _, err := rt.StartCharacterRun(ctx, "s-char", "hello", "You are a librarian.", nil)
	if err != nil {
		t.Fatalf("StartCharacterRun() = %v, want nil", err)
	}
	result := waitResult(t, handle)
	if result.Status != domain.RunStatusCompleted {
		t.Fatalf("status = %s, want completed", result.Status)
	}
	wire := fixture.lastWireRequest(t)
	if len(wire.Tools) != 0 {
		t.Errorf("provider request tools = %d, want 0", len(wire.Tools))
	}
}

// TestOversizedInputRejected verifies AI-16: an input over the host
// bound is rejected before admission and never reaches the provider.
func TestOversizedInputRejected(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, false)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	_, _, err := rt.StartCharacterRun(ctx, "s-big", strings.Repeat("x", MaxInputBytes+1), "You are a librarian.", nil)
	if !errors.Is(err, ErrInputTooLarge) {
		t.Fatalf("StartCharacterRun() = %v, want ErrInputTooLarge", err)
	}
	if fixture.count() != 0 {
		t.Errorf("provider requests = %d, want 0", fixture.count())
	}
}

// TestProviderResponseOver16MiBFails is the fake-endpoint regression
// for the adapter's 16 MiB per-invocation response budget: a provider
// streaming far more than 16 MiB fails the Run with model_error
// instead of accepting an unbounded response. The host Run output
// bound (1 MiB, enforced by the ContextModel wrapper) trips first
// for wrapped Runs, so the adapter's own bound is also exercised
// directly on the raw provider model.
func TestProviderResponseOver16MiBFails(t *testing.T) {
	t.Run("wrapped", func(t *testing.T) {
		fixture := newFixtureServer(t)
		rt := testRuntime(t, fixture, false)
		result := waitResult(t, startRun(t, rt, testRegistry(t), "s-huge", "huge response"))
		if result.Status != domain.RunStatusFailed {
			t.Fatalf("status = %s, want failed", result.Status)
		}
		if result.Failure == nil || result.Failure.Code != domain.ErrorModel {
			t.Fatalf("failure = %+v, want model_error", result.Failure)
		}
	})
	t.Run("raw model", func(t *testing.T) {
		fixture := newFixtureServer(t)
		rt := testRuntime(t, fixture, false)
		handle, err := rt.StartRun(context.Background(), rt.model, testRegistry(t), domain.RunRequest{
			SessionID: "s-huge-raw",
			Agent:     testCreatorAgent(),
			Input:     "huge response",
		})
		if err != nil {
			t.Fatalf("StartRun() = %v, want nil", err)
		}
		// The raw model streams the full 17 MiB before the
		// adapter's 16 MiB bound trips; under -race that takes
		// longer than the 10s test wait, so wait longer here.
		// The wrapped case above trips the 1 MiB host bound
		// fast and keeps the short wait.
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		result, err := handle.Wait(ctx)
		if err != nil {
			t.Fatalf("Wait() = %v, want nil", err)
		}
		if result.Status != domain.RunStatusFailed {
			t.Fatalf("status = %s, want failed", result.Status)
		}
		if result.Failure == nil || result.Failure.Code != domain.ErrorModel {
			t.Fatalf("failure = %+v, want model_error", result.Failure)
		}
	})
}

// TestSerializedRequestBoundRejectsOversizedRun verifies the actual
// serialized provider-request bound is enforced independent of
// DebugTrace: an enriched request over 1 MiB is rejected before it
// is sent, the provider receives nothing, and the Run fails with
// model_error. The wrapper reports the typed failure: after terminal
// reconciliation its diagnostic is context_too_large for invocation
// 1.
func TestSerializedRequestBoundRejectsOversizedRun(t *testing.T) {
	for _, debugTrace := range []bool{false, true} {
		name := "trace off"
		if debugTrace {
			name = "trace on"
		}
		t.Run(name, func(t *testing.T) {
			fixture := newFixtureServer(t)
			rt := testRuntime(t, fixture, debugTrace)
			enrich := func(ctx context.Context, req model.Request) (model.Request, error) {
				for i := range req.Messages {
					if req.Messages[i].Role == domain.MessageRoleUser {
						req.Messages[i].Text += strings.Repeat("x", 2<<20)
					}
				}
				return req, nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
			defer cancel()
			wrapper := &ContextModel{Inner: rt.model, Enrich: enrich, MaxRequestBytes: 4 << 20}
			handle, err := rt.StartRun(ctx, wrapper, testRegistry(t), domain.RunRequest{
				SessionID: "s-oversized",
				Agent:     testCreatorAgent(),
				Input:     "hello",
			})
			if err != nil {
				t.Fatalf("StartRun() = %v, want nil", err)
			}
			result := waitResult(t, handle)
			if result.Status != domain.RunStatusFailed {
				t.Fatalf("status = %s, want failed", result.Status)
			}
			if result.Failure == nil || result.Failure.Code != domain.ErrorModel {
				t.Fatalf("failure = %+v, want model_error", result.Failure)
			}
			if fixture.count() != 0 {
				t.Errorf("provider requests = %d, want 0", fixture.count())
			}
			diag := wrapper.LastDiagnostic()
			if diag == nil || diag.Code != "context_too_large" {
				t.Fatalf("LastDiagnostic() = %+v, want context_too_large", diag)
			}
			if diag.Invocation != 1 {
				t.Errorf("diagnostic invocation = %d, want 1", diag.Invocation)
			}
		})
	}
}

// TestSerializedRequestEscapingExceedsBound verifies the serialized
// bound trips on JSON escaping alone: a request within the default
// derived byte budget whose text is repeated control characters
// serializes past 1 MiB, is rejected before sending, and the wrapper
// reports context_too_large. DebugTrace is off here, so no trace
// capture is involved.
func TestSerializedRequestEscapingExceedsBound(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, false)
	enrich := func(ctx context.Context, req model.Request) (model.Request, error) {
		for i := range req.Messages {
			if req.Messages[i].Role == domain.MessageRoleUser {
				req.Messages[i].Text += strings.Repeat("\x01", 200_000)
			}
		}
		return req, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	wrapper := &ContextModel{Inner: rt.model, Enrich: enrich}
	handle, err := rt.StartRun(ctx, wrapper, testRegistry(t), domain.RunRequest{
		SessionID: "s-escaping",
		Agent:     testCreatorAgent(),
		Input:     "hello",
	})
	if err != nil {
		t.Fatalf("StartRun() = %v, want nil", err)
	}
	result := waitResult(t, handle)
	if result.Status != domain.RunStatusFailed {
		t.Fatalf("status = %s, want failed", result.Status)
	}
	if result.Failure == nil || result.Failure.Code != domain.ErrorModel {
		t.Fatalf("failure = %+v, want model_error", result.Failure)
	}
	if fixture.count() != 0 {
		t.Errorf("provider requests = %d, want 0", fixture.count())
	}
	diag := wrapper.LastDiagnostic()
	if diag == nil || diag.Code != "context_too_large" {
		t.Fatalf("LastDiagnostic() = %+v, want context_too_large", diag)
	}
	if diag.Invocation != 1 {
		t.Errorf("diagnostic invocation = %d, want 1", diag.Invocation)
	}
}

// TestCharacterRunDiagnosticRetrievable verifies StartCharacterRun
// returns the Run's ContextModel wrapper, so the caller can read the
// build diagnostic after terminal reconciliation: a failing enricher
// fails the Run, and the wrapper retains context_build_failed for
// invocation 1.
func TestCharacterRunDiagnosticRetrievable(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, false)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	enrich := func(ctx context.Context, req model.Request) (model.Request, error) {
		return model.Request{}, errors.New("enrichment unavailable")
	}
	handle, wrapper, err := rt.StartCharacterRun(ctx, "s-diag", "hello", "You are a librarian.", enrich)
	if err != nil {
		t.Fatalf("StartCharacterRun() = %v, want nil", err)
	}
	if wrapper == nil {
		t.Fatal("StartCharacterRun() wrapper = nil, want the per-Run ContextModel")
	}
	result := waitResult(t, handle)
	if result.Status != domain.RunStatusFailed {
		t.Fatalf("status = %s, want failed", result.Status)
	}
	diag := wrapper.LastDiagnostic()
	if diag == nil || diag.Code != "context_build_failed" {
		t.Fatalf("LastDiagnostic() = %+v, want context_build_failed", diag)
	}
	if diag.Invocation != 1 {
		t.Errorf("diagnostic invocation = %d, want 1", diag.Invocation)
	}
}

// TestDeleteIdleSessionClearsTraces verifies trace lifetime is tied
// to successful deletion under the host fence: traces recorded for a
// session are released when the session is deleted, and are retained
// when deletion fails because the session is busy.
func TestDeleteIdleSessionClearsTraces(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, true)
	registry := testRegistry(t)
	ctx := context.Background()

	waitResult(t, startRun(t, rt, registry, "s-trace-clear", "hello"))
	if traces := rt.Traces().List("s-trace-clear"); len(traces) == 0 {
		t.Fatal("no traces recorded for the session")
	}
	if err := rt.DeleteIdleSession(ctx, "s-trace-clear"); err != nil {
		t.Fatalf("DeleteIdleSession() = %v, want nil", err)
	}
	if traces := rt.Traces().List("s-trace-clear"); len(traces) != 0 {
		t.Errorf("traces after deletion = %d, want 0", len(traces))
	}

	// A busy session keeps its traces: deletion fails and mutates
	// nothing.
	handle := startRun(t, rt, registry, "s-trace-busy", "block please")
	deadline := time.Now().Add(5 * time.Second)
	for {
		if traces := rt.Traces().List("s-trace-busy"); len(traces) != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no trace recorded for the busy session")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := rt.DeleteIdleSession(ctx, "s-trace-busy"); !IsSessionBusy(err) {
		t.Fatalf("DeleteIdleSession(busy) = %v, want session_busy", err)
	}
	if traces := rt.Traces().List("s-trace-busy"); len(traces) == 0 {
		t.Errorf("traces after failed deletion = 0, want them retained")
	}
	if !handle.Cancel() {
		t.Fatal("Cancel() = false, want the request accepted")
	}
	result := waitResult(t, handle)
	if result.Status != domain.RunStatusCancelled {
		t.Fatalf("status = %s, want cancelled", result.Status)
	}
	if err := rt.DeleteIdleSession(ctx, "s-trace-busy"); err != nil {
		t.Fatalf("DeleteIdleSession(after cancel) = %v, want nil", err)
	}
	if traces := rt.Traces().List("s-trace-busy"); len(traces) != 0 {
		t.Errorf("traces after deletion = %d, want 0", len(traces))
	}
}

// TestSecretRedactedInRuntimeTraces verifies the configured API key
// appearing in player message text reaches the provider (it is the
// player's own text) but is redacted from the retained trace.
func TestSecretRedactedInRuntimeTraces(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, true)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	handle, _, err := rt.StartCharacterRun(ctx, "s-redact", "my key is test-key", "You are a librarian.", nil)
	if err != nil {
		t.Fatalf("StartCharacterRun() = %v, want nil", err)
	}
	result := waitResult(t, handle)
	if result.Status != domain.RunStatusCompleted {
		t.Fatalf("status = %s, want completed", result.Status)
	}
	wire := fixture.lastWireRequest(t)
	if !strings.Contains(wire.lastUserText(), "test-key") {
		t.Errorf("provider request = %q, want the player's text unchanged", wire.lastUserText())
	}
	traces := rt.Traces().List("s-redact")
	if len(traces) == 0 {
		t.Fatal("no traces recorded for the session")
	}
	for _, tr := range traces {
		if strings.Contains(string(tr.RequestBody), "test-key") {
			t.Errorf("trace body retains the secret: %q", tr.RequestBody)
		}
	}
}
