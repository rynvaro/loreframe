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
// called.
func TestContextModelBuildError(t *testing.T) {
	inner := &fakeModel{}
	diag := &BuildDiagnostic{Code: "context_too_large", Message: "derived request exceeds the bound"}
	wrapper := &ContextModel{Inner: inner, Enrich: func(ctx context.Context, req model.Request) (model.Request, error) {
		return model.Request{}, diag
	}}
	_, err := wrapper.Stream(context.Background(), testRequest())
	if !errors.Is(err, diag) {
		t.Fatalf("Stream() = %v, want the build diagnostic", err)
	}
	if len(inner.requests) != 0 {
		t.Errorf("inner requests = %d, want 0", len(inner.requests))
	}
	got := wrapper.LastDiagnostic()
	if got == nil || got.Code != "context_too_large" {
		t.Fatalf("LastDiagnostic() = %+v, want context_too_large", got)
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
