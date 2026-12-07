package httpapi

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/rynvaro/loreframe/internal/work"
)

// TestCreateWork covers the happy path, replay, conflict and
// validation of POST /api/works.
func TestCreateWork(t *testing.T) {
	ts := newTestServer(t)

	t.Run("happy path", func(t *testing.T) {
		status, data, _ := ts.do(t, http.MethodPost, "/api/works", createWorkBody("req-1", "Bookshop"), nil)
		if status != http.StatusCreated {
			t.Fatalf("status = %d, body = %s", status, data)
		}
		var out workResponse
		decodeJSON(t, data, &out)
		if out.WorkID == "" || out.RevisionID == "" {
			t.Errorf("response = %+v, want IDs", out)
		}
		// The created work is fetchable.
		status, data, _ = ts.do(t, http.MethodGet, "/api/works/"+out.WorkID, nil, nil)
		if status != http.StatusOK {
			t.Fatalf("get created work: status = %d, body = %s", status, data)
		}
		var got workSummary
		decodeJSON(t, data, &got)
		if got.HeadRevisionID != out.RevisionID || got.Title != "Bookshop" {
			t.Errorf("get = %+v, want head %s title Bookshop", got, out.RevisionID)
		}
	})

	t.Run("replay returns the same work", func(t *testing.T) {
		w1, r1 := ts.mustCreateWork(t, "req-replay", "First")
		status, data, _ := ts.do(t, http.MethodPost, "/api/works", createWorkBody("req-replay", "First"), nil)
		if status != http.StatusCreated {
			t.Fatalf("replay: status = %d, body = %s", status, data)
		}
		var out workResponse
		decodeJSON(t, data, &out)
		if out.WorkID != w1 || out.RevisionID != r1 {
			t.Errorf("replay = %s/%s, want %s/%s", out.WorkID, out.RevisionID, w1, r1)
		}
	})

	t.Run("same requestId different body conflicts", func(t *testing.T) {
		ts.mustCreateWork(t, "req-conflict", "Original")
		status, data, _ := ts.do(t, http.MethodPost, "/api/works", createWorkBody("req-conflict", "Different"), nil)
		if status != http.StatusConflict {
			t.Fatalf("conflict: status = %d, body = %s", status, data)
		}
		if got := decodeError(t, data); got.Error.Code != work.CodeIdempotencyConflict {
			t.Errorf("code = %s, want idempotency_conflict", got.Error.Code)
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		cases := []struct {
			name string
			body string
		}{
			{"missing title", `{"requestId":"v1","character":{"name":"Mira","persona":"P"},"opening":"Hi."}`},
			{"missing requestId", `{"title":"T","character":{"name":"Mira","persona":"P"},"opening":"Hi."}`},
			{"missing character", `{"requestId":"v2","title":"T","opening":"Hi."}`},
			{"missing opening", `{"requestId":"v3","title":"T","character":{"name":"Mira","persona":"P"}}`},
			{"unknown field", `{"requestId":"v4","title":"T","character":{"name":"Mira","persona":"P"},"opening":"Hi.","extra":1}`},
			{"trailing data", `{"requestId":"v5","title":"T","character":{"name":"Mira","persona":"P"},"opening":"Hi."} {}`},
			{"duplicate key", `{"requestId":"v6","requestId":"v6","title":"T","character":{"name":"Mira","persona":"P"},"opening":"Hi."}`},
			{"empty body", ``},
			{"not an object", `[1,2]`},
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
			})
		}
	})
}

// TestCreateWorkConcurrent verifies duplicate concurrent creates
// resolve to one identity with no idempotency_conflict.
func TestCreateWorkConcurrent(t *testing.T) {
	ts := newTestServer(t)
	const n = 16
	var wg sync.WaitGroup
	ids := make([]string, n)
	codes := make([]int, n)
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			status, data, _ := ts.do(t, http.MethodPost, "/api/works", createWorkBody("req-conc", "Concurrent"), nil)
			codes[i] = status
			if status == http.StatusCreated {
				var out workResponse
				decodeJSON(t, data, &out)
				ids[i] = out.WorkID
			} else {
				t.Errorf("goroutine %d: status = %d, body = %s", i, status, data)
			}
		}(i)
	}
	wg.Wait()
	for i := 1; i < n; i++ {
		if ids[i] != ids[0] {
			t.Errorf("workId[%d] = %s, want %s", i, ids[i], ids[0])
		}
	}
}

