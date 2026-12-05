package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rynvaro/axiom/domain"
)

func testTraceContext() (context.Context, domain.RunRef) {
	ref := domain.RunRef{SessionID: "s-trace", RunID: "r-trace"}
	return WithTraceContext(context.Background(), ref, 1), ref
}

// TestTraceTransportCapturesRequest verifies the transport records
// the outgoing request body with its Run identity and invocation
// ordinal, and that the response is delivered untouched.
func TestTraceTransportCapturesRequest(t *testing.T) {
	store := NewTraceStore()
	var received []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	ctx, ref := testTraceContext()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(`{"model":"test-model"}`))
	if err != nil {
		t.Fatalf("NewRequest() = %v", err)
	}
	req.Header.Set("Authorization", "Bearer test-key")
	resp, err := NewTraceTransport(nil, store).RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip() = %v, want nil", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll(response) = %v", err)
	}
	if string(body) != `{"ok":true}` {
		t.Errorf("response body = %q, want it untouched", body)
	}
	if string(received) != `{"model":"test-model"}` {
		t.Errorf("server received = %q, want the original body", received)
	}
	traces := store.List(ref.SessionID)
	if len(traces) != 1 {
		t.Fatalf("traces = %d, want 1", len(traces))
	}
	tr := traces[0]
	if tr.RunID != ref.RunID || tr.Invocation != 1 {
		t.Errorf("trace identity = %s/%d, want %s/1", tr.RunID, tr.Invocation, ref.RunID)
	}
	if string(tr.RequestBody) != `{"model":"test-model"}` {
		t.Errorf("trace body = %q, want the outgoing request", tr.RequestBody)
	}
	if strings.Contains(string(tr.RequestBody), "test-key") {
		t.Errorf("trace body contains credentials")
	}
	if tr.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", tr.StatusCode)
	}
	if tr.Unavailable || tr.Failed {
		t.Errorf("trace = %+v, want available and not failed", tr)
	}
}

// TestTraceTransportOversizedBody verifies a body over the bound is
// marked unavailable while the provider still receives the exact
// original bytes.
func TestTraceTransportOversizedBody(t *testing.T) {
	store := NewTraceStore()
	var received []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	big := strings.Repeat("x", 100)
	ctx, ref := testTraceContext()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(big))
	if err != nil {
		t.Fatalf("NewRequest() = %v", err)
	}
	transport := &traceTransport{base: http.DefaultTransport, store: store, maxBytes: 64}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip() = %v, want nil", err)
	}
	_ = resp.Body.Close()
	if string(received) != big {
		t.Errorf("server received %d bytes, want the full %d-byte body", len(received), len(big))
	}
	traces := store.List(ref.SessionID)
	if len(traces) != 1 {
		t.Fatalf("traces = %d, want 1", len(traces))
	}
	if !traces[0].Unavailable {
		t.Errorf("trace unavailable = false, want true")
	}
	if traces[0].RequestBody != nil {
		t.Errorf("trace body = %d bytes, want nil when unavailable", len(traces[0].RequestBody))
	}
}

// TestTraceTransportKnownOversizedLength verifies a body whose
// ContentLength already exceeds the bound passes through untouched.
func TestTraceTransportKnownOversizedLength(t *testing.T) {
	store := NewTraceStore()
	var received []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	big := strings.Repeat("y", 100)
	ctx, ref := testTraceContext()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(big))
	if err != nil {
		t.Fatalf("NewRequest() = %v", err)
	}
	req.ContentLength = int64(len(big))
	transport := &traceTransport{base: http.DefaultTransport, store: store, maxBytes: 64}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip() = %v, want nil", err)
	}
	_ = resp.Body.Close()
	if string(received) != big {
		t.Errorf("server received %d bytes, want the full %d-byte body", len(received), len(big))
	}
	if traces := store.List(ref.SessionID); len(traces) != 1 || !traces[0].Unavailable {
		t.Errorf("traces = %+v, want one unavailable trace", traces)
	}
}

// TestTraceTransportNoContext verifies requests without trace context
// pass through without recording anything.
func TestTraceTransportNoContext(t *testing.T) {
	store := NewTraceStore()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	req, err := http.NewRequest(http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatalf("NewRequest() = %v", err)
	}
	resp, err := NewTraceTransport(nil, store).RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip() = %v, want nil", err)
	}
	_ = resp.Body.Close()
	if traces := store.List("any"); len(traces) != 0 {
		t.Errorf("traces = %d, want 0", len(traces))
	}
}

// TestTraceTransportFailure verifies a transport failure is recorded
// with a fixed flag and no leaked error text.
func TestTraceTransportFailure(t *testing.T) {
	store := NewTraceStore()
	ctx, ref := testTraceContext()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:1/unreachable", nil)
	if err != nil {
		t.Fatalf("NewRequest() = %v", err)
	}
	_, err = NewTraceTransport(nil, store).RoundTrip(req)
	if err == nil {
		t.Fatal("RoundTrip() = nil, want a transport error")
	}
	traces := store.List(ref.SessionID)
	if len(traces) != 1 {
		t.Fatalf("traces = %d, want 1", len(traces))
	}
	if !traces[0].Failed || traces[0].StatusCode != 0 {
		t.Errorf("trace = %+v, want failed with no status", traces[0])
	}
}

