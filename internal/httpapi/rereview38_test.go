package httpapi

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestHostGuardProtectsReads is the re-review regression for PR #38
// finding 1: Host validation must apply at the outer Handler
// boundary for every route, not only to writes. A forbidden Host
// must not read the work list or exact revision/proposal detail:
// absent CORS headers do not stop a same-origin DNS-rebinding read.
func TestHostGuardProtectsReads(t *testing.T) {
	hosts := []string{"127.0.0.1:8080", "localhost:8080", "[::1]:8080"}
	ts := newTestServerWithCatalog(t, "../../assets/catalog.json", hosts)

	call := func(method, path, host, body string, origins ...string) (int, []byte) {
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, path, reader)
		req.Host = host
		for _, o := range origins {
			req.Header.Add("Origin", o)
		}
		rec := httptest.NewRecorder()
		ts.handler.ServeHTTP(rec, req)
		return rec.Code, rec.Body.Bytes()
	}

	// Create a real work through the API on an allowed Host.
	status, data := call(http.MethodPost, "/api/works", "127.0.0.1:8080",
		`{"requestId":"r1","title":"SECRET-TITLE-XYZ","character":{"name":"Mira","persona":"PERSONA-SECRET-XYZ"},"opening":"Hi."}`)
	if status != http.StatusCreated {
		t.Fatalf("create work: status = %d, body = %s", status, data)
	}
	var created workResponse
	decodeJSON(t, data, &created)
	if created.WorkID == "" || created.RevisionID == "" {
		t.Fatalf("create work: empty IDs in %s", data)
	}

	// A forbidden Host must not read the work list, and the 403
	// must not leak authored data.
	status, data = call(http.MethodGet, "/api/works", "attacker.example:8080", "")
	if status != http.StatusForbidden {
		t.Errorf("GET /api/works forbidden host: status = %d, want 403", status)
	}
	if strings.Contains(string(data), "SECRET-TITLE-XYZ") || strings.Contains(string(data), "PERSONA-SECRET-XYZ") {
		t.Errorf("GET /api/works forbidden host: response leaks authored data: %s", data)
	}
	// ...or exact revision detail.
	status, data = call(http.MethodGet, "/api/works/"+created.WorkID+"/revisions/"+created.RevisionID, "attacker.example:8080", "")
	if status != http.StatusForbidden {
		t.Errorf("GET revision forbidden host: status = %d, want 403", status)
	}
	if strings.Contains(string(data), "SECRET-TITLE-XYZ") || strings.Contains(string(data), "PERSONA-SECRET-XYZ") {
		t.Errorf("GET revision forbidden host: response leaks authored data: %s", data)
	}

	// Allowed loopback reads still work, and a foreign Origin on a
	// read is irrelevant (Origin validation applies to mutations).
	status, _ = call(http.MethodGet, "/api/works", "127.0.0.1:8080", "")
	if status != http.StatusOK {
		t.Errorf("GET /api/works allowed host: status = %d, want 200", status)
	}
	status, _ = call(http.MethodGet, "/api/works/"+created.WorkID+"/revisions/"+created.RevisionID, "localhost:8080", "")
	if status != http.StatusOK {
		t.Errorf("GET revision allowed host: status = %d, want 200", status)
	}
	status, _ = call(http.MethodGet, "/api/works", "127.0.0.1:8080", "", "https://evil.example")
	if status != http.StatusOK {
		t.Errorf("GET with foreign origin: status = %d, want 200", status)
	}
	// A forbidden Host is rejected even with a matching Origin: the
	// Host check, not the Origin, decides reads.
	status, _ = call(http.MethodGet, "/api/works", "attacker.example:8080", "", "http://attacker.example:8080")
	if status != http.StatusForbidden {
		t.Errorf("GET forbidden host with matching origin: status = %d, want 403", status)
	}
}

// TestOriginPresentEmptyAndTrailingDelimiter covers the re-review
// guard details: a present-but-empty Origin is not a missing Origin
// and must be rejected, and a serialized origin with even an empty
// query/fragment delimiter (a trailing "?" or "#") is not an exact
// same-origin match.
func TestOriginPresentEmptyAndTrailingDelimiter(t *testing.T) {
	hosts := []string{"127.0.0.1:8080", "localhost:8080", "[::1]:8080"}
	ts := newTestServerWithCatalog(t, "../../assets/catalog.json", hosts)
	body := `{"requestId":"g1","title":"T","character":{"name":"Mira","persona":"P"},"opening":"Hi."}`

	call := func(setOrigin func(req *http.Request)) int {
		req := httptest.NewRequest(http.MethodPost, "/api/works", strings.NewReader(body))
		req.Host = "127.0.0.1:8080"
		if setOrigin != nil {
			setOrigin(req)
		}
		rec := httptest.NewRecorder()
		ts.handler.ServeHTTP(rec, req)
		return rec.Code
	}

	// Present-but-empty Origin: rejected, unlike a missing Origin.
	if code := call(func(req *http.Request) { req.Header["Origin"] = []string{""} }); code != http.StatusForbidden {
		t.Errorf("present empty origin: status = %d, want 403", code)
	}
	// Trailing query/fragment delimiters with nothing after them:
	// rejected, unlike an exact serialized origin.
	for _, origin := range []string{
		"http://127.0.0.1:8080?",
		"http://127.0.0.1:8080#",
		"http://127.0.0.1:8080/?",
	} {
		if code := call(func(req *http.Request) { req.Header.Set("Origin", origin) }); code != http.StatusForbidden {
			t.Errorf("origin %q: status = %d, want 403", origin, code)
		}
	}
	// The exact serialized origin and a missing Origin stay allowed.
	if code := call(func(req *http.Request) { req.Header.Set("Origin", "http://127.0.0.1:8080") }); code != http.StatusCreated {
		t.Errorf("matching origin: status = %d, want 201", code)
	}
	if code := call(nil); code != http.StatusCreated {
		t.Errorf("missing origin: status = %d, want 201", code)
	}
}

// TestAllowedHostsForEphemeralPort covers the re-review startup
// detail: an ephemeral port (:0) is a supported loopback bind for
// validation purposes. The final allowlist is derived from the
// bound listener's actual port (see TestRunRealSocketHostEnforcement),
// never from port 0.
func TestAllowedHostsForEphemeralPort(t *testing.T) {
	got, err := AllowedHostsFor("127.0.0.1:0")
	if err != nil {
		t.Fatalf("AllowedHostsFor(127.0.0.1:0) = error %v, want acceptance", err)
	}
	want := []string{"127.0.0.1:0", "localhost:0", "[::1]:0"}
	if len(got) != len(want) {
		t.Fatalf("AllowedHostsFor(127.0.0.1:0) = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("AllowedHostsFor(127.0.0.1:0) = %v, want %v", got, want)
		}
	}
}
