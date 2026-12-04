package agent

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
			got, overflow := readBounded(strings.NewReader(tc.input), tc.limit)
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
	buf, overflow := readBounded(strings.NewReader(orig), 4)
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