// TestGetWorkNotFound covers unknown work and revision 404s.
func TestGetWorkNotFound(t *testing.T) {
	ts := newTestServer(t)
	w, r := ts.mustCreateWork(t, "nf-1", "NF")

	status, data, _ := ts.do(t, http.MethodGet, "/api/works/does-not-exist", nil, nil)
	if status != http.StatusNotFound {
		t.Fatalf("unknown work: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data); got.Error.Code != work.CodeWorkNotFound {
		t.Errorf("code = %s, want work_not_found", got.Error.Code)
	}

	status, data, _ = ts.do(t, http.MethodGet, "/api/works/"+w+"/revisions/does-not-exist", nil, nil)
	if status != http.StatusNotFound {
		t.Fatalf("unknown revision: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data); got.Error.Code != work.CodeRevisionNotFound {
		t.Errorf("code = %s, want revision_not_found", got.Error.Code)
	}

	// A revision of another work is not found under this work.
	w2, _ := ts.mustCreateWork(t, "nf-2", "Other")
	status, data, _ = ts.do(t, http.MethodGet, "/api/works/"+w2+"/revisions/"+r, nil, nil)
	if status != http.StatusNotFound {
		t.Fatalf("foreign revision: status = %d, body = %s", status, data)
	}
}

// TestListWorksPagination checks bounded pages and cursor continuity.
func TestListWorksPagination(t *testing.T) {
	ts := newTestServer(t)
	want := make(map[string]bool)
	for i := range 3 {
		w, _ := ts.mustCreateWork(t, "list-"+string(rune('a'+i)), "Work")
		want[w] = true
	}
	status, data, _ := ts.do(t, http.MethodGet, "/api/works?limit=2", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("page 1: status = %d, body = %s", status, data)
	}
	var p1 listResponse[workSummary]
	decodeJSON(t, data, &p1)
	if len(p1.Items) != 2 || p1.NextCursor == "" {
		t.Fatalf("page 1 = %+v, want 2 items and a cursor", p1)
	}
	status, data, _ = ts.do(t, http.MethodGet, "/api/works?limit=2&cursor="+p1.NextCursor, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("page 2: status = %d, body = %s", status, data)
	}
	var p2 listResponse[workSummary]
	decodeJSON(t, data, &p2)
	if len(p2.Items) != 1 || p2.NextCursor != "" {
		t.Fatalf("page 2 = %+v, want 1 item and no cursor", p2)
	}
	seen := map[string]bool{}
	for _, it := range append(p1.Items, p2.Items...) {
		if !want[it.WorkID] {
			t.Errorf("unexpected work %s", it.WorkID)
		}
		seen[it.WorkID] = true
	}
	if len(seen) != 3 {
		t.Errorf("seen %d works, want 3", len(seen))
	}
	// Default limit (no query) returns all three.
	status, data, _ = ts.do(t, http.MethodGet, "/api/works", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("default list: status = %d, body = %s", status, data)
	}
	var all listResponse[workSummary]
	decodeJSON(t, data, &all)
	if len(all.Items) != 3 {
		t.Errorf("default list = %d items, want 3", len(all.Items))
	}
	// Invalid limit and cursor are 400 invalid_input. A limit of 0
	// or above the max is clamped by the repository, not rejected.
	for _, q := range []string{"?limit=abc", "?cursor=!!!"} {
		status, data, _ := ts.do(t, http.MethodGet, "/api/works"+q, nil, nil)
		if status != http.StatusBadRequest {
			t.Fatalf("list %s: status = %d, body = %s", q, status, data)
		}
		if got := decodeError(t, data); got.Error.Code != work.CodeInvalidInput {
			t.Errorf("list %s: code = %s, want invalid_input", q, got.Error.Code)
		}
	}
}

// TestFailedAttemptDoesNotConsumeRequestID proves a validation
// failure does not reserve the request ID: the same ID succeeds
// afterwards for both create and manual save.
func TestFailedAttemptDoesNotConsumeRequestID(t *testing.T) {
	ts := newTestServer(t)

	status, data, _ := ts.do(t, http.MethodPost, "/api/works",
		`{"requestId":"reuse-1","character":{"name":"M","persona":"P"},"opening":"Hi."}`, nil)
	if status != http.StatusBadRequest {
		t.Fatalf("bad create: status = %d, body = %s", status, data)
	}
	w, _ := ts.mustCreateWork(t, "reuse-1", "Reused")
	if w == "" {
		t.Fatal("create with the reused requestId failed")
	}

	head := currentHead(t, ts, w)
	status, data, _ = ts.do(t, http.MethodPost, "/api/works/"+w+"/revisions",
		`{"requestId":"reuse-2","baseRevisionId":"`+head+`","operations":[{"op":"teleport"}]}`, nil)
	if status != http.StatusBadRequest {
		t.Fatalf("bad save: status = %d, body = %s", status, data)
	}
	r2 := ts.mustManualSave(t, w, head, "reuse-2", "["+setTitleOp("Reused Save")+"]")
	if r2 == "" {
		t.Fatal("manual save with the reused requestId failed")
	}
}

// TestListWorksLimitClamping proves out-of-range limits are clamped
// by the repository (0 to the default, above the max to the max)
// instead of rejected.
func TestListWorksLimitClamping(t *testing.T) {
	ts := newTestServer(t)
	for i := range 3 {
		ts.mustCreateWork(t, "clamp-"+string(rune('a'+i)), "Work")
	}
	for _, q := range []string{"?limit=0", "?limit=101"} {
		status, data, _ := ts.do(t, http.MethodGet, "/api/works"+q, nil, nil)
		if status != http.StatusOK {
			t.Fatalf("list %s: status = %d, body = %s", q, status, data)
		}
		var list listResponse[workSummary]
		decodeJSON(t, data, &list)
		if len(list.Items) != 3 {
			t.Errorf("list %s: %d items, want 3", q, len(list.Items))
		}
	}
}

// TestManualSave covers save, replay, stale base and operation
// validation of POST /api/works/{id}/revisions.
func TestManualSave(t *testing.T) {
	ts := newTestServer(t)
	w, r1 := ts.mustCreateWork(t, "ms-1", "Manual")

	t.Run("happy path", func(t *testing.T) {
		r2 := ts.mustManualSave(t, w, r1, "ms-1-save", "["+setTitleOp("Retitled")+"]")
		status, data, _ := ts.do(t, http.MethodGet, "/api/works/"+w, nil, nil)
		if status != http.StatusOK {
			t.Fatalf("get after save: status = %d, body = %s", status, data)
		}
		var got workSummary
		decodeJSON(t, data, &got)
		if got.HeadRevisionID != r2 || got.Title != "Retitled" {
			t.Errorf("head = %s title = %s, want %s Retitled", got.HeadRevisionID, got.Title, r2)
		}
	})

	t.Run("replay returns the same revision", func(t *testing.T) {
		r2 := ts.mustManualSave(t, w, r1, "ms-1-save", "["+setTitleOp("Retitled")+"]")
		status, data, _ := ts.do(t, http.MethodPost, "/api/works/"+w+"/revisions",
			`{"requestId":"ms-1-save","baseRevisionId":"`+r1+`","operations":[`+setTitleOp("Retitled")+`]}`, nil)
		if status != http.StatusCreated {
			t.Fatalf("replay: status = %d, body = %s", status, data)
		}
		var out revisionResponse
		decodeJSON(t, data, &out)
		if out.RevisionID != r2 {
			t.Errorf("replay revision = %s, want %s", out.RevisionID, r2)
		}
	})

	t.Run("stale base conflicts with head context", func(t *testing.T) {
		// Head is now r2 (from the happy path); saving on r1 is stale.
		status, data, _ := ts.do(t, http.MethodGet, "/api/works/"+w, nil, nil)
		var got workSummary
		decodeJSON(t, data, &got)
		status, data, _ = ts.do(t, http.MethodPost, "/api/works/"+w+"/revisions",
			`{"requestId":"ms-stale","baseRevisionId":"`+r1+`","operations":[`+setTitleOp("Stale")+`]}`, nil)
		if status != http.StatusConflict {
			t.Fatalf("stale: status = %d, body = %s", status, data)
		}
		e := decodeError(t, data)
		if e.Error.Code != work.CodeStaleRevision {
			t.Errorf("code = %s, want stale_revision", e.Error.Code)
		}
		// A stale attempt creates no revision: the count stays at two.
		status, data, _ = ts.do(t, http.MethodGet, "/api/works/"+w+"/revisions?limit=100", nil, nil)
		if status != http.StatusOK {
			t.Fatalf("list after stale save: status = %d, body = %s", status, data)
		}
		var revs listResponse[revisionSummary]
		decodeJSON(t, data, &revs)
		if len(revs.Items) != 2 {
			t.Errorf("revisions after stale save = %d, want 2", len(revs.Items))
		}
	})

	t.Run("operation phase errors are 400", func(t *testing.T) {
		head := currentHead(t, ts, w)
		cases := []struct {
			name     string
			ops      string
			wantCode string
		}{
			{"unknown op", `[{"op":"teleport","title":"X"}]`, work.CodeInvalidInput},
			{"empty batch", `[]`, work.CodeInvalidInput},
			{"too many ops", "[" + strings.Repeat(`{"op":"set_title","title":"X"},`, 64) + `{"op":"set_title","title":"X"}]`, work.CodeInvalidInput},
			// A duplicate key is a JSON-shape rejection, so it maps
			// to malformed_request, still a 400.
			{"duplicate key in op", `[{"op":"set_title","title":"A","title":"B"}]`, work.CodeMalformedRequest},
			{"missing operations field", ``, work.CodeInvalidInput},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				body := `{"requestId":"ms-op-` + tc.name + `","baseRevisionId":"` + head + `"`
				if tc.ops != "" {
					body += `,"operations":` + tc.ops
				}
				body += `}`
				status, data, _ := ts.do(t, http.MethodPost, "/api/works/"+w+"/revisions", body, nil)
				if status != http.StatusBadRequest {
					t.Fatalf("status = %d, body = %s", status, data)
				}
				if got := decodeError(t, data); got.Error.Code != tc.wantCode {
					t.Errorf("code = %s, want %s", got.Error.Code, tc.wantCode)
				}
			})
		}
	})

	t.Run("candidate phase error is 422", func(t *testing.T) {
		head := currentHead(t, ts, w)
		// An element referencing an action that does not exist is a
		// candidate-level dangling reference.
		ops := `[{"op":"upsert_element","pageId":"chat","element":{"id":"btn","kind":"button","label":"Go","actionId":"no-such-action"}}]`
		status, data, _ := ts.do(t, http.MethodPost, "/api/works/"+w+"/revisions",
			`{"requestId":"ms-cand","baseRevisionId":"`+head+`","operations":`+ops+`}`, nil)
		if status != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, body = %s", status, data)
		}
		if got := decodeError(t, data); got.Error.Code != work.CodeInvalidReference {
			t.Errorf("code = %s, want invalid_reference", got.Error.Code)
		}
	})
}

