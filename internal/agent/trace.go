package agent

import (
	"bytes"
	"context"
	"errors"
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
	// RequestBody is the sanitized outgoing request body: configured
	// secrets are redacted from this inspection-only copy. Nil when
	// the trace is unavailable.
	RequestBody []byte
	// Unavailable reports that the request body could not be captured
	// (for example it exceeded the trace bound, or reading it
	// failed). The provider request itself was still sent unchanged,
	// unless the attempt failed before sending.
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
// when the per-session count or byte bound is exceeded. Dropped
// traces are released: the retained list is copied into a fresh
// slice when trimming, so evicted traces' backing arrays and bodies
// cannot stay reachable through the retained slice.
func (s *TraceStore) Record(sessionID string, trace ContextTrace) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := append(s.traces[sessionID], trace)
	bytes := 0
	for i := range list {
		bytes += len(list[i].RequestBody)
	}
	trimmed := false
	for len(list) > MaxTracesPerSession || bytes > MaxTraceBytesPerSession {
		bytes -= len(list[0].RequestBody)
		list = list[1:]
		trimmed = true
	}
	if len(list) == 0 {
		delete(s.traces, sessionID)
		return
	}
	if trimmed {
		fresh := make([]ContextTrace, len(list))
		copy(fresh, list)
		list = fresh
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

// traceTransport is an http.RoundTripper that enforces the hard
// serialized provider-request bound and, when a trace store is
// attached, captures a bounded, redacted copy of the outgoing
// provider request body for local debug inspection. It never consumes
// or alters the provider request: the body is inspected through an
// independent GetBody copy when one is available, otherwise through
// a bounded read that restores every consumed byte before delegating,
// preserving request body, length and close semantics. The response
// body is never read. When capture exceeds the trace bound, or
// inspection fails, the trace is marked unavailable and the original
// request is still sent unchanged. No Authorization header or
// credential is captured: only the request body is stored, and
// configured secrets are redacted from that inspection-only copy.
// The serialized bound applies whether or not a trace store is
// attached, so it is independent of DebugTrace: a request over it is
// rejected before it is sent.
type traceTransport struct {
	base     http.RoundTripper
	store    *TraceStore
	maxBytes int
	// maxRequestBytes bounds the serialized provider request body.
	// Zero selects MaxSerializedRequestBytes.
	maxRequestBytes int
	// secrets are the configured credentials redacted from the
	// inspection-only copy. They are never written to the provider
	// request, which always carries the original bytes.
	secrets []string
}

// NewTraceTransport wraps base with bounded request capture into
// store and the hard serialized-request bound. A nil base uses
// http.DefaultTransport. A nil store disables capture: requests
// still pass through the serialized bound unchanged. secrets are
// redacted from captured bodies only; empty secrets are ignored.
func NewTraceTransport(base http.RoundTripper, store *TraceStore, secrets ...string) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &traceTransport{base: base, store: store, maxBytes: MaxTraceBytes, secrets: secrets}
}

// serializedLimit returns the enforced serialized-request bound.
func (t *traceTransport) serializedLimit() int {
	if t.maxRequestBytes > 0 {
		return t.maxRequestBytes
	}
	return MaxSerializedRequestBytes
}

// redact returns a copy of body with every configured secret
// replaced by a fixed marker. The provider bytes are never redacted:
// only the inspection-only copy passes through here.
func (t *traceTransport) redact(body []byte) []byte {
	changed := false
	out := body
	for _, secret := range t.secrets {
		if secret == "" {
			continue
		}
		if bytes.Contains(out, []byte(secret)) {
			changed = true
			out = bytes.ReplaceAll(out, []byte(secret), []byte("[redacted]"))
		}
	}
	if !changed {
		return bytes.Clone(body)
	}
	return out
}

func (t *traceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ref, ordinal, ok := traceContextFrom(req.Context())
	record := ok && t.store != nil
	trace := ContextTrace{
		SessionID:  ref.SessionID,
		RunID:      ref.RunID,
		Invocation: ordinal,
		CapturedAt: time.Now(),
	}
	// Work on a clone: the caller's request is never mutated. The
	// clone shares the body reader until it is replaced below, so
	// inspection reads the original stream exactly once.
	out := req.Clone(req.Context())
	if req.Body != nil {
		if err := t.inspect(out, &trace, record); err != nil {
			// The request is rejected before sending. When
			// inspection replaced the body, close the replacement
			// so the original body it wraps is released; an
			// untouched body is left to the caller.
			if out.Body != req.Body {
				_ = out.Body.Close()
			}
			if record {
				trace.Failed = true
				trace.Unavailable = true
				t.store.Record(ref.SessionID, trace)
			}
			return nil, err
		}
	}
	resp, err := t.base.RoundTrip(out)
	if err != nil {
		trace.Failed = true
	} else if resp != nil {
		trace.StatusCode = resp.StatusCode
	}
	if record {
		t.store.Record(ref.SessionID, trace)
	}
	return resp, err
}

// inspect measures and optionally captures the outgoing request body
// of out, which is the clone RoundTrip delegates with. It returns
// ErrRequestTooLarge without sending when the body exceeds the
// serialized bound; any other outcome leaves out.Body usable for the
// provider, with the trace fields filled in. When the body is known
// from ContentLength to exceed the trace bound, capture is marked
// unavailable without reading it.
func (t *traceTransport) inspect(out *http.Request, trace *ContextTrace, record bool) error {
	// A body already known to exceed the serialized bound is
	// rejected without reading it.
	if out.ContentLength > int64(t.serializedLimit()) {
		trace.Unavailable = true
		return ErrRequestTooLarge
	}
	if out.ContentLength > 0 {
		// The length is known and within the serialized bound,
		// so the size is settled. When nothing is recorded there
		// is nothing to read; when the body also exceeds the
		// trace bound, capture is unavailable without reading it.
		if !record {
			return nil
		}
		if out.ContentLength > int64(t.maxBytes) {
			trace.Unavailable = true
			return nil
		}
	}
	// The length is unknown (or a small known body is being
	// captured): read up to the serialized bound plus one byte.
	// That single read serves both the size enforcement and, when
	// the body fits the trace bound, the capture.
	body, overflow, readErr := readForInspection(out, t.serializedLimit())
	if readErr != nil {
		// A partial read plus an error must never become a silent
		// truncation: the body is restored with the error replayed
		// after the consumed bytes, so the provider attempt fails
		// loudly instead of sending a shortened request.
		trace.Unavailable = true
		return nil
	}
	if overflow {
		trace.Unavailable = true
		return ErrRequestTooLarge
	}
	if record && len(body) <= t.maxBytes {
		trace.RequestBody = t.redact(body)
	} else if record {
		trace.Unavailable = true
	}
	return nil
}

// readForInspection returns the request body bytes of out, read up to
// limit+1 bytes, and reports whether more than limit bytes were
// available and whether reading failed. It leaves out.Body usable for
// the provider:
//
//   - When GetBody is available, an independent copy is read and the
//     original body is never touched.
//   - Otherwise the original body is read and restored: on a clean
//     read the exhausted original is closed and out.Body is replaced
//     with the captured bytes (with matching GetBody and
//     ContentLength); on overflow or a read error the consumed bytes
//     are replayed in front of the unread remainder through a
//     ReadCloser that closes the original body, and GetBody and
//     ContentLength are left alone. A read error is replayed after
//     the consumed bytes, so the attempt fails instead of sending a
//     truncated body.
func readForInspection(out *http.Request, limit int) (body []byte, overflow bool, readErr error) {
	if out.GetBody != nil {
		rc, err := out.GetBody()
		if err != nil {
			return nil, false, err
		}
		defer rc.Close()
		return readBounded(rc, limit)
	}
	consumed, overflow, readErr := readBounded(out.Body, limit)
	if readErr == nil && !overflow {
		// Fully read: the original is exhausted and can be closed
		// now; the replacement carries the exact bytes.
		_ = out.Body.Close()
		out.Body = io.NopCloser(bytes.NewReader(consumed))
		out.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(consumed)), nil
		}
		out.ContentLength = int64(len(consumed))
		return consumed, false, nil
	}
	// Overflow or read error: replay the consumed bytes in front of
	// the unread remainder. The recorded read error, if any, is
	// replayed after the consumed bytes so the provider attempt
	// fails loudly instead of sending a shortened body. Closing the
	// replacement closes the original body.
	out.Body = &restoreReadCloser{replay: consumed, rest: out.Body, err: readErr}
	return consumed, overflow, readErr
}

