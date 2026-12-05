package httpapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rynvaro/loreframe/internal/player"
	"github.com/rynvaro/loreframe/internal/work"
)

// Review #38 reproduction and regression tests. Each test asserts the
// fixed behavior: it failed against the pre-review code and guards
// the fix afterwards.

// TestStrictDecoderCaseVariants covers finding 1: the strict DTO
// decoder must reject case-variant aliases and duplicate semantic
// fields at every object level, and must reject null/non-object
// envelopes and present-but-empty/null cross-kind fields. A rejected
// create must not consume its request ID.
func TestStrictDecoderCaseVariants(t *testing.T) {
	ts := newTestServer(t)

	validCreate := `{"requestId":"REQ","title":"T","character":{"name":"Mira","persona":"P"},"opening":"Hi."}`
	must400 := func(t *testing.T, name, body, wantCode string) {
		t.Helper()
		status, data, _ := ts.do(t, http.MethodPost, "/api/works", body, nil)
		if status != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, body = %s, want 400", name, status, data)
		}
		if got := decodeError(t, data); got.Error.Code != wantCode {
			t.Errorf("%s: code = %s, want %s (body %s)", name, got.Error.Code, wantCode, data)
		}
	}

	// Case-variant aliases: both spellings present, lone variant,
	// and a nested variant inside character.
	must400(t, "both requestId spellings",
		`{"requestId":"A","RequestId":"B","title":"T","character":{"name":"M","persona":"P"},"opening":"Hi."}`,
		work.CodeMalformedRequest)
	must400(t, "lone RequestId",
		`{"RequestId":"B","title":"T","character":{"name":"M","persona":"P"},"opening":"Hi."}`,
		work.CodeMalformedRequest)
	must400(t, "nested Name variant",
		`{"requestId":"c1","title":"T","character":{"Name":"M","persona":"P"},"opening":"Hi."}`,
		work.CodeMalformedRequest)
	must400(t, "nested avatarCatalogID variant",
		`{"requestId":"c2","title":"T","character":{"name":"M","persona":"P","avatarCatalogID":"x"},"opening":"Hi."}`,
		work.CodeMalformedRequest)

	// Null and non-object envelopes.
	must400(t, "null envelope", `null`, work.CodeMalformedRequest)
	must400(t, "array envelope", `[1]`, work.CodeMalformedRequest)
	must400(t, "string envelope", `"x"`, work.CodeMalformedRequest)
	must400(t, "number envelope", `123`, work.CodeMalformedRequest)

	// Null fields at the top level and nested.
	must400(t, "null character",
		`{"requestId":"c3","title":"T","character":null,"opening":"Hi."}`,
		work.CodeMalformedRequest)
	must400(t, "null character.name",
		`{"requestId":"c4","title":"T","character":{"name":null,"persona":"P"},"opening":"Hi."}`,
		work.CodeMalformedRequest)

	// A rejected create must not consume its request ID: the same
	// ID works afterwards.
	must400(t, "rejected create",
		`{"requestId":"case-1","RequestId":"case-1-bad","title":"T","character":{"name":"M","persona":"P"},"opening":"Hi."}`,
		work.CodeMalformedRequest)
	status, data, _ := ts.do(t, http.MethodPost, "/api/works", strings.Replace(validCreate, `"REQ"`, `"case-1"`, 1), nil)
	if status != http.StatusCreated {
		t.Fatalf("valid create after rejection: status = %d, body = %s, want 201 (ID must not be consumed)", status, data)
	}
}

