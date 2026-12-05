package agent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/axiom/model"
)

// fakeModel records the requests it receives and answers with a fixed
// text event stream. It is a model.Model for wrapper tests; provider
// behavior is covered by the fake-endpoint tests instead.
type fakeModel struct {
	requests []model.Request
	err      error
}

func (f *fakeModel) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.requests = append(f.requests, req)
	return &fakeStream{}, nil
}

type fakeStream struct{}

func (s *fakeStream) Next(ctx context.Context) (model.Event, error) {
	return model.Event{Kind: model.ModelEventCompleted, FinishReason: model.FinishReasonStop}, nil
}

func (s *fakeStream) Close() error { return nil }

func testRequest() model.Request {
	return model.Request{
		Ref:      domain.RunRef{SessionID: "s1", RunID: "r1"},
		ModelRef: "test-model",
		Messages: []domain.Message{
			{ID: "m-sys", RunID: "r1", Role: domain.MessageRoleSystem, Text: "Be helpful."},
			{ID: "m-user", RunID: "r1", Role: domain.MessageRoleUser, Text: "hello"},
		},
		Tools: []domain.ToolDefinition{calculatorDefinition()},
		FailureNotices: []domain.RunFailureNotice{
			{
				Ref:            domain.RunRef{SessionID: "s1", RunID: "r0"},
				AfterMessageID: "m-user",
				Status:         domain.RunStatusFailed,
				Failure:        &domain.RunError{Code: domain.ErrorModel, Message: "model_error"},
			},
		},
	}
}

// TestContextModelTransparent verifies the wrapper preserves the
// request when no enrichment is configured: messages, tool
// definitions and failure notices reach the inner model unchanged,
// and the original request is not mutated.
func TestContextModelTransparent(t *testing.T) {
	inner := &fakeModel{}
	wrapper := &ContextModel{Inner: inner}
	req := testRequest()
	original := testRequest()
	if _, err := wrapper.Stream(context.Background(), req); err != nil {
		t.Fatalf("Stream() = %v, want nil", err)
	}
	if len(inner.requests) != 1 {
		t.Fatalf("inner requests = %d, want 1", len(inner.requests))
	}
	got := inner.requests[0]
	if !reflect.DeepEqual(got.Messages, req.Messages) {
		t.Errorf("messages were changed by the wrapper")
	}
	if !reflect.DeepEqual(got.Tools, req.Tools) {
		t.Errorf("tools were changed by the wrapper")
	}
	if !reflect.DeepEqual(got.FailureNotices, req.FailureNotices) {
		t.Errorf("failure notices were changed by the wrapper")
	}
	if got.Ref != req.Ref || got.ModelRef != req.ModelRef {
		t.Errorf("ref/model were changed by the wrapper")
	}
	if !reflect.DeepEqual(req.Messages, original.Messages) {
		t.Errorf("original request messages were mutated")
	}
	if wrapper.LastDiagnostic() != nil {
		t.Errorf("LastDiagnostic() = %v, want nil", wrapper.LastDiagnostic())
	}
}

// TestContextModelEnrichment verifies the enrichment mechanics the
// dialogue layer builds on: the enricher receives an owned copy, the
// derived request appends a labeled block to the current-Run user
// message, and every other field (including tool groups and failure
// notices) is preserved.
func TestContextModelEnrichment(t *testing.T) {
	inner := &fakeModel{}
	enrich := func(ctx context.Context, req model.Request) (model.Request, error) {
		for i := range req.Messages {
			if req.Messages[i].Role == domain.MessageRoleUser && req.Messages[i].RunID == req.Ref.RunID {
				req.Messages[i].Text += "\n[context] {\"persona\":\"librarian\"}"
				break
			}
		}
		return req, nil
	}
	wrapper := &ContextModel{Inner: inner, Enrich: enrich}
	req := testRequest()
	if _, err := wrapper.Stream(context.Background(), req); err != nil {
		t.Fatalf("Stream() = %v, want nil", err)
	}
	got := inner.requests[0]
	if !strings.HasSuffix(got.Messages[1].Text, "\n[context] {\"persona\":\"librarian\"}") {
		t.Errorf("user message = %q, want the context block appended", got.Messages[1].Text)
	}
	if !strings.HasPrefix(got.Messages[1].Text, "hello") {
		t.Errorf("original utterance was not preserved verbatim: %q", got.Messages[1].Text)
	}
	if got.Messages[0].Text != "Be helpful." {
		t.Errorf("system message = %q, want it unchanged", got.Messages[0].Text)
	}
	if !reflect.DeepEqual(got.Tools, req.Tools) {
		t.Errorf("tools were changed by enrichment")
	}
	if !reflect.DeepEqual(got.FailureNotices, req.FailureNotices) {
		t.Errorf("failure notices were changed by enrichment")
	}
	// The original request must be untouched: the enricher worked on
	// a copy.
	if req.Messages[1].Text != "hello" {
		t.Errorf("original request was mutated: %q", req.Messages[1].Text)
	}
}