// TestTraceStoreBounds verifies the per-session trace bound: the
// oldest traces are dropped, never unbounded growth.
func TestTraceStoreBounds(t *testing.T) {
	store := NewTraceStore()
	for i := 0; i < MaxTracesPerSession+5; i++ {
		store.Record("s", ContextTrace{Invocation: i + 1})
	}
	traces := store.List("s")
	if len(traces) != MaxTracesPerSession {
		t.Fatalf("traces = %d, want %d", len(traces), MaxTracesPerSession)
	}
	if traces[0].Invocation != 6 {
		t.Errorf("oldest retained invocation = %d, want 6", traces[0].Invocation)
	}
	store.Clear("s")
	if traces := store.List("s"); len(traces) != 0 {
		t.Errorf("traces after Clear = %d, want 0", len(traces))
	}
}

// TestReadBounded covers the exact-boundary behavior of the bounded
// reader used by the transport.
func TestReadBounded(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		limit    int
		want     string
		overflow bool
	}{
		{name: "under", input: "abc", limit: 10, want: "abc", overflow: false},
		{name: "exact", input: "abc", limit: 3, want: "abc", overflow: false},
		{name: "over", input: "abcdef", limit: 3, want: "abcd", overflow: true},
		{name: "empty", input: "", limit: 3, want: "", overflow: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, overflow, err := readBounded(strings.NewReader(tc.input), tc.limit)
			if err != nil {
				t.Fatalf("read = %v, want nil", err)
			}
			if string(got) != tc.want {
				t.Errorf("read = %q, want %q", got, tc.want)
			}
			if overflow != tc.overflow {
				t.Errorf("overflow = %v, want %v", overflow, tc.overflow)
			}
		})
	}
	// The overflow bytes plus the unread remainder must reconstruct
	// the original input exactly.
	orig := "0123456789"
	buf, overflow, err := readBounded(strings.NewReader(orig), 4)
	if err != nil {
		t.Fatalf("read = %v, want nil", err)
	}
	if !overflow {
		t.Fatal("overflow = false, want true")
	}
	var rebuilt bytes.Buffer
	rebuilt.Write(buf)
	rebuilt.WriteString(orig[len(buf):])
	if rebuilt.String() != orig {
		t.Errorf("rebuilt = %q, want %q", rebuilt.String(), orig)
	}
}

// errorAfterReader returns its data and then a fixed error on the
// first Read, and EOF afterwards. Close records that it ran.
type errorAfterReader struct {
	data   []byte
	err    error
	read   bool
	closed bool
}

func (r *errorAfterReader) Read(p []byte) (int, error) {
	if r.read {
		return 0, io.EOF
	}
	r.read = true
	n := copy(p, r.data)
	return n, r.err
}

func (r *errorAfterReader) Close() error {
	r.closed = true
	return nil
}

// TestTraceTransportReadError verifies a body that yields partial
// data plus a read error, with the size established by ContentLength,
// is never silently truncated into a successful provider request:
// the body is restored with the error replayed, so the attempt fails
// loudly, the original body's Close still runs, and the trace is
// unavailable.
func TestTraceTransportReadError(t *testing.T) {
	store := NewTraceStore()
	var received []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ctx, ref := testTraceContext()
	body := &errorAfterReader{data: []byte("12345"), err: errors.New("boom: partial body")}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, body)
	if err != nil {
		t.Fatalf("NewRequest() = %v", err)
	}
	// The size is established by the trusted length, so only the
	// capture failed: the failure is nonfatal for the request
	// itself, and the replayed read error fails the attempt.
	req.ContentLength = int64(len(body.data))
	_, err = NewTraceTransport(nil, store).RoundTrip(req)
	if err == nil {
		t.Fatalf("RoundTrip() = nil, want the replayed read error; server received %q as a complete body", received)
	}
	if !body.closed {
		t.Errorf("original body Close was not called")
	}
	traces := store.List(ref.SessionID)
	if len(traces) != 1 {
		t.Fatalf("traces = %d, want 1", len(traces))
	}
	if !traces[0].Unavailable || !traces[0].Failed {
		t.Errorf("trace = %+v, want unavailable and failed", traces[0])
	}
	if traces[0].RequestBody != nil {
		t.Errorf("trace body = %q, want nil when inspection failed", traces[0].RequestBody)
	}
}

// TestTraceTransportOperatesOnCopy verifies the transport works on a
// request clone: the caller's Body, GetBody and ContentLength are
// untouched, while the provider still receives the exact body.
func TestTraceTransportOperatesOnCopy(t *testing.T) {
	store := NewTraceStore()
	var received []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ctx, _ := testTraceContext()
	original := &errorAfterReader{data: []byte(`{"model":"test-model"}`), err: io.EOF}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, original)
	if err != nil {
		t.Fatalf("NewRequest() = %v", err)
	}
	req.ContentLength = int64(len(original.data))
	// errorAfterReader returns EOF after its data, so GetBody stays
	// nil: the transport must read and restore the stream.
	resp, err := NewTraceTransport(nil, store).RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip() = %v, want nil", err)
	}
	_ = resp.Body.Close()
	if string(received) != `{"model":"test-model"}` {
		t.Errorf("server received = %q, want the original body", received)
	}
	if req.Body != io.ReadCloser(original) {
		t.Errorf("caller request Body was replaced")
	}
	if req.GetBody != nil {
		t.Errorf("caller request GetBody was set")
	}
	if req.ContentLength != int64(len(original.data)) {
		t.Errorf("caller ContentLength = %d, want %d", req.ContentLength, len(original.data))
	}
}