// TestStrictDecoderPreviewSource covers finding 1 for the preview
// source object: nested case variants and present-but-empty/null
// cross-kind fields are rejected rather than treated as absent.
func TestStrictDecoderPreviewSource(t *testing.T) {
	ts := newTestServer(t)
	w, r1 := ts.mustCreateWork(t, "sps-base", "StrictPreview")

	must400 := func(t *testing.T, name, body, wantCode string) {
		t.Helper()
		status, data, _ := ts.do(t, http.MethodPost, "/api/works/"+w+"/preview", body, nil)
		if status != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, body = %s, want 400", name, status, data)
		}
		if got := decodeError(t, data); got.Error.Code != wantCode {
			t.Errorf("%s: code = %s, want %s (body %s)", name, got.Error.Code, wantCode, data)
		}
	}

	// Nested case variant inside source.
	must400(t, "source RevisionId variant",
		`{"source":{"kind":"revision","RevisionId":"`+r1+`"}}`, work.CodeMalformedRequest)
	must400(t, "source Kind variant",
		`{"source":{"Kind":"revision","revisionId":"`+r1+`"}}`, work.CodeMalformedRequest)

	// Present-but-empty cross-kind fields: presence alone rejects,
	// even though the value looks absent.
	must400(t, "revision with empty baseRevisionId",
		`{"source":{"kind":"revision","revisionId":"`+r1+`","baseRevisionId":""}}`, work.CodeInvalidInput)
	must400(t, "revision with empty operations",
		`{"source":{"kind":"revision","revisionId":"`+r1+`","operations":[]}}`, work.CodeInvalidInput)
	must400(t, "manual with empty revisionId",
		`{"source":{"kind":"manual","baseRevisionId":"`+r1+`","operations":[],"revisionId":""}}`, work.CodeInvalidInput)
	must400(t, "proposal with empty baseRevisionId",
		`{"source":{"kind":"proposal","proposalId":"p","baseRevisionId":""}}`, work.CodeInvalidInput)

	// Present-but-null cross-kind fields.
	must400(t, "revision with null operations",
		`{"source":{"kind":"revision","revisionId":"`+r1+`","operations":null}}`, work.CodeMalformedRequest)
	must400(t, "revision with null baseRevisionId",
		`{"source":{"kind":"revision","revisionId":"`+r1+`","baseRevisionId":null}}`, work.CodeMalformedRequest)

	// Null source and null envelope.
	must400(t, "null source", `{"source":null}`, work.CodeMalformedRequest)
	must400(t, "null preview envelope", `null`, work.CodeMalformedRequest)
}

// TestPreviewRevisionIDWire covers finding 2 at the byte level: an
// unsaved preview must omit revisionId from the PageView entirely
// (no "revisionId":""), while a saved-revision preview carries it.
func TestPreviewRevisionIDWire(t *testing.T) {
	ts := newTestServer(t)
	w, r1 := ts.mustCreateWork(t, "prw-1", "Wire")
	r2 := ts.mustManualSave(t, w, r1, "prw-rich", richOps)

	status, data, _ := ts.do(t, http.MethodPost, "/api/works/"+w+"/preview",
		`{"source":{"kind":"revision","revisionId":"`+r2+`"}}`, nil)
	if status != http.StatusOK {
		t.Fatalf("revision preview: status = %d, body = %s", status, data)
	}
	if !strings.Contains(string(data), `"revisionId":"`+r2+`"`) {
		t.Errorf("revision preview body lacks revisionId %q: %s", r2, data)
	}

	charID := chatCharacterID(t, ts, w, r2)
	ops := `[{"op":"upsert_page","id":"chat","page":{"title":"Manual Page Title","layout":{"kind":"chat","characterId":"` + charID + `"}}}]`
	status, data, _ = ts.do(t, http.MethodPost, "/api/works/"+w+"/preview",
		`{"source":{"kind":"manual","baseRevisionId":"`+r2+`","operations":`+ops+`}}`, nil)
	if status != http.StatusOK {
		t.Fatalf("manual preview: status = %d, body = %s", status, data)
	}
	if strings.Contains(string(data), `"revisionId":""`) {
		t.Errorf("manual preview body emits empty revisionId: %s", data)
	}
	if !strings.Contains(string(data), `"kind":"manual"`) || !strings.Contains(string(data), `"baseRevisionId":"`+r2+`"`) {
		t.Errorf("manual preview body lacks source identity: %s", data)
	}
}