// TestContextModelBuildError verifies a failed build is reported and
// retained as a typed diagnostic, and that the inner model is never
// called. The diagnostic the Stream error carries is an owned copy
// of the caller's value: mutating it must not change the stored one,
// and the stored code and message are the allowlisted ones.
func TestContextModelBuildError(t *testing.T) {
	inner := &fakeModel{}
	diag := &BuildDiagnostic{Code: "context_too_large", Message: "derived request exceeds the bound"}
	wrapper := &ContextModel{Inner: inner, Enrich: func(ctx context.Context, req model.Request) (model.Request, error) {
		return model.Request{}, diag
	}}
	_, err := wrapper.Stream(context.Background(), testRequest())
	var got *BuildDiagnostic
	if !errors.As(err, &got) || got.Code != "context_too_large" {
		t.Fatalf("Stream() = %v, want a context_too_large diagnostic", err)
	}
	if len(inner.requests) != 0 {
		t.Errorf("inner requests = %d, want 0", len(inner.requests))
	}
	stored := wrapper.LastDiagnostic()
	if stored == nil || stored.Code != "context_too_large" {
		t.Fatalf("LastDiagnostic() = %+v, want context_too_large", stored)
	}
	if got.Invocation != 1 || stored.Invocation != 1 {
		t.Errorf("diagnostic invocation = %d/%d, want 1/1", got.Invocation, stored.Invocation)
	}
	if stored == diag || stored == got {
		t.Errorf("LastDiagnostic() aliases the caller's or returned diagnostic; want an owned copy")
	}
	if got.Message != "derived request exceeds 262144 bytes" {
		t.Errorf("diagnostic message = %q, want the fixed bound message", got.Message)
	}
	// Mutating the returned diagnostic must not change the stored one.
	got.Code = "tampered"
	if wrapper.LastDiagnostic().Code != "context_too_large" {
		t.Errorf("stored diagnostic changed after mutating the returned one")
	}
}

// TestContextModelGenericBuildError verifies a non-diagnostic build
// failure is retained as a generic diagnostic without leaking the
// raw error text.
func TestContextModelGenericBuildError(t *testing.T) {
	inner := &fakeModel{}
	wrapper := &ContextModel{Inner: inner, Enrich: func(ctx context.Context, req model.Request) (model.Request, error) {
		return model.Request{}, errors.New("secret internal detail")
	}}
	_, err := wrapper.Stream(context.Background(), testRequest())
	if err == nil {
		t.Fatal("Stream() = nil, want an error")
	}
	if strings.Contains(err.Error(), "secret internal detail") {
		t.Errorf("build error leaked raw detail: %v", err)
	}
	got := wrapper.LastDiagnostic()
	if got == nil || got.Code != "context_build_failed" {
		t.Fatalf("LastDiagnostic() = %+v, want context_build_failed", got)
	}
	if strings.Contains(got.Message, "secret") {
		t.Errorf("diagnostic leaked raw detail: %+v", got)
	}
}

