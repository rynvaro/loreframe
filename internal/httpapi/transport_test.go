package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rynvaro/loreframe/internal/work"
)

// TestHostGuard covers the same-origin/Host protection for writes
// and reads. Host enforcement applies at the Handler boundary for
// every route, so a forbidden Host is rejected on reads too; Origin
// validation applies to mutations only, so a foreign Origin on a
// read from an allowed Host is irrelevant.
func TestHostGuard(t *testing.T) {
	ts := newTestServerWithCatalog(t, "../../assets/catalog.json", []string{"127.0.0.1:8080", "localhost:8080"})

	call := func(method, path, host, origin string) (int, []byte) {
		req := httptest.NewRequest(method, path, strings.NewReader(`{"requestId":"g1","title":"T","character":{"name":"Mira","persona":"P"},"opening":"Hi."}`))
		req.Host = host
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		ts.handler.ServeHTTP(rec, req)
		return rec.Code, rec.Body.Bytes()
	}

	// Allowed host, no Origin (non-browser client): allowed.
	if code, _ := call(http.MethodPost, "/api/works", "127.0.0.1:8080", ""); code != http.StatusCreated {
		t.Errorf("allowed host: status = %d, want 201", code)
	}
	// Allowed host via localhost: allowed.
	if code, _ := call(http.MethodPost, "/api/works", "localhost:8080", ""); code != http.StatusCreated {
		t.Errorf("localhost host: status = %d, want 201", code)
	}
	// Foreign host: 403 forbidden.
	if code, data := call(http.MethodPost, "/api/works", "evil.example:8080", ""); code != http.StatusForbidden {
		t.Errorf("foreign host: status = %d, want 403", code)
	} else if got := decodeError(t, data); got.Error.Code != "forbidden" {
		t.Errorf("foreign host: code = %s, want forbidden", got.Error.Code)
	}
	// Allowed host but foreign Origin: 403.
	if code, _ := call(http.MethodPost, "/api/works", "127.0.0.1:8080", "https://evil.example"); code != http.StatusForbidden {
		t.Errorf("foreign origin: status = %d, want 403", code)
	}
	// Matching Origin: allowed.
	if code, _ := call(http.MethodPost, "/api/works", "127.0.0.1:8080", "http://127.0.0.1:8080"); code != http.StatusCreated {
		t.Errorf("matching origin: status = %d, want 201", code)
	}
	// Unparsable Origin: 403 (fail closed).
	if code, _ := call(http.MethodPost, "/api/works", "127.0.0.1:8080", "://bad"); code != http.StatusForbidden {
		t.Errorf("bad origin: status = %d, want 403", code)
	}
	// GET with a foreign Host is a read from an untrusted origin:
	// rejected at the Handler boundary, even with a matching Origin.
	req := httptest.NewRequest(http.MethodGet, "/api/capabilities", nil)
	req.Host = "evil.example:8080"
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	ts.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("GET with foreign host: status = %d, want 403", rec.Code)
	}
	// GET with a foreign Origin from an allowed Host is a read:
	// Origin validation applies to mutations only.
	req = httptest.NewRequest(http.MethodGet, "/api/capabilities", nil)
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	ts.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("GET with foreign origin: status = %d, want 200", rec.Code)
	}
}

// TestAllowedHostsFor covers the bind-address derivation: loopback
// binds (including IPv6) accept all three loopback Host spellings,
// while wildcard, named and malformed binds are rejected instead of
// silently yielding no Host restriction.
func TestAllowedHostsFor(t *testing.T) {
	want := []string{"127.0.0.1:8080", "localhost:8080", "[::1]:8080"}
	for _, addr := range []string{"127.0.0.1:8080", "localhost:8080", "[::1]:8080"} {
		got, err := AllowedHostsFor(addr)
		if err != nil {
			t.Errorf("AllowedHostsFor(%q) = error %v, want %v", addr, err, want)
		} else if len(got) != len(want) {
			t.Errorf("AllowedHostsFor(%q) = %v, want %v", addr, got, want)
		} else {
			for i := range want {
				if got[i] != want[i] {
					t.Errorf("AllowedHostsFor(%q) = %v, want %v", addr, got, want)
					break
				}
			}
		}
	}
	if got, err := AllowedHostsFor("localhost:9000"); err != nil || len(got) != 3 || got[0] != "127.0.0.1:9000" {
		t.Errorf("localhost:9000 = %v, %v, want three loopback hosts on :9000", got, err)
	}
	for _, addr := range []string{"0.0.0.0:8080", "example.com:8080", "bad"} {
		if _, err := AllowedHostsFor(addr); err == nil {
			t.Errorf("AllowedHostsFor(%q) = nil error, want rejection", addr)
		}
	}
}

// TestBodyBounds proves oversize bodies are rejected with 413
// before any decoding runs.
func TestBodyBounds(t *testing.T) {
	ts := newTestServer(t)
	big := strings.Repeat("x", MaxRequestBodyBytes+1)
	status, data, _ := ts.do(t, http.MethodPost, "/api/works", big, nil)
	if status != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize body: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data); got.Error.Code != work.CodeRequestTooLarge {
		t.Errorf("code = %s, want request_too_large", got.Error.Code)
	}
}

