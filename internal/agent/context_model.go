package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/axiom/model"
)

// BuildDiagnostic is a safe typed diagnostic for a failed context
// build or an over-budget Run output (docs/design/ai-integration.md
// §4). It carries only a stable code and a fixed message: never a
// raw internal error, provider text or user content. The application
// uses the diagnostic of the invocation that actually failed, after
// terminal reconciliation; cancellation, timeout and uncertain
// terminal outcomes take precedence over it.
type BuildDiagnostic struct {
	// Code is a stable machine-readable code, for example
	// context_too_large. Only the codes the package itself
	// produces are ever retained: context_too_large,
	// context_build_failed and capacity_exceeded. The output bound
	// produces capacity_exceeded; enrichers never produce it. Any
	// other code a caller supplies is normalized to
	// context_build_failed.
	Code string
	// Message is a fixed human-readable explanation. It is one of
	// the package's fixed messages, never caller-supplied text.
	Message string
	// Invocation is the one-based ordinal of the invocation whose
	// build failed. It is 0 for a diagnostic that was not produced
	// by an invocation.
	Invocation int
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
// through the output bound, including completion and usage.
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
	// MaxOutputBytes bounds the cumulative model-generated output
	// (assistant text plus tool-call arguments) of the Run. Zero
	// selects DefaultMaxRunOutputBytes. The bound is enforced by
	// the stream wrapper while the response is produced, so an
	// over-budget response fails the invocation instead of being
	// retained unboundedly in the Run transcript.
	MaxOutputBytes int

	mu             sync.Mutex
	invocations    int
	outputBytes    int
	lastDiagnostic *BuildDiagnostic
}

// Compile-time assertion that ContextModel implements the model port.
var _ model.Model = (*ContextModel)(nil)

// Stream derives the request and delegates to the inner model. A
// build error or a derived request over the byte bound fails the
// invocation before any provider request is made; the diagnostic is
// retained on this instance for the caller to read after terminal
// reconciliation. A provider request the transport rejects before
// sending is reported the same way, through the invocation-local
// rejection sink: the Run still fails with the engine's generic
// model failure, and the typed diagnostic is the safe retained
// record.
func (m *ContextModel) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
	if m.Inner == nil {
		return nil, errors.New("agent: ContextModel requires an inner model")
	}
	// Allocate this invocation's ordinal at entry, so repeated
	// failed builds get distinct ordinals and a diagnostic is
	// correlated with the invocation that was attempted.
	m.mu.Lock()
	m.invocations++
	ordinal := m.invocations
	m.mu.Unlock()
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
		diag := BuildDiagnostic{
			Code:    "context_too_large",
			Message: fmt.Sprintf("derived request exceeds %d bytes", m.maxRequestBytes()),
		}
		return nil, m.setDiagnostic(diag)
	}
	if diag := requestCounts(derived); diag != nil {
		return nil, m.setDiagnostic(*diag)
	}
	m.mu.Lock()
	// The build succeeded: a diagnostic from an earlier invocation
	// is stale and must not survive this success. The diagnostic
	// retained after this point belongs to this invocation only.
	m.lastDiagnostic = nil
	m.mu.Unlock()
	// Correlate the provider attempt with its Run and invocation
	// ordinal for the trace transport, and carry the per-invocation
	// rejection sink the transport marks when it refuses a request
	// before sending; the values travel on the request context only
	// and never reach the provider payload.
	sink := &rejectionSink{}
	ctx = WithTraceContext(ctx, derived.Ref, ordinal)
	ctx = WithRejectionSink(ctx, sink)
	stream, err := m.Inner.Stream(ctx, derived)
	if err != nil {
		// A recorded pre-send rejection is a certain outcome:
		// nothing was sent. Report it as the typed limit
		// failure, unless the caller context ended first:
		// cancellation and timeout take precedence over it.
		if sink.wasRejected() && ctx.Err() == nil {
			diag := BuildDiagnostic{
				Code:    "context_too_large",
				Message: fmt.Sprintf("serialized request exceeds %d bytes", MaxSerializedRequestBytes),
			}
			return nil, m.setDiagnostic(diag)
		}
		return nil, err
	}
	// The returned stream is output-bounded: the wrapper counts
	// model-generated text and tool-call arguments across every
	// invocation of this Run and fails the invocation with the
	// typed capacity diagnostic when the Run output bound is
	// exceeded, before the over-budget event reaches the engine.
	return &boundedOutputStream{inner: stream, model: m}, nil
}