// TestTraceTransportRedactsSecret verifies a configured secret
// appearing in message text is redacted from the inspection-only
// copy while the provider receives the original bytes unchanged.
func TestTraceTransportRedactsSecret(t *testing.T) {
	store := NewTraceStore()
	var received []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ctx, ref := testTraceContext()
	payload := `{"model":"test-model","messages":[{"role":"user","content":"my key is test-key"}]}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(payload))
	if err != nil {
		t.Fatalf("NewRequest() = %v", err)
	}
	transport := NewTraceTransport(nil, store, "test-key")
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip() = %v, want nil", err)
	}
	_ = resp.Body.Close()
	if string(received) != payload {
		t.Errorf("server received = %q, want the original bytes", received)
	}
	traces := store.List(ref.SessionID)
	if len(traces) != 1 {
		t.Fatalf("traces = %d, want 1", len(traces))
	}
	if strings.Contains(string(traces[0].RequestBody), "test-key") {
		t.Errorf("trace body retains the secret: %q", traces[0].RequestBody)
	}
	if !strings.Contains(string(traces[0].RequestBody), "[redacted]") {
		t.Errorf("trace body = %q, want the secret redacted", traces[0].RequestBody)
	}
}

// TestTraceTransportSerializedBound verifies the hard serialized
// request bound, independent of DebugTrace: a request over it is
// rejected before it is sent, the provider receives nothing, and the
// trace records a failed, unavailable attempt.
func TestTraceTransportSerializedBound(t *testing.T) {
	t.Run("known length", func(t *testing.T) {
		store := NewTraceStore()
		received := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			received++
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		ctx, ref := testTraceContext()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(strings.Repeat("x", 100)))
		if err != nil {
			t.Fatalf("NewRequest() = %v", err)
		}
		transport := &traceTransport{base: http.DefaultTransport, store: store, maxBytes: 64, maxRequestBytes: 64}
		_, err = transport.RoundTrip(req)
		if !errors.Is(err, ErrRequestTooLarge) {
			t.Fatalf("RoundTrip() = %v, want ErrRequestTooLarge", err)
		}
		if received != 0 {
			t.Errorf("provider requests = %d, want 0", received)
		}
		traces := store.List(ref.SessionID)
		if len(traces) != 1 || !traces[0].Failed || !traces[0].Unavailable {
			t.Errorf("traces = %+v, want one failed unavailable trace", traces)
		}
	})

	t.Run("unknown length", func(t *testing.T) {
		store := NewTraceStore()
		received := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			received++
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		ctx, ref := testTraceContext()
		body := &errorAfterReader{data: []byte(strings.Repeat("y", 100)), err: io.EOF}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, body)
		if err != nil {
			t.Fatalf("NewRequest() = %v", err)
		}
		transport := &traceTransport{base: http.DefaultTransport, store: store, maxBytes: 64, maxRequestBytes: 64}
		_, err = transport.RoundTrip(req)
		if !errors.Is(err, ErrRequestTooLarge) {
			t.Fatalf("RoundTrip() = %v, want ErrRequestTooLarge", err)
		}
		if received != 0 {
			t.Errorf("provider requests = %d, want 0", received)
		}
		if !body.closed {
			t.Errorf("original body Close was not called after rejection")
		}
		traces := store.List(ref.SessionID)
		if len(traces) != 1 || !traces[0].Failed || !traces[0].Unavailable {
			t.Errorf("traces = %+v, want one failed unavailable trace", traces)
		}
	})
}

// TestTraceStoreByteBound verifies the per-session byte bound
// alongside the count bound: retained trace bytes never exceed
// MaxTraceBytesPerSession, and the oldest traces are dropped first.
func TestTraceStoreByteBound(t *testing.T) {
	store := NewTraceStore()
	body := bytes.Repeat([]byte("x"), MaxTraceBytes)
	for i := 0; i < MaxTracesPerSession+1; i++ {
		store.Record("s", ContextTrace{Invocation: i + 1, RequestBody: body})
	}
	traces := store.List("s")
	if len(traces) != MaxTracesPerSession {
		t.Fatalf("traces = %d, want %d", len(traces), MaxTracesPerSession)
	}
	total := 0
	for _, tr := range traces {
		total += len(tr.RequestBody)
	}
	if total > MaxTraceBytesPerSession {
		t.Errorf("retained bytes = %d, want at most %d", total, MaxTraceBytesPerSession)
	}
	if traces[0].Invocation != 2 {
		t.Errorf("oldest retained invocation = %d, want 2", traces[0].Invocation)
	}
	// A later record still drops the oldest, and the retained list
	// keeps its bodies intact.
	store.Record("s", ContextTrace{Invocation: MaxTracesPerSession + 2, RequestBody: body})
	traces = store.List("s")
	if len(traces) != MaxTracesPerSession || traces[0].Invocation != 3 {
		t.Errorf("traces after one more record = %d starting at %d, want %d starting at 3", len(traces), traces[0].Invocation, MaxTracesPerSession)
	}
}

// TestReadBoundedReadError verifies a read error is reported with
// the bytes read before it, so the caller can restore them and
// replay the error instead of truncating.
func TestReadBoundedReadError(t *testing.T) {
	r := &errorAfterReader{data: []byte("12345"), err: errors.New("boom")}
	got, overflow, err := readBounded(r, 64)
	if err == nil {
		t.Fatal("readBounded() error = nil, want the read error")
	}
	if string(got) != "12345" {
		t.Errorf("read = %q, want the bytes read before the error", got)
	}
	if overflow {
		t.Errorf("overflow = true, want false")
	}
}

// closeTracker records whether Close ran.
type closeTracker struct {
	io.Reader
	closed bool
}

func (c *closeTracker) Close() error { c.closed = true; return nil }

// TestTraceTransportUnknownSizeFailingGetBody verifies the
// serialized guard fails closed: an unknown-length body whose
// GetBody copy cannot be read is rejected before sending, the
// provider receives nothing, and the original body is closed.
func TestTraceTransportUnknownSizeFailingGetBody(t *testing.T) {
	store := NewTraceStore()
	received := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received++
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ctx, ref := testTraceContext()
	original := &closeTracker{Reader: bytes.NewReader(bytes.Repeat([]byte("y"), 2<<20))}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, original)
	if err != nil {
		t.Fatalf("NewRequest() = %v", err)
	}
	req.ContentLength = -1
	req.GetBody = func() (io.ReadCloser, error) { return nil, errors.New("getbody boom") }
	_, err = NewTraceTransport(nil, store).RoundTrip(req)
	if !errors.Is(err, ErrRequestTooLarge) {
		t.Fatalf("RoundTrip() = %v, want ErrRequestTooLarge", err)
	}
	if received != 0 {
		t.Errorf("provider requests = %d, want 0", received)
	}
	if !original.closed {
		t.Errorf("original body Close was not called after rejection")
	}
	traces := store.List(ref.SessionID)
	if len(traces) != 1 || !traces[0].Failed || !traces[0].Unavailable {
		t.Errorf("traces = %+v, want one failed unavailable trace", traces)
	}
}

// TestTraceTransportReadErrorUnknownSizeFailsClosed verifies a body
// that yields partial data plus a read error with unknown length is
// rejected before sending: the size cannot be established, so the
// unverified stream never reaches the provider.
func TestTraceTransportReadErrorUnknownSizeFailsClosed(t *testing.T) {
	store := NewTraceStore()
	received := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received++
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ctx, ref := testTraceContext()
	body := &errorAfterReader{data: []byte("12345"), err: errors.New("boom: partial body")}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, body)
	if err != nil {
		t.Fatalf("NewRequest() = %v", err)
	}
	_, err = NewTraceTransport(nil, store).RoundTrip(req)
	if !errors.Is(err, ErrRequestTooLarge) {
		t.Fatalf("RoundTrip() = %v, want ErrRequestTooLarge", err)
	}
	if received != 0 {
		t.Errorf("provider requests = %d, want 0", received)
	}
	if !body.closed {
		t.Errorf("original body Close was not called after rejection")
	}
	traces := store.List(ref.SessionID)
	if len(traces) != 1 {
		t.Fatalf("traces = %d, want 1", len(traces))
	}
	if !traces[0].Unavailable || !traces[0].Failed {
		t.Errorf("trace = %+v, want unavailable and failed", traces[0])
	}
	if traces[0].RequestBody != nil {
		t.Errorf("trace body = %q, want nil when inspection failed", traces[0].RequestBody)
	}
}

// oneShotReader returns its data together with a fixed error on the
// first Read, so a single read can deliver more than the limit
// together with a non-EOF error.
type oneShotReader struct {
	data []byte
	err  error
}

func (r *oneShotReader) Read(p []byte) (int, error) {
	n := copy(p, r.data)
	return n, r.err
}

// TestReadBoundedOverflowWithError verifies a read that delivers
// more than the limit together with a non-EOF error reports
// overflow in addition to the error, so the caller rejects instead
// of treating it as a mere read failure.
func TestReadBoundedOverflowWithError(t *testing.T) {
	r := &oneShotReader{data: bytes.Repeat([]byte("q"), 11), err: errors.New("read boom")}
	got, overflow, err := readBounded(r, 10)
	if err == nil {
		t.Fatal("readBounded() error = nil, want the read error")
	}
	if len(got) != 11 {
		t.Errorf("read = %d bytes, want the 11 bytes read before the error", len(got))
	}
	if !overflow {
		t.Errorf("overflow = false, want true for a read past the limit")
	}
}

// TestTraceTransportRejectedBodyClosed verifies a rejected request
// closes the original body on both rejection paths: a known length
// over the bound, and an unknown length established over the bound
// through GetBody.
func TestTraceTransportRejectedBodyClosed(t *testing.T) {
	t.Run("known length", func(t *testing.T) {
		original := &closeTracker{Reader: strings.NewReader(strings.Repeat("x", 100))}
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://127.0.0.1:1/unused", original)
		if err != nil {
			t.Fatalf("NewRequest() = %v", err)
		}
		transport := &traceTransport{base: http.DefaultTransport, store: nil, maxBytes: 64, maxRequestBytes: 64}
		_, err = transport.RoundTrip(req)
		if !errors.Is(err, ErrRequestTooLarge) {
			t.Fatalf("RoundTrip() = %v, want ErrRequestTooLarge", err)
		}
		if !original.closed {
			t.Errorf("original body Close was not called after known-length rejection")
		}
	})

	t.Run("GetBody", func(t *testing.T) {
		original := &closeTracker{Reader: strings.NewReader(strings.Repeat("y", 100))}
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://127.0.0.1:1/unused", original)
		if err != nil {
			t.Fatalf("NewRequest() = %v", err)
		}
		req.ContentLength = -1
		transport := &traceTransport{base: http.DefaultTransport, store: nil, maxBytes: 64, maxRequestBytes: 64}
		_, err = transport.RoundTrip(req)
		if !errors.Is(err, ErrRequestTooLarge) {
			t.Fatalf("RoundTrip() = %v, want ErrRequestTooLarge", err)
		}
		if !original.closed {
			t.Errorf("original body Close was not called after GetBody rejection")
		}
	})
}

// TestTraceTransportRedactsEscapedSecret verifies a configured
// secret containing characters JSON escapes is redacted from the
// inspection-only copy: the secret appears in the serialized body
// only in its escaped form, which raw byte replacement misses.
func TestTraceTransportRedactsEscapedSecret(t *testing.T) {
	store := NewTraceStore()
	var received []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ctx, ref := testTraceContext()
	payload := `{"model":"test-model","messages":[{"role":"user","content":"my key is a\u003cb here"}]}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(payload))
	if err != nil {
		t.Fatalf("NewRequest() = %v", err)
	}
	transport := NewTraceTransport(nil, store, "a<b")
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip() = %v, want nil", err)
	}
	_ = resp.Body.Close()
	if string(received) != payload {
		t.Errorf("server received = %q, want the original bytes", received)
	}
	traces := store.List(ref.SessionID)
	if len(traces) != 1 {
		t.Fatalf("traces = %d, want 1", len(traces))
	}
	body := string(traces[0].RequestBody)
	if strings.Contains(body, "a<b") || strings.Contains(body, `a\u003cb`) {
		t.Errorf("trace body retains the escaped secret: %q", body)
	}
	if !strings.Contains(body, "[redacted]") {
		t.Errorf("trace body = %q, want the secret redacted", body)
	}
}