// TestBodyBoundary proves a body of exactly MaxRequestBodyBytes is
// accepted by the transport cap (it may still fail later validation,
// but never with 413).
func TestBodyBoundary(t *testing.T) {
	ts := newTestServer(t)
	head := `{"requestId":"exact-1","title":"`
	tail := `","character":{"name":"M","persona":"P"},"opening":"Hi."}`
	padding := strings.Repeat("x", MaxRequestBodyBytes-len(head)-len(tail))
	body := head + padding + tail
	if len(body) != MaxRequestBodyBytes {
		t.Fatalf("test body = %d bytes, want %d", len(body), MaxRequestBodyBytes)
	}
	status, data, _ := ts.do(t, http.MethodPost, "/api/works", body, nil)
	if status == http.StatusRequestEntityTooLarge {
		t.Fatalf("exact-limit body: status = 413, body = %s", data)
	}
	// The huge title fails candidate validation instead.
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("exact-limit body: status = %d, body = %s, want 422", status, data)
	}
}

// TestMalformedBodies covers the 400 distinctions: malformed JSON,
// duplicate keys, trailing data and unknown envelope fields are all
// malformed_request or invalid_input, never a 500.
func TestMalformedBodies(t *testing.T) {
	ts := newTestServer(t)
	cases := []struct {
		name string
		body string
	}{
		{"not json", `{oops`},
		{"duplicate key", `{"requestId":"d1","requestId":"d1","title":"T","character":{"name":"M","persona":"P"},"opening":"Hi."}`},
		{"trailing data", `{"requestId":"d2","title":"T","character":{"name":"M","persona":"P"},"opening":"Hi."} garbage`},
		{"unknown field", `{"requestId":"d3","title":"T","character":{"name":"M","persona":"P"},"opening":"Hi.","nope":1}`},
		{"array body", `[1]`},
		{"empty body", ``},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, data, _ := ts.do(t, http.MethodPost, "/api/works", tc.body, nil)
			if status != http.StatusBadRequest {
				t.Fatalf("status = %d, body = %s", status, data)
			}
			got := decodeError(t, data)
			if got.Error.Code != work.CodeMalformedRequest && got.Error.Code != work.CodeInvalidInput {
				t.Errorf("code = %s, want malformed_request or invalid_input", got.Error.Code)
			}
			if tc.name == "duplicate key" && got.Error.Code != work.CodeMalformedRequest {
				t.Errorf("duplicate key: code = %s, want malformed_request", got.Error.Code)
			}
		})
	}
}

// TestRoutingErrors covers unknown routes (404 not_found) and
// wrong methods (405 with an Allow header).
func TestRoutingErrors(t *testing.T) {
	ts := newTestServer(t)
	status, data, _ := ts.do(t, http.MethodGet, "/nope", nil, nil)
	if status != http.StatusNotFound {
		t.Fatalf("unknown route: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data); got.Error.Code != "not_found" {
		t.Errorf("code = %s, want not_found", got.Error.Code)
	}
	status, data, h := ts.do(t, http.MethodDelete, "/api/works", nil, nil)
	if status != http.StatusMethodNotAllowed {
		t.Fatalf("wrong method: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data); got.Error.Code != "method_not_allowed" {
		t.Errorf("code = %s, want method_not_allowed", got.Error.Code)
	}
	if allow := h.Get("Allow"); allow != "GET, POST" {
		t.Errorf("Allow = %s, want GET, POST", allow)
	}
	// The health endpoint keeps its T01 shape.
	status, data, _ = ts.do(t, http.MethodGet, "/healthz", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("health: status = %d, body = %s", status, data)
	}
	var health map[string]string
	decodeJSON(t, data, &health)
	if health["status"] != "ok" {
		t.Errorf("health = %v, want ok", health)
	}
}

// TestResponseCap proves an over-bound response fails closed with a
// minimal 500 envelope and no partial body. The cap is lowered on
// the test server; the production default is MaxHTTPResponseBytes.
func TestResponseCap(t *testing.T) {
	ts := newTestServer(t)
	ts.server.maxResponseBytes = 10
	status, data, _ := ts.do(t, http.MethodGet, "/api/capabilities", nil, nil)
	if status != http.StatusInternalServerError {
		t.Fatalf("capped response: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data); got.Error.Code != work.CodeStorageFailed {
		t.Errorf("code = %s, want storage_failed", got.Error.Code)
	}
	// The fallback body is still valid JSON with no truncation.
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Errorf("fallback body is not valid JSON: %s", data)
	}
}

// TestLargeListResponse proves list pages stay bounded: with a
// lowered response cap the list endpoint fails closed instead of
// truncating, and with the real cap a full page of works is served.
func TestLargeListResponse(t *testing.T) {
	ts := newTestServer(t)
	for i := range 10 {
		ts.mustCreateWork(t, "big-list-"+string(rune('a'+i)), strings.Repeat("Title-", 20))
	}
	status, data, _ := ts.do(t, http.MethodGet, "/api/works?limit=10", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("full page: status = %d, body = %s", status, data)
	}
	var list listResponse[workSummary]
	decodeJSON(t, data, &list)
	if len(list.Items) != 10 {
		t.Errorf("items = %d, want 10", len(list.Items))
	}
	// The same page under a tiny cap fails closed, never truncated.
	ts.server.maxResponseBytes = 100
	status, data, _ = ts.do(t, http.MethodGet, "/api/works?limit=10", nil, nil)
	if status != http.StatusInternalServerError {
		t.Fatalf("capped list: status = %d, body = %s", status, data)
	}
}