// boundedOutputStream enforces the ContextModel's cumulative output
// bound on one model invocation stream. It counts assistant text
// deltas and tool-call argument deltas (the model-generated content
// the engine retains) plus small call identities, across every
// invocation of the Run. The event that would exceed the bound is
// not delivered: Next returns the typed capacity diagnostic
// instead, which fails the invocation, so the over-budget content
// is never retained in the Run transcript. A diagnostic recorded
// here belongs to the invocation that failed, exactly like a build
// diagnostic: the engine treats a stream error as fatal to the Run.
type boundedOutputStream struct {
	inner model.Stream
	model *ContextModel
}

func (s *boundedOutputStream) Next(ctx context.Context) (model.Event, error) {
	ev, err := s.inner.Next(ctx)
	if err != nil {
		return ev, err
	}
	n := len(ev.TextDelta) + len(ev.ArgumentsDelta) + len(ev.ToolName) + len(ev.CallID)
	s.model.mu.Lock()
	s.model.outputBytes += n
	over := s.model.outputBytes > s.model.maxOutputBytes()
	s.model.mu.Unlock()
	if over {
		diag := s.model.setDiagnostic(BuildDiagnostic{
			Code:    "capacity_exceeded",
			Message: fmt.Sprintf("run output exceeds %d bytes", s.model.maxOutputBytes()),
		})
		return model.Event{}, diag
	}
	return ev, nil
}

func (s *boundedOutputStream) Close() error { return s.inner.Close() }

// LastDiagnostic returns the diagnostic of the most recent failed
// build on this instance, or nil when the most recent invocation's
// build succeeded. The returned value is a copy; the caller owns it.
// A diagnostic is correlated with its invocation through its
// Invocation ordinal.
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

func (m *ContextModel) maxOutputBytes() int {
	if m.MaxOutputBytes > 0 {
		return m.MaxOutputBytes
	}
	return DefaultMaxRunOutputBytes
}

// setDiagnostic stores an owned copy of a package-constructed
// diagnostic and returns a separate owned copy. The caller's value
// is never retained by pointer, and the returned pointer is not the
// stored one, so neither side can mutate the other's diagnostic.
// The diagnostic is correlated with the invocation whose ordinal
// was allocated at entry to Stream.
func (m *ContextModel) setDiagnostic(diag BuildDiagnostic) *BuildDiagnostic {
	m.mu.Lock()
	diag.Invocation = m.invocations
	stored := diag
	m.lastDiagnostic = &stored
	m.mu.Unlock()
	out := diag
	return &out
}

// recordDiagnostic normalizes a build error into an owned diagnostic
// with an allowlisted code and a fixed message, stores it and returns
// it. A caller-supplied diagnostic keeps only its allowlisted code:
// context_too_large is restated with this wrapper's bound, and any
// other code collapses to context_build_failed with the fixed
// message. Caller message text is never retained, so no internal
// detail, provider text or user content can leak through it. A
// non-diagnostic error is the generic build failure.
func (m *ContextModel) recordDiagnostic(err error) *BuildDiagnostic {
	var caller *BuildDiagnostic
	diag := BuildDiagnostic{Code: "context_build_failed", Message: "context build failed"}
	if errors.As(err, &caller) && caller != nil && caller.Code == "context_too_large" {
		diag = BuildDiagnostic{
			Code:    "context_too_large",
			Message: fmt.Sprintf("derived request exceeds %d bytes", m.maxRequestBytes()),
		}
	}
	return m.setDiagnostic(diag)
}

// requestCounts reports the retained history and tool/result
// accumulation carried into one derived request against the
// per-invocation count bounds. It returns a context_too_large
// diagnostic naming the bound that was exceeded, or nil when every
// count is within bounds. The byte bound is enforced separately by
// requestBytes.
func requestCounts(req model.Request) *BuildDiagnostic {
	calls, results := 0, 0
	for i := range req.Messages {
		calls += len(req.Messages[i].ToolCalls)
		if req.Messages[i].ToolResult != nil {
			results++
		}
	}
	switch {
	case len(req.Messages) > MaxMessagesPerRequest:
		return &BuildDiagnostic{Code: "context_too_large", Message: fmt.Sprintf("derived request exceeds %d messages", MaxMessagesPerRequest)}
	case calls > MaxToolCallsPerRequest:
		return &BuildDiagnostic{Code: "context_too_large", Message: fmt.Sprintf("derived request exceeds %d tool calls", MaxToolCallsPerRequest)}
	case results > MaxToolResultsPerRequest:
		return &BuildDiagnostic{Code: "context_too_large", Message: fmt.Sprintf("derived request exceeds %d tool results", MaxToolResultsPerRequest)}
	case len(req.FailureNotices) > MaxFailureNoticesPerRequest:
		return &BuildDiagnostic{Code: "context_too_large", Message: fmt.Sprintf("derived request exceeds %d failure notices", MaxFailureNoticesPerRequest)}
	}
	return nil
}