// TestContextModelRequestBound verifies the derived-request byte
// bound is enforced before any provider request is made, with a
// context_too_large diagnostic retained.
func TestContextModelRequestBound(t *testing.T) {
	inner := &fakeModel{}
	wrapper := &ContextModel{Inner: inner, MaxRequestBytes: 10}
	_, err := wrapper.Stream(context.Background(), testRequest())
	if err == nil {
		t.Fatal("Stream() = nil, want a bound error")
	}
	var diag *BuildDiagnostic
	if !errors.As(err, &diag) || diag.Code != "context_too_large" {
		t.Fatalf("Stream() = %v, want context_too_large", err)
	}
	if len(inner.requests) != 0 {
		t.Errorf("inner requests = %d, want 0", len(inner.requests))
	}
	if got := wrapper.LastDiagnostic(); got == nil || got.Code != "context_too_large" {
		t.Fatalf("LastDiagnostic() = %+v, want context_too_large", got)
	}
}

// TestContextModelRequiresInnerModel verifies construction failure is
// explicit instead of a nil-pointer panic at the first call.
func TestContextModelRequiresInnerModel(t *testing.T) {
	wrapper := &ContextModel{}
	if _, err := wrapper.Stream(context.Background(), testRequest()); err == nil {
		t.Error("Stream() = nil, want an error")
	}
}

// TestBuildDiagnosticJSON is a smoke check that the diagnostic is a
// small typed value suitable for invocation-local outcome state.
func TestBuildDiagnosticJSON(t *testing.T) {
	diag := &BuildDiagnostic{Code: "context_too_large", Message: "derived request exceeds 10 bytes"}
	raw, err := json.Marshal(diag)
	if err != nil {
		t.Fatalf("Marshal() = %v", err)
	}
	var back BuildDiagnostic
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("Unmarshal() = %v", err)
	}
	if back != *diag {
		t.Errorf("round trip = %+v, want %+v", back, *diag)
	}
}