// TestManualSaveNumericLiteralIdentity proves request identity is
// the literal JSON text: 1e2 and 100 are different requests, and an
// exact replay of 1e2 is idempotent.
func TestManualSaveNumericLiteralIdentity(t *testing.T) {
	ts := newTestServer(t)
	w, r1 := ts.mustCreateWork(t, "num-1", "Numeric")
	ops1e2 := `[{"op":"upsert_variable","id":"score","variable":{"type":"number","default":1e2}}]`
	ops100 := `[{"op":"upsert_variable","id":"score","variable":{"type":"number","default":100}}]`

	r2 := ts.mustManualSave(t, w, r1, "num-save", ops1e2)

	// Exact replay of the same literal bytes is idempotent.
	status, data, _ := ts.do(t, http.MethodPost, "/api/works/"+w+"/revisions",
		`{"requestId":"num-save","baseRevisionId":"`+r1+`","operations":`+ops1e2+`}`, nil)
	if status != http.StatusCreated {
		t.Fatalf("literal replay: status = %d, body = %s", status, data)
	}
	var out revisionResponse
	decodeJSON(t, data, &out)
	if out.RevisionID != r2 {
		t.Errorf("replay revision = %s, want %s", out.RevisionID, r2)
	}

	// Same requestId, numerically equal but literally different value
	// is a different request.
	status, data, _ = ts.do(t, http.MethodPost, "/api/works/"+w+"/revisions",
		`{"requestId":"num-save","baseRevisionId":"`+r1+`","operations":`+ops100+`}`, nil)
	if status != http.StatusConflict {
		t.Fatalf("literal mismatch: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data); got.Error.Code != work.CodeIdempotencyConflict {
		t.Errorf("code = %s, want idempotency_conflict", got.Error.Code)
	}
}

// TestManualSaveConcurrent verifies duplicate concurrent saves
// resolve to one revision with no idempotency_conflict.
func TestManualSaveConcurrent(t *testing.T) {
	ts := newTestServer(t)
	w, r1 := ts.mustCreateWork(t, "conc-1", "Concurrent")
	ops := "[" + setTitleOp("Same") + "]"
	const n = 16
	var wg sync.WaitGroup
	ids := make([]string, n)
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			status, data, _ := ts.do(t, http.MethodPost, "/api/works/"+w+"/revisions",
				`{"requestId":"conc-save","baseRevisionId":"`+r1+`","operations":`+ops+`}`, nil)
			if status != http.StatusCreated {
				t.Errorf("goroutine %d: status = %d, body = %s", i, status, data)
				return
			}
			var out revisionResponse
			decodeJSON(t, data, &out)
			ids[i] = out.RevisionID
		}(i)
	}
	wg.Wait()
	for i := 1; i < n; i++ {
		if ids[i] != ids[0] {
			t.Errorf("revisionId[%d] = %s, want %s", i, ids[i], ids[0])
		}
	}
}

