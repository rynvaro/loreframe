package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/axiom/model"
)

// BuildDiagnostic is a safe typed diagnostic for a failed context
// build (docs/design/ai-integration.md §4). It carries only a stable
// code and a fixed message: never a raw internal error, provider text
// or user content. The application uses the diagnostic of the
// invocation that actually failed, after terminal reconciliation;
// cancellation, timeout and uncertain terminal outcomes take
// precedence over it.
type BuildDiagnostic struct {
	// Code is a stable machine-readable code, for example
	// context_too_large.
	Code string
	// Message is a fixed human-readable explanation.
	Message string
}

// Error implements error so a diagnostic can travel as the Stream
// error. The ContextModel records the diagnostic it returns.
func (d *BuildDiagnostic) Error() string {
	if d == nil {
		return "agent: context build failed"
	}
	return "agent: " + d.Code + ": " + d.Message
}

// Enricher derives one model request from the original request. It
// receives an independently owned copy: it may retain the values it
// returns, and it must never mutate the request the engine owns. A
// nil Enricher means transparent pass-through. The concrete
// enrichment (persona, authoritative state, matched worldbook) is
// built by the dialogue layer (T07); this wrapper only owns the
// mechanics: copying, bound enforcement, delegation and diagnostics.
type Enricher func(ctx context.Context, req model.Request) (model.Request, error)

// ContextModel implements the Axiom model.Model port by wrapping a
// provider model. It is an application component, not a new Kernel
// hook: it derives the request for one invocation, enforces the
// derived-request byte bound, and delegates to the inner model with
// the same cancellation context, forwarding the inner stream
// unchanged, including completion and usage.
//
// A ContextModel instance is built per Run and is not shared across
// Runs: the invocation ordinal it counts and the diagnostic it
// retains belong to that Run only.
type ContextModel struct {
	// Inner is the provider model. It is required.
	Inner model.Model
	// Enrich derives the request. Nil means transparent pass-through.
	Enrich Enricher
	// MaxRequestBytes bounds the derived request. Zero selects
	// DefaultMaxDerivedRequestBytes.
	MaxRequestBytes int

	mu             sync.Mutex
	invocations    int
	lastDiagnostic *BuildDiagnostic
}

// Compile-time assertion that ContextModel implements the model port.
var _ model.Model = (*ContextModel)(nil)

// Stream derives the request and delegates to the inner model. A
// build error or a derived request over the byte bound fails the
// invocation before any provider request is made; the diagnostic is
// retained on this instance for the caller to read after terminal
// reconciliation.
func (m *ContextModel) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
	if m.Inner == nil {
		return nil, errors.New("agent: ContextModel requires an inner model")
	}
	derived := copyRequest(req)
	var err error
	if m.Enrich != nil {
		derived, err = m.Enrich(ctx, derived)
		if err != nil {
			// Return the recorded diagnostic, never the raw build
			// error: its text may carry internal detail. The
			// engine maps the Stream error to a generic model
			// failure; the diagnostic is the safe retained record.
			return nil, m.recordDiagnostic(err)
		}
	}
	if size := requestBytes(derived); size > m.maxRequestBytes() {
		diag := &BuildDiagnostic{
			Code:    "context_too_large",
			Message: fmt.Sprintf("derived request exceeds %d bytes", m.maxRequestBytes()),
		}
		m.recordDiagnostic(diag)
		return nil, diag
	}
	m.mu.Lock()
	m.invocations++
	ordinal := m.invocations
	m.mu.Unlock()
	// Correlate the provider attempt with its Run and invocation
	// ordinal for the trace transport; the values travel on the
	// request context only and never reach the provider payload.
	ctx = WithTraceContext(ctx, derived.Ref, ordinal)
	return m.Inner.Stream(ctx, derived)
}

// LastDiagnostic returns the diagnostic of the most recent failed
// build on this instance, or nil when no build has failed. The
// returned value is a copy; the caller owns it.
func (m *ContextModel) LastDiagnostic() *BuildDiagnostic {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lastDiagnostic == nil {
		return nil
	}
	out := *m.lastDiagnostic
	return &out
}

func (m *ContextModel) maxRequestBytes() int {
	if m.MaxRequestBytes > 0 {
		return m.MaxRequestBytes
	}
	return DefaultMaxDerivedRequestBytes
}

func (m *ContextModel) recordDiagnostic(err error) *BuildDiagnostic {
	var diag *BuildDiagnostic
	if errors.As(err, &diag) {
		m.mu.Lock()
		m.lastDiagnostic = diag
		m.mu.Unlock()
		return diag
	}
	diag = &BuildDiagnostic{Code: "context_build_failed", Message: "context build failed"}
	m.mu.Lock()
	m.lastDiagnostic = diag
	m.mu.Unlock()
	return diag
}

// requestBytes measures the host contribution to one derived request:
// message text bytes plus tool definition schema bytes. Failure
// notice bytes are adapter-owned annotations on the wire request and
// are bounded by the adapter itself (64 KiB); they are not counted
// here.
func requestBytes(req model.Request) int {
	n := 0
	for i := range req.Messages {
		n += len(req.Messages[i].Text)
	}
	for i := range req.Tools {
		n += len(req.Tools[i].InputSchema)
	}
	return n
}

// copyRequest deep-copies the request values the wrapper owns:
// messages with their tool-call slices, tool definitions with their
// schema bytes, and failure notices. The engine's original request is
// never mutated by enrichment.
func copyRequest(req model.Request) model.Request {
	out := req
	if req.Messages != nil {
		out.Messages = make([]domain.Message, len(req.Messages))
		for i := range req.Messages {
			out.Messages[i] = req.Messages[i]
			if req.Messages[i].ToolCalls != nil {
				out.Messages[i].ToolCalls = append([]domain.ToolCall(nil), req.Messages[i].ToolCalls...)
			}
		}
	}
	if req.Tools != nil {
		out.Tools = make([]domain.ToolDefinition, len(req.Tools))
		for i := range req.Tools {
			out.Tools[i] = req.Tools[i]
			if req.Tools[i].InputSchema != nil {
				out.Tools[i].InputSchema = bytes.Clone(req.Tools[i].InputSchema)
			}
		}
	}
	if req.FailureNotices != nil {
		out.FailureNotices = append([]domain.RunFailureNotice(nil), req.FailureNotices...)
	}
	return out
}