// TestCopyRequestDeepCopiesNested verifies the copy rule: mutating
// the copy's tool-result text, nested failure, failure-notice
// failure or tool schema bytes never affects the original request,
// and mutating the original never affects the copy. Nil slices stay
// nil and empty slices stay empty.
func TestCopyRequestDeepCopiesNested(t *testing.T) {
	req := model.Request{
		Ref:      domain.RunRef{SessionID: "s1", RunID: "r1"},
		ModelRef: "test-model",
		Messages: []domain.Message{
			{
				ID: "m-tool", RunID: "r1", Role: domain.MessageRoleTool,
				ToolResult: &domain.ToolResult{
					ModelStepID: "step-1", CallID: "call-1", Text: "original result",
					Failure: &domain.RunError{Code: domain.ErrorTool, Message: "original failure"},
				},
			},
			{ID: "m-assist", RunID: "r1", Role: domain.MessageRoleAssistant, ToolCalls: []domain.ToolCall{{ID: "c1", Name: "echo", Arguments: `{"text":"hi"}`}}},
		},
		Tools: []domain.ToolDefinition{{Name: "echo", Description: "Echo.", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		FailureNotices: []domain.RunFailureNotice{
			{Ref: domain.RunRef{SessionID: "s1", RunID: "r0"}, AfterMessageID: "m-user", Status: domain.RunStatusFailed, Failure: &domain.RunError{Code: domain.ErrorModel, Message: "original notice"}},
		},
	}
	copied := copyRequest(req)

	// Mutate the copy: nothing may leak back into the original.
	copied.Messages[0].ToolResult.Text = "mutated result"
	copied.Messages[0].ToolResult.Failure.Message = "mutated failure"
	copied.Messages[1].ToolCalls[0].Arguments = `{"text":"mutated"}`
	copied.Tools[0].InputSchema[0] = 'X'
	copied.FailureNotices[0].Failure.Message = "mutated notice"
	if req.Messages[0].ToolResult.Text != "original result" {
		t.Errorf("original tool result text mutated: %q", req.Messages[0].ToolResult.Text)
	}
	if req.Messages[0].ToolResult.Failure.Message != "original failure" {
		t.Errorf("original nested failure mutated: %q", req.Messages[0].ToolResult.Failure.Message)
	}
	if req.Messages[1].ToolCalls[0].Arguments != `{"text":"hi"}` {
		t.Errorf("original tool call arguments mutated: %q", req.Messages[1].ToolCalls[0].Arguments)
	}
	if string(req.Tools[0].InputSchema) != `{"type":"object"}` {
		t.Errorf("original schema mutated: %q", req.Tools[0].InputSchema)
	}
	if req.FailureNotices[0].Failure.Message != "original notice" {
		t.Errorf("original notice failure mutated: %q", req.FailureNotices[0].Failure.Message)
	}

	// Mutate the original: nothing may leak into the copy.
	req.Messages[0].ToolResult.Text = "changed again"
	req.FailureNotices[0].Failure.Message = "changed again"
	if copied.Messages[0].ToolResult.Text != "mutated result" {
		t.Errorf("copy tool result text changed: %q", copied.Messages[0].ToolResult.Text)
	}
	if copied.FailureNotices[0].Failure.Message != "mutated notice" {
		t.Errorf("copy notice failure changed: %q", copied.FailureNotices[0].Failure.Message)
	}

	// Nil versus empty is preserved.
	empty := copyRequest(model.Request{Messages: []domain.Message{}, Tools: []domain.ToolDefinition{}, FailureNotices: []domain.RunFailureNotice{}})
	if empty.Messages == nil || empty.Tools == nil || empty.FailureNotices == nil {
		t.Errorf("empty slices became nil in the copy")
	}
	nilReq := copyRequest(model.Request{})
	if nilReq.Messages != nil || nilReq.Tools != nil || nilReq.FailureNotices != nil {
		t.Errorf("nil slices became non-nil in the copy")
	}
}

// TestRequestBytesCountsEverything verifies the derived-request byte
// bound counts tool-call arguments, tool-result text and failures,
// and tool descriptions — not only message text and schemas. The
// request below carries almost no message text or schema bytes, so
// the old counting would admit it; the full counting rejects it.
func TestRequestBytesCountsEverything(t *testing.T) {
	inner := &fakeModel{}
	wrapper := &ContextModel{Inner: inner, MaxRequestBytes: 100}
	req := model.Request{
		Ref:      domain.RunRef{SessionID: "s1", RunID: "r1"},
		ModelRef: "m",
		Messages: []domain.Message{
			{ID: "m1", RunID: "r1", Role: domain.MessageRoleAssistant, ToolCalls: []domain.ToolCall{{ID: "c1", Name: "echo", Arguments: strings.Repeat("a", 300)}}},
			{ID: "m2", RunID: "r1", Role: domain.MessageRoleTool, ToolResult: &domain.ToolResult{CallID: "c1", Text: strings.Repeat("b", 300)}},
		},
		Tools: []domain.ToolDefinition{{Name: "echo", Description: strings.Repeat("d", 300), InputSchema: json.RawMessage(`{}`)}},
	}
	if got := requestBytes(req); got <= 100 {
		t.Fatalf("requestBytes() = %d, want over 100", got)
	}
	_, err := wrapper.Stream(context.Background(), req)
	var diag *BuildDiagnostic
	if !errors.As(err, &diag) || diag.Code != "context_too_large" {
		t.Fatalf("Stream() = %v, want context_too_large", err)
	}
	if len(inner.requests) != 0 {
		t.Errorf("inner requests = %d, want 0", len(inner.requests))
	}
}

// TestContextModelCountBounds verifies the per-invocation count
// bounds on retained history and tool/result accumulation: too many
// messages, tool calls, tool results or failure notices are rejected
// with context_too_large before any provider request is made, even
// when the byte bound still passes.
func TestContextModelCountBounds(t *testing.T) {
	inner := &fakeModel{}
	wrapper := &ContextModel{Inner: inner}
	messages := make([]domain.Message, MaxMessagesPerRequest+1)
	for i := range messages {
		messages[i] = domain.Message{ID: "m", RunID: "r1", Role: domain.MessageRoleUser, Text: "x"}
	}
	_, err := wrapper.Stream(context.Background(), model.Request{Ref: domain.RunRef{SessionID: "s1", RunID: "r1"}, ModelRef: "m", Messages: messages})
	var diag *BuildDiagnostic
	if !errors.As(err, &diag) || diag.Code != "context_too_large" {
		t.Fatalf("messages Stream() = %v, want context_too_large", err)
	}
	if !strings.Contains(diag.Message, "messages") {
		t.Errorf("diagnostic message = %q, want it to name the message bound", diag.Message)
	}

	calls := make([]domain.ToolCall, MaxToolCallsPerRequest+1)
	for i := range calls {
		calls[i] = domain.ToolCall{ID: "c", Name: "echo", Arguments: "{}"}
	}
	_, err = wrapper.Stream(context.Background(), model.Request{Ref: domain.RunRef{SessionID: "s1", RunID: "r1"}, ModelRef: "m", Messages: []domain.Message{{ID: "m", RunID: "r1", Role: domain.MessageRoleAssistant, ToolCalls: calls}}})
	if !errors.As(err, &diag) || diag.Code != "context_too_large" {
		t.Fatalf("tool calls Stream() = %v, want context_too_large", err)
	}
	if !strings.Contains(diag.Message, "tool calls") {
		t.Errorf("diagnostic message = %q, want it to name the tool-call bound", diag.Message)
	}

	results := make([]domain.Message, MaxToolResultsPerRequest+1)
	for i := range results {
		results[i] = domain.Message{ID: "m", RunID: "r1", Role: domain.MessageRoleTool, ToolResult: &domain.ToolResult{CallID: "c", Text: "x"}}
	}
	_, err = wrapper.Stream(context.Background(), model.Request{Ref: domain.RunRef{SessionID: "s1", RunID: "r1"}, ModelRef: "m", Messages: results})
	if !errors.As(err, &diag) || diag.Code != "context_too_large" {
		t.Fatalf("tool results Stream() = %v, want context_too_large", err)
	}

	notices := make([]domain.RunFailureNotice, MaxFailureNoticesPerRequest+1)
	for i := range notices {
		notices[i] = domain.RunFailureNotice{Ref: domain.RunRef{SessionID: "s1", RunID: "r0"}, Status: domain.RunStatusFailed}
	}
	_, err = wrapper.Stream(context.Background(), model.Request{Ref: domain.RunRef{SessionID: "s1", RunID: "r1"}, ModelRef: "m", Messages: []domain.Message{{ID: "m", RunID: "r1", Role: domain.MessageRoleUser, Text: "x"}}, FailureNotices: notices})
	if !errors.As(err, &diag) || diag.Code != "context_too_large" {
		t.Fatalf("notices Stream() = %v, want context_too_large", err)
	}
	if len(inner.requests) != 0 {
		t.Errorf("inner requests = %d, want 0", len(inner.requests))
	}
}

// TestContextModelDiagnosticReset verifies a stale diagnostic does
// not survive a later success: after a failed build, the next
// invocation's successful build clears it, and LastDiagnostic is nil.
func TestContextModelDiagnosticReset(t *testing.T) {
	inner := &fakeModel{}
	fail := true
	wrapper := &ContextModel{Inner: inner, Enrich: func(ctx context.Context, req model.Request) (model.Request, error) {
		if fail {
			return model.Request{}, errors.New("first build fails")
		}
		return req, nil
	}}
	if _, err := wrapper.Stream(context.Background(), testRequest()); err == nil {
		t.Fatal("first Stream() = nil, want a build error")
	}
	if got := wrapper.LastDiagnostic(); got == nil || got.Code != "context_build_failed" || got.Invocation != 1 {
		t.Fatalf("LastDiagnostic() = %+v, want context_build_failed for invocation 1", got)
	}
	fail = false
	if _, err := wrapper.Stream(context.Background(), testRequest()); err != nil {
		t.Fatalf("second Stream() = %v, want nil", err)
	}
	if got := wrapper.LastDiagnostic(); got != nil {
		t.Errorf("LastDiagnostic() = %+v, want nil after a successful build", got)
	}
}

// TestContextModelDiagnosticAllowlist verifies a caller-supplied
// diagnostic keeps only its allowlisted code: an unknown code and
// its crafted message collapse to the fixed generic build failure,
// and the stored value is an owned copy.
func TestContextModelDiagnosticAllowlist(t *testing.T) {
	inner := &fakeModel{}
	crafted := &BuildDiagnostic{Code: "secret_leak", Message: "internal detail must not survive"}
	wrapper := &ContextModel{Inner: inner, Enrich: func(ctx context.Context, req model.Request) (model.Request, error) {
		return model.Request{}, crafted
	}}
	_, err := wrapper.Stream(context.Background(), testRequest())
	var got *BuildDiagnostic
	if !errors.As(err, &got) || got.Code != "context_build_failed" {
		t.Fatalf("Stream() = %v, want context_build_failed", err)
	}
	if got.Message != "context build failed" {
		t.Errorf("diagnostic message = %q, want the fixed message", got.Message)
	}
	if strings.Contains(got.Message, "secret") {
		t.Errorf("diagnostic leaked caller text: %q", got.Message)
	}
	if got == crafted {
		t.Errorf("returned diagnostic aliases the caller's value; want an owned copy")
	}
	if stored := wrapper.LastDiagnostic(); stored == crafted || stored.Code != "context_build_failed" {
		t.Errorf("stored diagnostic = %+v, want an owned context_build_failed copy", stored)
	}
}

// TestCopyRequestPreservesNilVsEmpty verifies copyRequest keeps nil
// slices nil and non-nil empty slices non-nil, for every slice it
// copies: messages, tool calls, tool definitions and failure
// notices.
func TestCopyRequestPreservesNilVsEmpty(t *testing.T) {
	req := model.Request{
		Ref:      domain.RunRef{SessionID: "s1", RunID: "r1"},
		ModelRef: "m",
		Messages: []domain.Message{
			{ID: "m1", Role: domain.MessageRoleUser, Text: "hi", ToolCalls: []domain.ToolCall{}},
			{ID: "m2", Role: domain.MessageRoleUser, Text: "yo"},
		},
		Tools:          []domain.ToolDefinition{},
		FailureNotices: nil,
	}
	cp := copyRequest(req)
	if cp.Messages == nil || len(cp.Messages) != 2 {
		t.Fatalf("Messages = %v, want the 2-message copy", cp.Messages)
	}
	if cp.Messages[0].ToolCalls == nil {
		t.Errorf("ToolCalls = nil, want the non-nil empty slice preserved")
	}
	if cp.Messages[1].ToolCalls != nil {
		t.Errorf("ToolCalls = %v, want nil preserved", cp.Messages[1].ToolCalls)
	}
	if cp.Tools == nil {
		t.Errorf("Tools = nil, want the non-nil empty slice preserved")
	}
	if cp.FailureNotices != nil {
		t.Errorf("FailureNotices = %v, want nil preserved", cp.FailureNotices)
	}

	empty := copyRequest(model.Request{Ref: domain.RunRef{SessionID: "s1", RunID: "r1"}, ModelRef: "m"})
	if empty.Messages != nil || empty.Tools != nil || empty.FailureNotices != nil {
		t.Errorf("nil slices became non-nil: messages=%v tools=%v notices=%v", empty.Messages, empty.Tools, empty.FailureNotices)
	}
}

// sinkMarkingModel is a model.Model for wrapper tests: it marks the
// invocation-local rejection sink (as the transport does on a
// pre-send rejection) and then fails with a fixed error.
type sinkMarkingModel struct {
	err error
}

func (m *sinkMarkingModel) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
	if sink, ok := rejectionSinkFrom(ctx); ok {
		sink.mark()
	}
	return nil, m.err
}

// TestContextModelTransportRejectionPrecedence verifies the typed
// failure for a pre-send transport rejection and its precedence:
// with a live caller context the wrapper reports context_too_large
// for the attempted invocation, while a cancelled caller context
// keeps the inner error and records no diagnostic.
func TestContextModelTransportRejectionPrecedence(t *testing.T) {
	innerErr := errors.New("openai: provider request failed")

	t.Run("live context reports the typed failure", func(t *testing.T) {
		wrapper := &ContextModel{Inner: &sinkMarkingModel{err: innerErr}}
		_, err := wrapper.Stream(context.Background(), testRequest())
		var diag *BuildDiagnostic
		if !errors.As(err, &diag) || diag.Code != "context_too_large" {
			t.Fatalf("Stream() = %v, want context_too_large", err)
		}
		if diag.Invocation != 1 {
			t.Errorf("diagnostic invocation = %d, want 1", diag.Invocation)
		}
		if stored := wrapper.LastDiagnostic(); stored == nil || stored.Code != "context_too_large" {
			t.Errorf("LastDiagnostic() = %+v, want context_too_large", stored)
		}
	})

	t.Run("cancelled context keeps the inner error", func(t *testing.T) {
		wrapper := &ContextModel{Inner: &sinkMarkingModel{err: innerErr}}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := wrapper.Stream(ctx, testRequest())
		if !errors.Is(err, innerErr) {
			t.Fatalf("Stream() = %v, want the inner error", err)
		}
		if stored := wrapper.LastDiagnostic(); stored != nil {
			t.Errorf("LastDiagnostic() = %+v, want nil when cancelled", stored)
		}
	})
}

// bigTextModel streams its text as one delta per 100-byte chunk, for
// output-bound tests.
type bigTextModel struct{ text string }

func (m *bigTextModel) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
	var chunks []string
	for len(m.text) > 0 {
		n := 100
		if len(m.text) < n {
			n = len(m.text)
		}
		chunks = append(chunks, m.text[:n])
		m.text = m.text[n:]
	}
	return &bigTextStream{chunks: chunks}, nil
}