// TestRestore covers restore, replay and stale restore.
func TestRestore(t *testing.T) {
	ts := newTestServer(t)
	w, r1 := ts.mustCreateWork(t, "rs-1", "Restore")
	r2 := ts.mustManualSave(t, w, r1, "rs-save", "["+setTitleOp("Second")+"]")

	// Restore r1 on top of r2.
	status, data, _ := ts.do(t, http.MethodPost, "/api/works/"+w+"/restore",
		`{"requestId":"rs-restore","baseRevisionId":"`+r2+`","sourceRevisionId":"`+r1+`"}`, nil)
	if status != http.StatusCreated {
		t.Fatalf("restore: status = %d, body = %s", status, data)
	}
	var out revisionResponse
	decodeJSON(t, data, &out)
	if out.RevisionID == "" || out.ParentRevisionID != r2 {
		t.Errorf("restore response = %+v, want parent %s", out, r2)
	}
	// The restored head has the original title again.
	status, data, _ = ts.do(t, http.MethodGet, "/api/works/"+w, nil, nil)
	var got workSummary
	decodeJSON(t, data, &got)
	if got.Title != "Restore" {
		t.Errorf("restored title = %s, want Restore", got.Title)
	}

	// Replay the restore.
	status, data, _ = ts.do(t, http.MethodPost, "/api/works/"+w+"/restore",
		`{"requestId":"rs-restore","baseRevisionId":"`+r2+`","sourceRevisionId":"`+r1+`"}`, nil)
	if status != http.StatusCreated {
		t.Fatalf("restore replay: status = %d, body = %s", status, data)
	}
	var out2 revisionResponse
	decodeJSON(t, data, &out2)
	if out2.RevisionID != out.RevisionID {
		t.Errorf("replay revision = %s, want %s", out2.RevisionID, out.RevisionID)
	}

	// Stale restore (base is no longer head).
	status, data, _ = ts.do(t, http.MethodPost, "/api/works/"+w+"/restore",
		`{"requestId":"rs-stale","baseRevisionId":"`+r2+`","sourceRevisionId":"`+r1+`"}`, nil)
	if status != http.StatusConflict {
		t.Fatalf("stale restore: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data); got.Error.Code != work.CodeStaleRevision {
		t.Errorf("code = %s, want stale_revision", got.Error.Code)
	}
}

// TestListRevisions checks pagination continuity over revisions.
func TestListRevisions(t *testing.T) {
	ts := newTestServer(t)
	w, r1 := ts.mustCreateWork(t, "lr-1", "Revisions")
	r2 := ts.mustManualSave(t, w, r1, "lr-s1", "["+setTitleOp("Two")+"]")
	_ = ts.mustManualSave(t, w, r2, "lr-s2", "["+setTitleOp("Three")+"]")

	status, data, _ := ts.do(t, http.MethodGet, "/api/works/"+w+"/revisions?limit=2", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("page 1: status = %d, body = %s", status, data)
	}
	var p1 listResponse[revisionSummary]
	decodeJSON(t, data, &p1)
	if len(p1.Items) != 2 || p1.NextCursor == "" {
		t.Fatalf("page 1 = %+v, want 2 items and a cursor", p1)
	}
	status, data, _ = ts.do(t, http.MethodGet, "/api/works/"+w+"/revisions?limit=2&cursor="+p1.NextCursor, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("page 2: status = %d, body = %s", status, data)
	}
	var p2 listResponse[revisionSummary]
	decodeJSON(t, data, &p2)
	if len(p2.Items) != 1 || p2.NextCursor != "" {
		t.Fatalf("page 2 = %+v, want 1 item and no cursor", p2)
	}
	// Full detail of one revision embeds the definition.
	status, data, _ = ts.do(t, http.MethodGet, "/api/works/"+w+"/revisions/"+r2, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("revision detail: status = %d, body = %s", status, data)
	}
	var detail revisionDetail
	decodeJSON(t, data, &detail)
	if detail.Definition.Title != "Two" {
		t.Errorf("detail title = %s, want Two", detail.Definition.Title)
	}
}

// currentHead fetches the current head revision ID of a work.
func currentHead(t *testing.T, ts *testServer, workID string) string {
	t.Helper()
	status, data, _ := ts.do(t, http.MethodGet, "/api/works/"+workID, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("get work: status = %d, body = %s", status, data)
	}
	var got workSummary
	decodeJSON(t, data, &got)
	return got.HeadRevisionID
}

// TestProposals covers list, get, apply, reject, replay, terminal
// and stale transitions through the API.
func TestProposals(t *testing.T) {
	ts := newTestServer(t)
	w, r1 := ts.mustCreateWork(t, "pp-1", "Proposals")

	t.Run("empty list is an empty array, not null", func(t *testing.T) {
		status, data, _ := ts.do(t, http.MethodGet, "/api/works/"+w+"/proposals", nil, nil)
		if status != http.StatusOK {
			t.Fatalf("status = %d, body = %s", status, data)
		}
		if !strings.Contains(string(data), `"items":[]`) {
			t.Errorf("body = %s, want items:[]", data)
		}
	})

	prop := mustSaveProposal(t, ts.svc, ts.catalog, w, r1, "pp-prop", "run-1",
		[]work.Operation{{Op: work.OpSetTitle, Title: "Proposed"}})

	t.Run("list and get", func(t *testing.T) {
		status, data, _ := ts.do(t, http.MethodGet, "/api/works/"+w+"/proposals", nil, nil)
		if status != http.StatusOK {
			t.Fatalf("list: status = %d, body = %s", status, data)
		}
		var list listResponse[proposalSummary]
		decodeJSON(t, data, &list)
		if len(list.Items) != 1 || list.Items[0].ProposalID != prop.ID || list.Items[0].Status != "pending" {
			t.Fatalf("list = %+v, want one pending proposal %s", list, prop.ID)
		}
		if item := list.Items[0]; item.ChangeCount != 1 || item.Headline == nil || item.Headline.Kind != work.KindWork || item.Headline.Status != "updated" {
			t.Fatalf("list headline = %+v, want a single work update", item)
		}
		status, data, _ = ts.do(t, http.MethodGet, "/api/works/"+w+"/proposals?order=bogus", nil, nil)
		if status != http.StatusBadRequest {
			t.Fatalf("bad list order: status = %d, body = %s", status, data)
		}
		// Status filter.
		status, data, _ = ts.do(t, http.MethodGet, "/api/works/"+w+"/proposals?status=applied", nil, nil)
		var filtered listResponse[proposalSummary]
		decodeJSON(t, data, &filtered)
		if len(filtered.Items) != 0 {
			t.Errorf("filtered list = %+v, want empty", filtered)
		}
		status, data, _ = ts.do(t, http.MethodGet, "/api/works/"+w+"/proposals?status=bogus", nil, nil)
		if status != http.StatusBadRequest {
			t.Fatalf("bad status filter: status = %d, body = %s", status, data)
		}

		status, data, _ = ts.do(t, http.MethodGet, "/api/proposals/"+prop.ID, nil, nil)
		if status != http.StatusOK {
			t.Fatalf("get: status = %d, body = %s", status, data)
		}
		var detail proposalDetail
		decodeJSON(t, data, &detail)
		if detail.Candidate.Title != "Proposed" {
			t.Errorf("candidate title = %s, want Proposed", detail.Candidate.Title)
		}
		if len(detail.Operations) != 1 || detail.Operations[0].Op != work.OpSetTitle {
			t.Errorf("operations = %+v, want one set_title", detail.Operations)
		}
		if detail.SourceRunID != "run-1" || detail.RequestID != "pp-prop" {
			t.Errorf("origin = %s/%s, want run-1/pp-prop", detail.SourceRunID, detail.RequestID)
		}
		if detail.Diff == nil || detail.Validation == nil {
			t.Errorf("detail missing diff/validation: %+v", detail)
		}
	})

	t.Run("apply and replay", func(t *testing.T) {
		status, data, _ := ts.do(t, http.MethodPost, "/api/proposals/"+prop.ID+"/apply", nil, nil)
		if status != http.StatusOK {
			t.Fatalf("apply: status = %d, body = %s", status, data)
		}
		var out proposalOutcome
		decodeJSON(t, data, &out)
		if out.Status != "applied" || out.AppliedRevisionID == "" || out.ProposalID != prop.ID {
			t.Fatalf("apply outcome = %+v, want applied with a revision", out)
		}
		// Replay apply returns the same revision.
		status, data, _ = ts.do(t, http.MethodPost, "/api/proposals/"+prop.ID+"/apply", nil, nil)
		if status != http.StatusOK {
			t.Fatalf("apply replay: status = %d, body = %s", status, data)
		}
		var out2 proposalOutcome
		decodeJSON(t, data, &out2)
		if out2.AppliedRevisionID != out.AppliedRevisionID {
			t.Errorf("replay revision = %s, want %s", out2.AppliedRevisionID, out.AppliedRevisionID)
		}
		// Apply with a non-empty body is malformed.
		status, data, _ = ts.do(t, http.MethodPost, "/api/proposals/"+prop.ID+"/apply", `{"x":1}`, nil)
		if status != http.StatusBadRequest {
			t.Fatalf("apply with body: status = %d, body = %s", status, data)
		}
		// Rejecting an applied proposal is a terminal conflict.
		status, data, _ = ts.do(t, http.MethodPost, "/api/proposals/"+prop.ID+"/reject", nil, nil)
		if status != http.StatusConflict {
			t.Fatalf("reject applied: status = %d, body = %s", status, data)
		}
		e := decodeError(t, data)
		if e.Error.Code != work.CodeProposalTerminal || e.Error.Context["proposalStatus"] != "applied" {
			t.Errorf("error = %+v, want proposal_terminal/applied", e.Error)
		}
		if e.Error.Context["currentHeadRevisionId"] != out.AppliedRevisionID {
			t.Errorf("context = %v, want currentHeadRevisionId %s", e.Error.Context, out.AppliedRevisionID)
		}
	})

	t.Run("unknown proposal", func(t *testing.T) {
		status, data, _ := ts.do(t, http.MethodGet, "/api/proposals/nope", nil, nil)
		if status != http.StatusNotFound {
			t.Fatalf("status = %d, body = %s", status, data)
		}
		if got := decodeError(t, data); got.Error.Code != work.CodeProposalNotFound {
			t.Errorf("code = %s, want proposal_not_found", got.Error.Code)
		}
	})
}

// TestProposalStaleAndReject covers the stale-apply path and the
// reject/reject and apply-rejected transitions.
func TestProposalStaleAndReject(t *testing.T) {
	ts := newTestServer(t)
	w, r1 := ts.mustCreateWork(t, "ps-1", "StaleProp")
	prop := mustSaveProposal(t, ts.svc, ts.catalog, w, r1, "ps-prop", "run-1",
		[]work.Operation{{Op: work.OpSetTitle, Title: "Proposed"}})
	// Move the head so the proposal's base is stale.
	r2 := ts.mustManualSave(t, w, r1, "ps-move", "["+setTitleOp("Moved")+"]")

	status, data, _ := ts.do(t, http.MethodPost, "/api/proposals/"+prop.ID+"/apply", nil, nil)
	if status != http.StatusConflict {
		t.Fatalf("stale apply: status = %d, body = %s", status, data)
	}
	e := decodeError(t, data)
	if e.Error.Code != work.CodeStaleRevision {
		t.Errorf("code = %s, want stale_revision", e.Error.Code)
	}
	if e.Error.Context["proposalStatus"] != "conflicted" || e.Error.Context["currentHeadRevisionId"] != r2 {
		t.Errorf("context = %v, want conflicted/%s", e.Error.Context, r2)
	}
	// The proposal is now terminal conflicted; a second apply is a
	// terminal conflict, not another stale conflict.
	status, data, _ = ts.do(t, http.MethodPost, "/api/proposals/"+prop.ID+"/apply", nil, nil)
	if status != http.StatusConflict {
		t.Fatalf("second apply: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data); got.Error.Code != work.CodeProposalTerminal {
		t.Errorf("code = %s, want proposal_terminal", got.Error.Code)
	}

	// Reject flow: reject is idempotent, apply after reject is terminal.
	prop2 := mustSaveProposal(t, ts.svc, ts.catalog, w, r2, "ps-prop2", "run-2",
		[]work.Operation{{Op: work.OpSetTitle, Title: "Second"}})
	for i := range 2 {
		status, data, _ = ts.do(t, http.MethodPost, "/api/proposals/"+prop2.ID+"/reject", nil, nil)
		if status != http.StatusOK {
			t.Fatalf("reject %d: status = %d, body = %s", i, status, data)
		}
		var out proposalOutcome
		decodeJSON(t, data, &out)
		if out.Status != "rejected" || out.ProposalID != prop2.ID {
			t.Errorf("reject outcome = %+v, want rejected", out)
		}
	}
	status, data, _ = ts.do(t, http.MethodPost, "/api/proposals/"+prop2.ID+"/apply", nil, nil)
	if status != http.StatusConflict {
		t.Fatalf("apply rejected: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data); got.Error.Code != work.CodeProposalTerminal {
		t.Errorf("code = %s, want proposal_terminal", got.Error.Code)
	}
}

// TestStorageCorruptionMapping proves a corrupt stored definition is
// storage_failed, never malformed client input. The corruption is
// written with direct SQL in the test only; handlers never touch SQL.
func TestStorageCorruptionMapping(t *testing.T) {
	ts := newTestServer(t)
	w, r1 := ts.mustCreateWork(t, "sc-1", "Corrupt")

	// Corrupt the stored head definition directly. Revisions are
	// immutable by trigger, so the test drops that trigger on its
	// own temporary database only; production code never does this.
	// This simulates on-disk corruption the read path must map to
	// storage_failed instead of treating as malformed client input.
	_, err := ts.store.DB().ExecContext(context.Background(),
		`DROP TRIGGER IF EXISTS trg_revisions_no_update`)
	if err != nil {
		t.Fatalf("drop immutability trigger: %v", err)
	}
	_, err = ts.store.DB().ExecContext(context.Background(),
		`UPDATE work_revisions SET definition_json = '{"title": 42}' WHERE id = ?`, r1)
	if err != nil {
		t.Fatalf("corrupt revision: %v", err)
	}
	status, data, _ := ts.do(t, http.MethodGet, "/api/works/"+w, nil, nil)
	if status != http.StatusInternalServerError {
		t.Fatalf("corrupt head: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data); got.Error.Code != work.CodeStorageFailed {
		t.Errorf("code = %s, want storage_failed", got.Error.Code)
	}
	// The revision detail path maps the same way.
	status, data, _ = ts.do(t, http.MethodGet, "/api/works/"+w+"/revisions/"+r1, nil, nil)
	if status != http.StatusInternalServerError {
		t.Fatalf("corrupt revision detail: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data); got.Error.Code != work.CodeStorageFailed {
		t.Errorf("code = %s, want storage_failed", got.Error.Code)
	}
}
