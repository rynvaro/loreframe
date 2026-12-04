package agent

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/rynvaro/axiom/domain"
)

// ContextTrace is one captured provider attempt for local debug
// inspection (docs/design/ai-integration.md §6). It records the
// serialized outgoing Chat Completions request body only: never the
// SSE response body, never Authorization headers or credentials, and
// never an unrestricted body. Traces are process-local, bounded and
// removed with the conversation.
type ContextTrace struct {
	// SessionID and RunID identify the conversation and Run.
	SessionID string
	RunID     string
	// Invocation is the one-based ordinal of the model invocation
	// within its Run.
	Invocation int
	// CapturedAt is when the provider attempt was made.
	CapturedAt time.Time
	// RequestBody is the sanitized outgoing request body. Nil when
	// the trace is unavailable.
	RequestBody []byte
	// Unavailable reports that the request body could not be captured
	// (for example it exceeded the trace bound). The provider
	// request itself was still sent unchanged.
	Unavailable bool
	// StatusCode is the provider HTTP status, or 0 when the attempt
	// never reached the provider.
	StatusCode int
	// Failed reports that the transport attempt itself failed. The
	// value is a fixed string, never a raw transport error (which may
	// carry URL details).
	Failed bool
}

// TraceStore retains bounded debug traces per conversation. It is
// process-local; nothing here is durable and nothing is served to the
// browser by this package.
type TraceStore struct {
	mu     sync.Mutex
	traces map[string][]ContextTrace
}

// NewTraceStore returns an empty trace store.
func NewTraceStore() *TraceStore {
	return &TraceStore{traces: make(map[string][]ContextTrace)}
}

// Record appends one trace for a session, dropping the oldest traces
// when the per-session bound is exceeded.
func (s *TraceStore) Record(sessionID string, trace ContextTrace) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := append(s.traces[sessionID], trace)
	if len(list) > MaxTracesPerSession {
		list = list[len(list)-MaxTracesPerSession:]
	}
	s.traces[sessionID] = list
}

// List returns the retained traces of a session in capture order.
// The returned slice and bodies are copies; the caller owns them.
func (s *TraceStore) List(sessionID string) []ContextTrace {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.traces[sessionID]
	out := make([]ContextTrace, len(list))
	for i := range list {
		out[i] = list[i]
		if list[i].RequestBody != nil {
			out[i].RequestBody = bytes.Clone(list[i].RequestBody)
		}
	}
	return out
}

// Clear removes all traces of a session, for example after the
// conversation is closed and cleaned up.
func (s *TraceStore) Clear(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.traces, sessionID)
}

// trace context keys correlate a provider attempt with its Run and
// invocation ordinal. The values travel on the request context only;
// they never reach the provider payload.
type traceContextKey string

const (
	runRefContextKey  traceContextKey = "loreframe-run-ref"
	ordinalContextKey traceContextKey = "loreframe-invocation"
)

// WithTraceContext attaches the Run identity and invocation ordinal
// to ctx for the trace transport.
func WithTraceContext(ctx context.Context, ref domain.RunRef, ordinal int) context.Context {
	ctx = context.WithValue(ctx, runRefContextKey, ref)
	return context.WithValue(ctx, ordinalContextKey, ordinal)
}

func traceContextFrom(ctx context.Context) (domain.RunRef, int, bool) {
	ref, ok := ctx.Value(runRefContextKey).(domain.RunRef)
	if !ok {
		return domain.RunRef{}, 0, false
	}
	ordinal, ok := ctx.Value(ordinalContextKey).(int)
	if !ok {
		return domain.RunRef{}, 0, false
	}
	return ref, ordinal, true
}

// traceTransport is an http.RoundTripper that captures a bounded,
// sanitized copy of the outgoing provider request body for local
// debug inspection. It never consumes or alters the request: the body
// is read through a bounded reader and restored before delegating,
// and the response body is never read. When capture exceeds the bound
// the trace is marked unavailable and the original request is still
// sent unchanged. No Authorization header or credential is captured:
// only the request body is stored.
type traceTransport struct {
	base     http.RoundTripper
	store    *TraceStore
	maxBytes int
}

// NewTraceTransport wraps base with bounded request capture into
// store. A nil base uses http.DefaultTransport. A nil store disables
// capture: requests pass through unchanged.
func NewTraceTransport(base http.RoundTripper, store *TraceStore) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &traceTransport{base: base, store: store, maxBytes: MaxTraceBytes}
}

func (t *traceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ref, ordinal, ok := traceContextFrom(req.Context())
	if !ok || t.store == nil {
		return t.base.RoundTrip(req)
	}
	trace := ContextTrace{
		SessionID:  ref.SessionID,
		RunID:      ref.RunID,
		Invocation: ordinal,
		CapturedAt: time.Now(),
	}
	if req.Body != nil {
		// A body already known to exceed the bound is marked
		// unavailable without reading it: the request passes
		// through untouched.
		if req.ContentLength > int64(t.maxBytes) {
			trace.Unavailable = true
		} else {
			body, overflow := readBounded(req.Body, t.maxBytes)
			if overflow {
				trace.Unavailable = true
				// Restore every consumed byte plus the unread
				// remainder, so the provider receives the exact
				// original body.
				req.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), req.Body))
			} else {
				trace.RequestBody = body
				req.Body = io.NopCloser(bytes.NewReader(body))
				req.GetBody = func() (io.ReadCloser, error) {
					return io.NopCloser(bytes.NewReader(body)), nil
				}
				req.ContentLength = int64(len(body))
			}
		}
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		trace.Failed = true
	} else if resp != nil {
		trace.StatusCode = resp.StatusCode
	}
	t.store.Record(ref.SessionID, trace)
	return resp, err
}

// readBounded reads r up to limit+1 bytes and reports whether more
// than limit bytes were available. The returned slice is a copy owned
// by the caller. When the input exceeds the limit all bytes read are
// returned, so the caller can restore them together with the unread
// remainder.
func readBounded(r io.Reader, limit int) ([]byte, bool) {
	buf := make([]byte, 0, min(limit+1, 4096))
	tmp := make([]byte, 4096)
	for len(buf) <= limit {
		want := min(len(tmp), limit+1-len(buf))
		n, err := r.Read(tmp[:want])
		if n > 0 {
			buf = append(buf, tmp[:n]...)
		}
		if err != nil {
			return buf, false
		}
	}
	return buf, true
}