// TestPreviewFixtures covers finding 2 at the byte level: the three
// preview sources produce exactly the golden response bytes in
// testdata (T11 consumes these fixtures in its renderer contract
// tests). IDs are random, so the live response is normalized to the
// fixtures' fixed placeholders before comparison; nothing else is
// normalized, so any wire change fails the test.
func TestPreviewFixtures(t *testing.T) {
	ts := newTestServer(t)
	w, r1 := ts.mustCreateWork(t, "fx-1", "Fixture")
	r2 := ts.mustManualSave(t, w, r1, "fx-rich", richOps)

	ops, err := work.DecodeOperations([]byte(richOps))
	if err != nil {
		t.Fatalf("decode rich ops: %v", err)
	}
	prop := mustSaveProposal(t, ts.svc, ts.catalog, w, r1, "fx-prop", "run-1", ops)

	charID := chatCharacterID(t, ts, w, r2)
	manualOps := `[{"op":"upsert_page","id":"chat","page":{"title":"Manual Page Title","layout":{"kind":"chat","characterId":"` + charID + `"}}}]`

	cases := []struct {
		name string
		body string
	}{
		{"preview-revision", `{"source":{"kind":"revision","revisionId":"` + r2 + `"}}`},
		{"preview-manual", `{"source":{"kind":"manual","baseRevisionId":"` + r2 + `","operations":` + manualOps + `}}`},
		{"preview-proposal", `{"source":{"kind":"proposal","proposalId":"` + prop.ID + `"}}`},
	}
	replacements := []struct{ old, new string }{
		{w, "work_00000000000000000000000000000000"},
		{r1, "rev_00000000000000000000000000000000"},
		{r2, "rev_11111111111111111111111111111111"},
		{prop.ID, "prop_00000000000000000000000000000000"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, data, _ := ts.do(t, http.MethodPost, "/api/works/"+w+"/preview", tc.body, nil)
			if status != http.StatusOK {
				t.Fatalf("status = %d, body = %s", status, data)
			}
			got := string(data)
			for _, r := range replacements {
				got = strings.ReplaceAll(got, r.old, r.new)
			}
			want, err := os.ReadFile(filepath.Join("testdata", tc.name+".json"))
			if err != nil {
				t.Fatalf("read fixture: %v", err)
			}
			if got != string(want) {
				t.Errorf("response bytes differ from fixture %s:\n got: %s\nwant: %s", tc.name+".json", got, want)
			}
		})
	}
}

// TestOriginGuardExact covers finding 3: the same-origin guard must
// match scheme+host+port exactly and reject serialized origins with
// userinfo, path, query, fragment, the null origin or multiple
// values. IPv6 loopback is a supported local host.
func TestOriginGuardExact(t *testing.T) {
	hosts := []string{"127.0.0.1:8080", "localhost:8080", "[::1]:8080"}
	ts := newTestServerWithCatalog(t, "../../assets/catalog.json", hosts)

	call := func(method, path, host string, origins ...string) int {
		req := httptest.NewRequest(method, path, strings.NewReader(`{"requestId":"g1","title":"T","character":{"name":"Mira","persona":"P"},"opening":"Hi."}`))
		req.Host = host
		for _, o := range origins {
			req.Header.Add("Origin", o)
		}
		rec := httptest.NewRecorder()
		ts.handler.ServeHTTP(rec, req)
		return rec.Code
	}

	// IPv6 loopback host and origin are allowed.
	if code := call(http.MethodPost, "/api/works", "[::1]:8080", "http://[::1]:8080"); code != http.StatusCreated {
		t.Errorf("IPv6 loopback: status = %d, want 201", code)
	}
	// Cross-scheme origin: https against an http host is rejected.
	if code := call(http.MethodPost, "/api/works", "127.0.0.1:8080", "https://127.0.0.1:8080"); code != http.StatusForbidden {
		t.Errorf("cross-scheme origin: status = %d, want 403", code)
	}
	// Origin with userinfo, path, query or fragment is rejected.
	for _, origin := range []string{
		"http://user@127.0.0.1:8080",
		"http://127.0.0.1:8080/evil",
		"http://127.0.0.1:8080?x=1",
		"http://127.0.0.1:8080#frag",
		"null",
	} {
		if code := call(http.MethodPost, "/api/works", "127.0.0.1:8080", origin); code != http.StatusForbidden {
			t.Errorf("origin %q: status = %d, want 403", origin, code)
		}
	}
	// Multiple Origin headers are rejected even when the first is
	// same-origin.
	if code := call(http.MethodPost, "/api/works", "127.0.0.1:8080", "http://127.0.0.1:8080", "https://evil.example"); code != http.StatusForbidden {
		t.Errorf("multiple origins: status = %d, want 403", code)
	}
	// Missing Origin (non-browser client) and a matching Origin stay
	// allowed.
	if code := call(http.MethodPost, "/api/works", "127.0.0.1:8080"); code != http.StatusCreated {
		t.Errorf("missing origin: status = %d, want 201", code)
	}
	if code := call(http.MethodPost, "/api/works", "127.0.0.1:8080", "http://127.0.0.1:8080"); code != http.StatusCreated {
		t.Errorf("matching origin: status = %d, want 201", code)
	}
}

