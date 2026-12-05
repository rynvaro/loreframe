package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/storage"
	"github.com/rynvaro/loreframe/internal/work"
)

// testServer is one live HTTP server over a temporary store and the
// real approved catalog. Host enforcement is off by default (nil
// allowed hosts); guard tests build their own server with explicit
// hosts and call the handler directly.
type testServer struct {
	t       *testing.T
	server  *Server
	handler http.Handler
	live    *httptest.Server
	client  *http.Client
	svc     *work.WorkService
	store   *storage.Store
	catalog *assets.Catalog
}

func newTestServer(t *testing.T) *testServer {
	t.Helper()
	return newTestServerWithCatalog(t, filepath.Join("..", "..", "assets", "catalog.json"), nil)
}

func newTestServerWithCatalog(t *testing.T, catalogPath string, allowedHosts []string) *testServer {
	t.Helper()
	cat, err := assets.Load(catalogPath)
	if err != nil {
		t.Fatalf("load test catalog: %v", err)
	}
	store, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"), storage.WithCatalog(cat))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc, err := work.NewWorkService(store, cat)
	if err != nil {
		t.Fatalf("create test work service: %v", err)
	}
	srv := NewServer(svc, cat, store.DB(), allowedHosts)
	live := httptest.NewServer(srv.Handler())
	t.Cleanup(live.Close)
	return &testServer{
		t:       t,
		server:  srv,
		handler: srv.Handler(),
		live:    live,
		client:  &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		svc:     svc,
		store:   store,
		catalog: cat,
	}
}

// do performs one live HTTP request. body may be nil (no body), a
// string (raw body) or any other value (JSON-encoded).
func (ts *testServer) do(t *testing.T, method, path string, body any, headers map[string]string) (int, []byte, http.Header) {
	t.Helper()
	var reader io.Reader
	switch b := body.(type) {
	case nil:
		reader = nil
	case string:
		reader = strings.NewReader(b)
	default:
		data, err := json.Marshal(b)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, ts.live.URL+path, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := ts.client.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp.StatusCode, data, resp.Header
}

// decodeJSON decodes a JSON response body into v.
func decodeJSON(t *testing.T, data []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatalf("decode response %s: %v", data, err)
	}
}

// decodeError decodes an error-envelope response body.
func decodeError(t *testing.T, data []byte) errorEnvelope {
	t.Helper()
	var e errorEnvelope
	decodeJSON(t, data, &e)
	if e.Error.Code == "" {
		t.Fatalf("response is not an error envelope: %s", data)
	}
	return e
}

// createWorkBody is the standard create-work request used by tests.
// The persona and opening texts are distinctive so leakage tests can
// search for them.
func createWorkBody(requestID, title string) map[string]any {
	return map[string]any{
		"requestId": requestID,
		"title":     title,
		"character": map[string]any{"name": "Mira", "persona": "PERSONA-SECRET-XYZ"},
		"opening":   "OPENING-TEXT-XYZ",
	}
}

// mustCreateWork creates a work through the API and returns its IDs.
func (ts *testServer) mustCreateWork(t *testing.T, requestID, title string) (string, string) {
	t.Helper()
	status, data, _ := ts.do(t, http.MethodPost, "/api/works", createWorkBody(requestID, title), nil)
	if status != http.StatusCreated {
		t.Fatalf("create work: status = %d, body = %s", status, data)
	}
	var out workResponse
	decodeJSON(t, data, &out)
	if out.WorkID == "" || out.RevisionID == "" {
		t.Fatalf("create work: empty IDs in %s", data)
	}
	return out.WorkID, out.RevisionID
}

// mustManualSave applies one raw operation batch through the API and
// returns the new revision ID.
func (ts *testServer) mustManualSave(t *testing.T, workID, baseRev, requestID, ops string) string {
	t.Helper()
	body := `{"requestId":` + strconv.Quote(requestID) +
		`,"baseRevisionId":` + strconv.Quote(baseRev) +
		`,"operations":` + ops + `}`
	status, data, _ := ts.do(t, http.MethodPost, "/api/works/"+workID+"/revisions", body, nil)
	if status != http.StatusCreated {
		t.Fatalf("manual save: status = %d, body = %s", status, data)
	}
	var out revisionResponse
	decodeJSON(t, data, &out)
	return out.RevisionID
}

// mustSaveProposal persists a proposal through the service (the API
// has no creator-message route; T08 owns that) and returns it.
func mustSaveProposal(t *testing.T, svc *work.WorkService, cat *assets.Catalog, workID, baseRev, requestID, runID string, ops []work.Operation) *work.Proposal {
	t.Helper()
	base, err := svc.Revision(context.Background(), workID, baseRev)
	if err != nil {
		t.Fatalf("load base revision: %v", err)
	}
	cand, err := work.ApplyBatch(base.Definition, ops, cat)
	if err != nil {
		t.Fatalf("apply batch: %v", err)
	}
	prop, err := svc.SaveProposal(context.Background(), work.SaveProposalInput{
		WorkID:          workID,
		BaseRevisionID:  baseRev,
		Operations:      ops,
		Candidate:       cand,
		CreatorInput:    "test creator input",
		SourceSessionID: "sess-test",
		SourceRunID:     runID,
		RequestID:       requestID,
	})
	if err != nil {
		t.Fatalf("save proposal: %v", err)
	}
	return prop
}

// setTitleOp is the raw JSON for one set_title operation.
func setTitleOp(title string) string {
	return `{"op":"set_title","title":` + strconv.Quote(title) + `}`
}