// Per-item JSON overhead estimates for requestBytes: keys, role and
// framing of one serialized item. They make the derived-request
// measure an estimate of the serialized size. JSON escaping can
// expand the serialized form beyond it, so it is an estimate, not a
// mathematical upper bound; the transport's actual-bytes bound is
// the exact backstop.
const (
	messageOverheadBytes  = 64
	toolCallOverheadBytes = 32
	toolOverheadBytes     = 64
	noticeOverheadBytes   = 64
)

// requestBytes estimates the host contribution to one derived request:
// every string and byte field that reaches the provider request,
// plus per-item framing overhead. It is an estimate of the
// serialized size, not an upper bound: JSON escaping can expand the
// serialized form beyond this measure (for example repeated control
// characters), so a request within the derived bound can still trip
// the transport's serialized bound. Failure notice bytes are
// adapter-owned annotations on the wire request and are bounded by
// the adapter itself (64 KiB); they are counted here as well, so the
// derived bound covers the host-visible total.
func requestBytes(req model.Request) int {
	n := len(req.ModelRef)
	for i := range req.Messages {
		m := &req.Messages[i]
		n += messageOverheadBytes + len(m.ID) + len(m.RunID) + len(m.Text) + len(m.ModelStepID)
		for j := range m.ToolCalls {
			c := &m.ToolCalls[j]
			n += toolCallOverheadBytes + len(c.ID) + len(c.Name) + len(c.Arguments)
		}
		if m.ToolResult != nil {
			r := m.ToolResult
			n += len(r.ModelStepID) + len(r.CallID) + len(r.Text)
			if r.Failure != nil {
				n += len(string(r.Failure.Code)) + len(r.Failure.Message)
			}
		}
	}
	for i := range req.Tools {
		t := &req.Tools[i]
		n += toolOverheadBytes + len(t.Name) + len(t.Description) + len(t.InputSchema)
	}
	for i := range req.FailureNotices {
		notice := &req.FailureNotices[i]
		n += noticeOverheadBytes + len(notice.AfterMessageID) + len(string(notice.Status))
		if notice.Failure != nil {
			n += len(string(notice.Failure.Code)) + len(notice.Failure.Message)
		}
	}
	return n
}

// copyRequest deep-copies the request values the wrapper owns:
// messages with their tool-call slices and tool results (including
// nested failures), tool definitions with their schema bytes, and
// failure notices (including their failures). It follows the same
// copy rule as Axiom's domain/clone.go: mutable slices, byte slices
// and pointer fields that cross a boundary are copied, never shared.
// Nil slices stay nil and empty slices stay empty, so the copy
// preserves nil versus empty. The engine's original request is never
// mutated by enrichment, and a mutation of the copy never leaks back.
func copyRequest(req model.Request) model.Request {
	out := req
	if req.Messages != nil {
		out.Messages = make([]domain.Message, len(req.Messages))
		for i := range req.Messages {
			out.Messages[i] = req.Messages[i]
			if req.Messages[i].ToolCalls != nil {
				out.Messages[i].ToolCalls = slices.Clone(req.Messages[i].ToolCalls)
			}
			if req.Messages[i].ToolResult != nil {
				result := *req.Messages[i].ToolResult
				result.Failure = req.Messages[i].ToolResult.Failure.Clone()
				out.Messages[i].ToolResult = &result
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
		out.FailureNotices = make([]domain.RunFailureNotice, len(req.FailureNotices))
		for i := range req.FailureNotices {
			out.FailureNotices[i] = req.FailureNotices[i]
			out.FailureNotices[i].Failure = req.FailureNotices[i].Failure.Clone()
		}
	}
	return out
}