// TestAllowedHostsForLoopback covers finding 3 at the policy level:
// IPv6 loopback is supported, while wildcard, named and malformed
// binds are rejected instead of silently yielding an unrestricted
// (nil) host list.
func TestAllowedHostsForLoopback(t *testing.T) {
	got, err := AllowedHostsFor("[::1]:8080")
	if err != nil {
		t.Fatalf("AllowedHostsFor([::1]:8080) = error %v", err)
	}
	if len(got) != 3 {
		t.Errorf("IPv6 loopback hosts = %v, want 3 loopback hosts", got)
	} else {
		want := map[string]bool{"127.0.0.1:8080": true, "localhost:8080": true, "[::1]:8080": true}
		for _, h := range got {
			if !want[h] {
				t.Errorf("IPv6 loopback hosts = %v, unexpected host %q", got, h)
			}
		}
	}
	for _, addr := range []string{"0.0.0.0:8080", "example.com:8080", "bad"} {
		if _, err := AllowedHostsFor(addr); err == nil {
			t.Errorf("AllowedHostsFor(%q) = nil error, want rejection", addr)
		}
	}
}

// TestCandidateTopCodeAllowlist covers finding 4: the candidate-phase
// envelope keeps only allowlisted candidate codes as its top code;
// any other first detail code falls back to invalid_work.
func TestCandidateTopCodeAllowlist(t *testing.T) {
	cases := []struct {
		code string
		want string
	}{
		{work.CodeInvalidReference, work.CodeInvalidReference},
		{work.CodeInvalidElement, work.CodeInvalidElement},
		{"action_not_allowed", "action_not_allowed"},
		{work.CodeCandidateTooLarge, work.CodeCandidateTooLarge},
		{work.CodeDiffTooLarge, work.CodeDiffTooLarge},
		{work.CodeInvalidWork, work.CodeInvalidWork},
		{work.CodeInvalidInput, work.CodeInvalidWork},
		{work.CodeInvalidType, work.CodeInvalidWork},
		{work.CodeInvalidGeometry, work.CodeInvalidWork},
		{work.CodeInvalidAsset, work.CodeInvalidWork},
		{work.CodeDuplicateKey, work.CodeInvalidWork},
		{work.CodeMalformedRequest, work.CodeInvalidWork},
	}
	for _, tc := range cases {
		got := mapError(&work.ValidationError{
			Phase:   work.PhaseCandidate,
			Details: []work.FieldError{{Path: "candidate", Code: tc.code, Message: "detail"}},
		})
		if got.status != http.StatusUnprocessableEntity || got.code != tc.want {
			t.Errorf("candidate detail %s: mapError = %d/%s, want 422/%s", tc.code, got.status, got.code, tc.want)
		}
	}
}