// TestTraceTransportRedactionExpansion verifies redaction that
// would expand the stored body past the trace cap marks the trace
// unavailable and retains no body, while the provider still
// receives the original bytes.
func TestTraceTransportRedactionExpansion(t *testing.T) {
	store := NewTraceStore()
	var received []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ctx, ref := testTraceContext()
	payload := `{"m":"aaaaaaaaaa"}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(payload))
	if err != nil {
		t.Fatalf("NewRequest() = %v", err)
	}
	transport := &traceTransport{base: http.DefaultTransport, store: store, maxBytes: 64, secrets: []string{"a"}}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip() = %v, want nil", err)
	}
	_ = resp.Body.Close()
	if string(received) != payload {
		t.Errorf("server received = %q, want the original bytes", received)
	}
	traces := store.List(ref.SessionID)
	if len(traces) != 1 {
		t.Fatalf("traces = %d, want 1", len(traces))
	}
	if !traces[0].Unavailable || traces[0].RequestBody != nil {
		t.Errorf("trace = %+v, want unavailable with no body", traces[0])
	}
}

// TestTraceStoreRecordOwnsBody verifies Record owns a copy of the
// body and enforces the per-record cap: later caller mutation cannot
// affect the stored trace, and a single record over MaxTraceBytes
// keeps its metadata but drops the body.
func TestTraceStoreRecordOwnsBody(t *testing.T) {
	store := NewTraceStore()
	owned := []byte("abcdef")
	store.Record("s", ContextTrace{SessionID: "s", Invocation: 1, RequestBody: owned})
	owned[0] = 'X'
	traces := store.List("s")
	if len(traces) != 1 || string(traces[0].RequestBody) != "abcdef" {
		t.Errorf("stored body = %q, want the unmutated copy", traces[0].RequestBody)
	}

	big := bytes.Repeat([]byte("z"), MaxTraceBytes+1)
	store.Record("s", ContextTrace{SessionID: "s", Invocation: 2, RequestBody: big})
	traces = store.List("s")
	if len(traces) != 2 {
		t.Fatalf("traces = %d, want 2", len(traces))
	}
	if traces[1].RequestBody != nil || !traces[1].Unavailable {
		t.Errorf("oversized record = %+v, want no body and unavailable", traces[1])
	}
	if traces[1].Invocation != 2 {
		t.Errorf("oversized record invocation = %d, want 2 (metadata retained)", traces[1].Invocation)
	}
}

// Redaction is by secret-bearing key as well as by configured
// secret value: a credential under a known key is removed even
// when its value was never configured as a secret, at any depth,
// including inside a nested serialized JSON string. A key that
// merely contains a secret word is not a credential.
func TestRedactSecretBearingKeys(t *testing.T) {
	transport := &traceTransport{maxBytes: MaxTraceBytes}
	cases := []struct {
		name       string
		secrets    []string
		body       string
		wantAbsent []string
		wantExact  string
	}{
		{
			name:       "top-level api key without configured secrets",
			body:       `{"model":"m","api_key":"sk-live-123"}`,
			wantAbsent: []string{"sk-live-123"},
		},
		{
			name:       "camelCase access token",
			body:       `{"accessToken":"tok-9"}`,
			wantAbsent: []string{"tok-9"},
		},
		{
			name:       "nested tool argument token",
			body:       `{"tool":{"arguments":{"token":"abc","query":"x"}}}`,
			wantAbsent: []string{"abc"},
		},
		{
			name:       "nested serialized json string",
			body:       `{"args":"{\"api_key\": \"sk-1\", \"x\": 1}"}`,
			wantAbsent: []string{"sk-1"},
		},
		{
			name:       "configured secret inside nested serialized json",
			secrets:    []string{"mykey"},
			body:       `{"args":"{\"q\": \"mykey\"}"}`,
			wantAbsent: []string{"mykey"},
		},
		{
			name:       "authorization header value as a key",
			body:       `{"headers":{"Authorization":"Bearer xyz"}}`,
			wantAbsent: []string{"xyz"},
		},
		{
			name:      "key merely containing a secret word is kept",
			body:      `{"tokenizer":"bpe","model":"m"}`,
			wantExact: `{"tokenizer":"bpe","model":"m"}`,
		},
		{
			name:      "unredacted body is byte-identical",
			body:      `{"model":"m","messages":[{"role":"user","content":"hi"}]}`,
			wantExact: `{"model":"m","messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name:      "json string value is not unwrapped",
			body:      `{"content":"\"hello\""}`,
			wantExact: `{"content":"\"hello\""}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := &traceTransport{maxBytes: MaxTraceBytes, secrets: tc.secrets}
			if tc.secrets == nil {
				tr = transport
			}
			out, ok := tr.redact([]byte(tc.body))
			if !ok {
				t.Fatalf("redact = false, want a safe copy")
			}
			if tc.wantExact != "" && string(out) != tc.wantExact {
				t.Fatalf("redact = %q, want exactly %q", out, tc.wantExact)
			}
			for _, absent := range tc.wantAbsent {
				if strings.Contains(string(out), absent) {
					t.Fatalf("redact = %q, want %q absent", out, absent)
				}
			}
			if len(tc.wantAbsent) > 0 && !strings.Contains(string(out), "[redacted]") {
				t.Fatalf("redact = %q, want the [redacted] marker", out)
			}
		})
	}
}

// RetainedBytes is the exact trace bytes retained for a session:
// the stored request bodies plus the encoded turn traces.
func TestTraceStoreRetainedBytes(t *testing.T) {
	store := NewTraceStore()
	if got := store.RetainedBytes("s-1"); got != 0 {
		t.Fatalf("RetainedBytes missing = %d, want 0", got)
	}
	body := []byte(`{"model":"m"}`)
	store.Record("s-1", ContextTrace{SessionID: "s-1", RunID: "r-1", Invocation: 1, CapturedAt: time.Now(), RequestBody: body, StatusCode: 200})
	turn := DialogueTurnTrace{SessionID: "s-1", RunID: "r-1", RevisionID: "rev-1", Sequence: 0, MatchedIDs: []string{"wb-1"}, Reasons: []MatchReason{{ID: "wb-1", Matched: true, Reason: "keyword"}}, ReasonTotal: 1}
	store.RecordTurn("s-1", turn)
	raw, err := json.Marshal(turn)
	if err != nil {
		t.Fatalf("marshal turn: %v", err)
	}
	want := int64(len(body)) + int64(len(raw))
	if got := store.RetainedBytes("s-1"); got != want {
		t.Fatalf("RetainedBytes = %d, want %d", got, want)
	}
	// Another session is accounted separately.
	store.Record("s-2", ContextTrace{SessionID: "s-2", RunID: "r-2", Invocation: 1, CapturedAt: time.Now(), RequestBody: body, StatusCode: 200})
	if got := store.RetainedBytes("s-2"); got != int64(len(body)) {
		t.Fatalf("RetainedBytes s-2 = %d, want %d", got, len(body))
	}
}

// A non-JSON body with no configured secrets passes through; with
// a configured secret it fails closed, like before.
func TestRedactNonJSONBody(t *testing.T) {
	body := []byte("not json at all")
	if out, ok := (&traceTransport{maxBytes: MaxTraceBytes}).redact(body); !ok || string(out) != string(body) {
		t.Fatalf("redact no secrets = (%q, %v), want the body unchanged", out, ok)
	}
	if _, ok := (&traceTransport{maxBytes: MaxTraceBytes, secrets: []string{"secret"}}).redact(body); ok {
		t.Fatal("redact with secrets = true, want fail closed for a non-JSON body")
	}
}

// A key that CONTAINS a configured secret substring is unsafe: the
// secret would survive redaction unchanged in the stored trace,
// because only values are replaced. The body fails closed to
// unavailable — renaming the key could collide with another key,
// so the trace is dropped instead. This is the key-name regression
// the task requires: the key is checked after JSON decoding, so an
// escaped key is caught too, and nested serialized JSON is checked
// at its own depth. A key that merely contains a fixed secret WORD
// (for example "tokenizer") is unaffected: that check is about
// configured secret VALUES, not words.
func TestRedactSecretBearingKeyNameIsUnavailable(t *testing.T) {
	cases := []struct {
		name    string
		secrets []string
		body    string
	}{
		{
			name:    "top-level key contains the configured secret",
			secrets: []string{"s3cr3t"},
			body:    `{"x-s3cr3t-y":"v","model":"m"}`,
		},
		{
			name:    "nested escaped key contains the configured secret",
			secrets: []string{"s3cr3t"},
			body:    `{"a":{"x-s` + `\u0033` + `cr3t":"v"}}`,
		},
		{
			name:    "nested serialized json key contains the configured secret",
			secrets: []string{"s3cr3t"},
			body:    `{"args":"{\"x-s3cr3t\": 1}"}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := &traceTransport{maxBytes: MaxTraceBytes, secrets: tc.secrets}
			if out, ok := tr.redact([]byte(tc.body)); ok {
				t.Fatalf("redact = (%q, true), want unavailable", out)
			}
		})
	}
}