// restoreReadCloser replays already-consumed bytes in front of the
// unread remainder of a request body. When the consumed bytes are
// exhausted it either returns the recorded read error, so a broken
// body fails the provider attempt instead of being silently
// truncated, or delegates to the original body. Closing it closes
// the original body, so replacing a request body never leaks the
// original's Close.
type restoreReadCloser struct {
	replay []byte
	rest   io.ReadCloser
	err    error
}

func (c *restoreReadCloser) Read(p []byte) (int, error) {
	if len(c.replay) > 0 {
		n := copy(p, c.replay)
		c.replay = c.replay[n:]
		return n, nil
	}
	if c.err != nil {
		return 0, c.err
	}
	return c.rest.Read(p)
}

func (c *restoreReadCloser) Close() error {
	return c.rest.Close()
}

// readBounded reads r up to limit+1 bytes and reports whether more
// than limit bytes were available, and any non-EOF read error. The
// returned slice is a copy owned by the caller. When the input
// exceeds the limit all bytes read are returned, so the caller can
// restore them together with the unread remainder. When reading
// fails, the bytes read before the error are returned with the error,
// so the caller can restore them and replay the error instead of
// silently truncating.
func readBounded(r io.Reader, limit int) ([]byte, bool, error) {
	buf := make([]byte, 0, min(limit+1, 4096))
	tmp := make([]byte, 4096)
	for len(buf) <= limit {
		want := min(len(tmp), limit+1-len(buf))
		n, err := r.Read(tmp[:want])
		if n > 0 {
			buf = append(buf, tmp[:n]...)
		}
		if err != nil {
			if err == io.EOF {
				// A reader may return its last bytes together
				// with EOF: more than limit bytes is still an
				// overflow, even though the read itself ended
				// cleanly.
				return buf, len(buf) > limit, nil
			}
			return buf, false, err
		}
		if n == 0 {
			return buf, false, errors.New("agent: trace body read made no progress")
		}
	}
	return buf, true, nil
}