// TestMaxProposalDetailRetrievable covers finding 4: a proposal at
// the largest size the service can store — a near-maximum candidate
// with a full-rewrite diff and a large operation batch — must still
// be retrievable under the response cap, not a perpetual 500. The
// size is logged so a future bound change shows up here first.
func TestMaxProposalDetailRetrievable(t *testing.T) {
	ts := newTestServer(t)
	w, r1 := ts.mustCreateWork(t, "mpd-1", "MaxProposal")

	// Fill the base with 60 worldbook entries of 3800 characters
	// each: a candidate near MaxWorkBytes (256 KiB).
	r2 := ts.mustManualSave(t, w, r1, "mpd-fill", worldbookOps(60, "b", 3800))

	// Replace every entry's content: the candidate stays near the
	// maximum, the diff covers a full rewrite (before and after),
	// and the operation batch is large.
	prop := mustSaveProposal(t, ts.svc, ts.catalog, w, r2, "mpd-prop", "run-1",
		decodeOps(t, worldbookOps(60, "r", 3800)))

	status, data, _ := ts.do(t, http.MethodGet, "/api/proposals/"+prop.ID, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("max proposal detail: status = %d, body = %.200s", status, data)
	}
	if len(data) >= MaxHTTPResponseBytes {
		t.Errorf("max proposal detail = %d bytes, want under the %d byte cap", len(data), MaxHTTPResponseBytes)
	}
	t.Logf("max proposal detail = %d bytes (cap %d)", len(data), MaxHTTPResponseBytes)
}

// worldbookOps builds a raw operation batch of n
// upsert_worldbook_entry ops with distinct ids and content of size
// bytes each, all filled with the given byte.
func worldbookOps(n int, fill string, size int) string {
	var b strings.Builder
	b.WriteString("[")
	for i := range n {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"op":"upsert_worldbook_entry","id":"wb%03d","entry":{"enabled":true,"keywords":["kw%03d"],"content":%q}}`,
			i, i, strings.Repeat(fill, size))
	}
	b.WriteString("]")
	return b.String()
}

// decodeOps decodes a raw operation batch for service-level test
// setup.
func decodeOps(t *testing.T, raw string) []work.Operation {
	t.Helper()
	ops, err := work.DecodeOperations([]byte(raw))
	if err != nil {
		t.Fatalf("decode ops: %v", err)
	}
	return ops
}

// and malformed-JSON diagnostics must not echo unbounded
// attacker-controlled request text into the response.
func TestDuplicateKeyDiagnosticsCapped(t *testing.T) {
	ts := newTestServer(t)
	longKey := strings.Repeat("k", 5000)
	body := `{"requestId":"dup-1","` + longKey + `":"x","` + longKey + `":"y","title":"T","character":{"name":"M","persona":"P"},"opening":"Hi."}`
	status, data, _ := ts.do(t, http.MethodPost, "/api/works", body, nil)
	if status != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %.200s", status, data)
	}
	if strings.Contains(string(data), longKey) {
		t.Errorf("response echoes the %d-byte attacker key", len(longKey))
	}
	if got := decodeError(t, data); got.Error.Code != work.CodeMalformedRequest {
		t.Errorf("code = %s, want malformed_request", got.Error.Code)
	}
	if len(data) > 1024 {
		t.Errorf("error body = %d bytes, want a bounded diagnostic", len(data))
	}
}

// TestMapPlayerContextCodes covers the shared player codes from
// finding 4: context_too_large is 422, model_timeout is 504, and
// context_build_failed maps to 500 execution_failed with a safe
// diagnostic.
func TestMapPlayerContextCodes(t *testing.T) {
	cases := []struct {
		code       string
		wantStatus int
		wantCode   string
	}{
		{player.CodeContextTooLarge, http.StatusUnprocessableEntity, player.CodeContextTooLarge},
		{player.CodeModelTimeout, http.StatusGatewayTimeout, player.CodeModelTimeout},
		{player.CodeContextBuildFailed, http.StatusInternalServerError, player.CodeExecutionFailed},
	}
	for _, tc := range cases {
		got := mapError(&player.RuntimeError{Code: tc.code, Message: "test diagnostic with internal detail"})
		if got.status != tc.wantStatus || got.code != tc.wantCode {
			t.Errorf("mapError(%s) = %d/%s, want %d/%s", tc.code, got.status, got.code, tc.wantStatus, tc.wantCode)
		}
	}
	got := mapError(&player.RuntimeError{Code: player.CodeContextBuildFailed, Message: "matcher blew up: secret"})
	if strings.Contains(got.message, "secret") {
		t.Errorf("context_build_failed message = %q, want a fixed safe diagnostic", got.message)
	}
}