// Nested serialized JSON decoding is bounded: a string that nests
// serialized JSON deeper than the cap fails closed, even with no
// configured secrets, so an adversarial body cannot force
// unbounded recursion on the inspection path.
func TestRedactDeepSerializedNestingIsUnavailable(t *testing.T) {
	inner := `{"q":1}`
	s := inner
	for i := 0; i < 10; i++ {
		b, err := json.Marshal(map[string]any{"a": s})
		if err != nil {
			t.Fatalf("marshal level %d: %v", i, err)
		}
		s = string(b)
	}
	tr := &traceTransport{maxBytes: MaxTraceBytes}
	if out, ok := tr.redact([]byte(s)); ok {
		t.Fatalf("redact deep nesting = (%q, true), want unavailable", out)
	}
	// Shallow nesting still redacts normally.
	shallow := `{"args":"{\"api_key\": \"sk-1\", \"x\": 1}"}`
	out, ok := tr.redact([]byte(shallow))
	if !ok || strings.Contains(string(out), "sk-1") {
		t.Fatalf("redact shallow = (%q, %v), want the secret redacted", out, ok)
	}
}

// End to end: a secret-bearing key in the request body never
// reaches the stored trace — the trace is unavailable with no
// body — while the provider receives the original bytes.
func TestTraceTransportSecretBearingKeyIsUnavailable(t *testing.T) {
	store := NewTraceStore()
	var received []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ctx, ref := testTraceContext()
	payload := `{"model":"test-model","x-s3cr3t-y":"v"}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(payload))
	if err != nil {
		t.Fatalf("NewRequest() = %v", err)
	}
	resp, err := NewTraceTransport(nil, store, "s3cr3t").RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip() = %v, want nil", err)
	}
	_ = resp.Body.Close()
	if string(received) != payload {
		t.Errorf("server received = %q, want the original bytes", received)
	}
	traces := store.List(ref.SessionID)
	if len(traces) != 1 {
		t.Fatalf("traces = %d, want 1", len(traces))
	}
	if !traces[0].Unavailable || traces[0].RequestBody != nil {
		t.Errorf("trace = (unavailable=%v, body=%q), want unavailable with no body", traces[0].Unavailable, traces[0].RequestBody)
	}
}

// End to end: a secret-bearing key inside a nested serialized tool
// argument never reaches the stored trace, even with no configured
// secrets, while the provider receives the original bytes.
func TestTraceTransportRedactsNestedSecretKey(t *testing.T) {
	store := NewTraceStore()
	var received []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ctx, ref := testTraceContext()
	payload := `{"model":"test-model","messages":[{"role":"user","content":"{\"api_key\": \"sk-nested\", \"q\": 1}"}]}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(payload))
	if err != nil {
		t.Fatalf("NewRequest() = %v", err)
	}
	resp, err := NewTraceTransport(nil, store).RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip() = %v, want nil", err)
	}
	_ = resp.Body.Close()
	if string(received) != payload {
		t.Errorf("server received = %q, want the original bytes", received)
	}
	traces := store.List(ref.SessionID)
	if len(traces) != 1 {
		t.Fatalf("traces = %d, want 1", len(traces))
	}
	if strings.Contains(string(traces[0].RequestBody), "sk-nested") {
		t.Errorf("trace body retains the nested secret: %q", traces[0].RequestBody)
	}
	if !strings.Contains(string(traces[0].RequestBody), "[redacted]") {
		t.Errorf("trace body = %q, want the nested secret redacted", traces[0].RequestBody)
	}
}