type bigTextStream struct {
	chunks []string
	i      int
}

func (s *bigTextStream) Next(ctx context.Context) (model.Event, error) {
	if s.i < len(s.chunks) {
		ev := model.Event{Kind: model.ModelEventTextDelta, TextDelta: s.chunks[s.i]}
		s.i++
		return ev, nil
	}
	return model.Event{Kind: model.ModelEventCompleted, FinishReason: model.FinishReasonStop}, nil
}

func (s *bigTextStream) Close() error { return nil }

// TestContextModelOutputBound verifies the stream wrapper enforces
// the cumulative Run output bound while the response is produced:
// the event that would exceed the bound is not delivered, Next
// returns the typed capacity diagnostic instead, and the diagnostic
// is retained for terminal reconciliation. A stream under the bound
// passes through unchanged.
func TestContextModelOutputBound(t *testing.T) {
	inner := &bigTextModel{text: strings.Repeat("y", 500)}
	wrapper := &ContextModel{Inner: inner, MaxOutputBytes: 100}
	stream, err := wrapper.Stream(context.Background(), testRequest())
	if err != nil {
		t.Fatalf("Stream() = %v, want nil", err)
	}
	defer stream.Close()
	delivered := 0
	tripped := false
	for {
		ev, err := stream.Next(context.Background())
		if err != nil {
			var diag *BuildDiagnostic
			if !errors.As(err, &diag) || diag.Code != "capacity_exceeded" {
				t.Fatalf("Next() = %v, want a capacity_exceeded diagnostic", err)
			}
			tripped = true
			break
		}
		delivered += len(ev.TextDelta) + len(ev.ArgumentsDelta)
		if ev.Kind == model.ModelEventCompleted {
			break
		}
	}
	if !tripped {
		t.Fatal("stream completed without tripping the 100-byte bound")
	}
	if delivered > 100 {
		t.Fatalf("delivered = %d bytes, want at most the 100-byte bound", delivered)
	}
	if diag := wrapper.LastDiagnostic(); diag == nil || diag.Code != "capacity_exceeded" {
		t.Fatalf("LastDiagnostic() = %+v, want capacity_exceeded", diag)
	}

	// Under the bound, the stream passes through unchanged.
	inner2 := &bigTextModel{text: "short"}
	wrapper2 := &ContextModel{Inner: inner2, MaxOutputBytes: 100}
	stream2, err := wrapper2.Stream(context.Background(), testRequest())
	if err != nil {
		t.Fatalf("Stream() = %v, want nil", err)
	}
	defer stream2.Close()
	total := 0
	for {
		ev, err := stream2.Next(context.Background())
		if err != nil {
			t.Fatalf("Next() = %v, want nil", err)
		}
		total += len(ev.TextDelta) + len(ev.ArgumentsDelta)
		if ev.Kind == model.ModelEventCompleted {
			break
		}
	}
	if total != 5 {
		t.Fatalf("delivered = %d bytes, want 5", total)
	}
	if diag := wrapper2.LastDiagnostic(); diag != nil {
		t.Fatalf("LastDiagnostic() = %+v, want nil", diag)
	}
}