// A number outside float64 range inside a nested serialized field
// must not fail the inspection open: a plain Unmarshal into any
// errors on 1e400, and the literal-replacement fallback misses an
// escaped secret key, so the original body would survive with the
// secret-bearing key. Nested objects and arrays are inspected with
// the same UseNumber single-value decoder as the outer payload; a
// syntactically valid nested value that cannot be inspected is
// unavailable. Ordinary valid numeric JSON keeps its bytes.
func TestRedactNestedOutOfRangeNumberIsUnavailable(t *testing.T) {
	cases := []struct {
		name     string
		secrets  []string
		body     string
		wantOK   bool
		wantBody string // when wantOK, the exact bytes redact must return
	}{
		{
			name:    "nested serialized field with out-of-range number and escaped secret key",
			secrets: []string{"secret"},
			body:    `{"args":"{\"n\":1e400,\"\\u0073ecret\":\"value\"}"}`,
			wantOK:  false,
		},
		{
			name:   "nested serialized duplicates with an out-of-range number",
			body:   `{"args":"{\"n\":1e400,\"k\":\"a\",\"k\":\"b\"}"}`,
			wantOK: false,
		},
		{
			name:    "nested serialized array with out-of-range number and escaped secret key",
			secrets: []string{"secret"},
			body:    `{"args":"[1e400, {\"\\u0073ecret\":\"value\"}]"}`,
			wantOK:  false,
		},
		{
			name:     "ordinary valid numeric JSON keeps its bytes",
			body:     `{"args":"{\"n\":1e400,\"q\":1}"}`,
			wantOK:   true,
			wantBody: `{"args":"{\"n\":1e400,\"q\":1}"}`,
		},
		{
			name:    "top-level out-of-range number with escaped secret key",
			secrets: []string{"secret"},
			body:    `{"n":1e400,"\u0073ecret":"value"}`,
			wantOK:  false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := &traceTransport{maxBytes: MaxTraceBytes, secrets: tc.secrets}
			out, ok := tr.redact([]byte(tc.body))
			if ok != tc.wantOK {
				t.Fatalf("redact = (%q, %v), want ok = %v", out, ok, tc.wantOK)
			}
			if tc.wantOK && string(out) != tc.wantBody {
				t.Fatalf("redact = %q, want the original bytes %q", out, tc.wantBody)
			}
		})
	}
}

// End to end: a nested serialized field with an out-of-range
// number and an escaped secret key is unavailable, while the
// provider still receives the original bytes.
func TestTraceTransportNestedOutOfRangeNumberIsUnavailable(t *testing.T) {
	store := NewTraceStore()
	var received []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ctx, ref := testTraceContext()
	payload := `{"model":"test-model","messages":[{"role":"user","content":"{\"n\": 1e400, \"\\u0073ecret\": \"value\"}"}]}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(payload))
	if err != nil {
		t.Fatalf("NewRequest() = %v", err)
	}
	resp, err := NewTraceTransport(nil, store, "secret").RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip() = %v, want nil", err)
	}
	_ = resp.Body.Close()
	if string(received) != payload {
		t.Errorf("server received = %q, want the original bytes", received)
	}
	traces := store.List(ref.SessionID)
	if len(traces) != 1 {
		t.Fatalf("traces = %d, want 1", len(traces))
	}
	if !traces[0].Unavailable || traces[0].RequestBody != nil {
		t.Errorf("trace = (unavailable=%v, body=%q), want unavailable with no body", traces[0].Unavailable, traces[0].RequestBody)
	}
}

// Duplicate JSON keys are ambiguous: decoding keeps only the last
// value, so a secret in a discarded first value would survive
// redaction unchanged in the original bytes. Every inspected JSON
// object — top-level and nested serialized fields — rejects
// duplicate keys before decode, and the trace is unavailable.
// The review's case: a nested serialized object with duplicate k,
// the first value an escaped configured secret, the second safe.
func TestRedactDuplicateKeysAreUnavailable(t *testing.T) {
	cases := []struct {
		name    string
		secrets []string
		body    string
	}{
		{
			name:    "nested serialized duplicate, first value an escaped configured secret",
			secrets: []string{"secret"},
			body:    `{"args":"{\"k\":\"\\u0073ecret\",\"k\":\"safe\"}"}`,
		},
		{
			name: "nested serialized duplicate without a secret",
			body: `{"args":"{\"k\":\"a\",\"k\":\"b\"}"}`,
		},
		{
			name:    "top-level duplicate, first value the configured secret",
			secrets: []string{"secret"},
			body:    `{"k":"secret","k":"safe"}`,
		},
		{
			name: "top-level duplicate without a secret",
			body: `{"k":"a","k":"b"}`,
		},
		{
			name:    "duplicate key inside an array element",
			secrets: []string{"secret"},
			body:    `{"items":[{"k":"secret","k":"safe"}]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := &traceTransport{maxBytes: MaxTraceBytes, secrets: tc.secrets}
			if out, ok := tr.redact([]byte(tc.body)); ok {
				t.Fatalf("redact = (%q, true), want unavailable: the duplicate key hides the first value", out)
			}
		})
	}
}
