package httpapi

import (
	"net/http"
	"strings"
	"testing"

	"github.com/rynvaro/loreframe/internal/work"
)

// richOps builds a definition with a number variable, a notify
// action, a button wired to it on the chat page, and a worldbook
// entry carrying a secret string. Preview must show the button
// without actionId and must never surface the persona or the
// worldbook content.
const richOps = `[
  {"op":"upsert_variable","id":"score","variable":{"type":"number","default":0}},
  {"op":"upsert_action","id":"greet","action":{"effects":[{"kind":"notify","text":"Hello"}]}},
  {"op":"upsert_element","pageId":"chat","element":{"id":"btn","kind":"button","label":"Say hi","actionId":"greet","visibleWhen":{"all":[{"variable":"score","equals":0}]}}},
  {"op":"upsert_worldbook_entry","id":"wb1","entry":{"enabled":true,"keywords":["dragon"],"content":"WORLDBOOK-SECRET-XYZ"}}
]`

// TestPreviewRevision covers the saved-revision source: default
// state, display-safe projection, no hidden data, chat disabled.
func TestPreviewRevision(t *testing.T) {
	ts := newTestServer(t)
	w, r1 := ts.mustCreateWork(t, "pv-1", "Preview")
	r2 := ts.mustManualSave(t, w, r1, "pv-rich", richOps)

	status, data, _ := ts.do(t, http.MethodPost, "/api/works/"+w+"/preview",
		`{"source":{"kind":"revision","revisionId":"`+r2+`"}}`, nil)
	if status != http.StatusOK {
		t.Fatalf("preview: status = %d, body = %s", status, data)
	}
	var out previewResponse
	decodeJSON(t, data, &out)
	if out.Source.Kind != "revision" || out.Source.RevisionID != r2 {
		t.Errorf("source = %+v, want revision/%s", out.Source, r2)
	}
	if !out.ChatInputDisabled {
		t.Error("chatInputDisabled = false, want true")
	}
	if out.PageView.Page.ID != "chat" || out.PageView.RevisionID != r2 {
		t.Errorf("pageView page = %s revision = %s, want chat/%s", out.PageView.Page.ID, out.PageView.RevisionID, r2)
	}
	// Default state: stateSequence 0, and the button is visible
	// only because the number variable defaults to 0, which is what
	// its visibleWhen requires. The character display carries the
	// name only, never the persona.
	if out.PageView.StateSequence != 0 {
		t.Errorf("stateSequence = %d, want 0", out.PageView.StateSequence)
	}
	if out.PageView.Character == nil || out.PageView.Character.Name != "Mira" {
		t.Errorf("character = %+v, want Mira", out.PageView.Character)
	}
	// The button is visible in the projection, enabled, without actionId.
	if len(out.PageView.Page.Elements) != 1 || out.PageView.Page.Elements[0].ID != "btn" {
		t.Fatalf("elements = %+v, want one btn element", out.PageView.Page.Elements)
	}
	if e := out.PageView.Page.Elements[0]; e.Enabled == nil || !*e.Enabled {
		t.Errorf("button enabled = %v, want true", e.Enabled)
	}
	// No hidden data anywhere in the raw response: no actionId, no
	// persona, no worldbook content.
	body := string(data)
	for _, secret := range []string{"actionId", "PERSONA-SECRET-XYZ", "WORLDBOOK-SECRET-XYZ", "greet", "worldbook"} {
		if strings.Contains(body, secret) {
			t.Errorf("preview response leaks %q: %s", secret, body)
		}
	}
}

// TestPreviewManual covers the unsaved-candidate source: the
// candidate is projected without creating a revision, and the head
// is untouched.
func TestPreviewManual(t *testing.T) {
	ts := newTestServer(t)
	w, r1 := ts.mustCreateWork(t, "pm-1", "Manual")
	r2 := ts.mustManualSave(t, w, r1, "pm-rich", richOps)

	headBefore := currentHead(t, ts, w)
	// The chat layout requires its characterId, so read it from the
	// saved revision before upserting the page header.
	charID := chatCharacterID(t, ts, w, r2)
	ops := `[{"op":"upsert_page","id":"chat","page":{"title":"Manual Page Title","layout":{"kind":"chat","characterId":"` + charID + `"}}}]`
	status, data, _ := ts.do(t, http.MethodPost, "/api/works/"+w+"/preview",
		`{"source":{"kind":"manual","baseRevisionId":"`+r2+`","operations":`+ops+`}}`, nil)
	if status != http.StatusOK {
		t.Fatalf("manual preview: status = %d, body = %s", status, data)
	}
	var out previewResponse
	decodeJSON(t, data, &out)
	if out.Source.Kind != "manual" || out.Source.BaseRevisionID != r2 || out.Source.RevisionID != "" {
		t.Errorf("source = %+v, want manual base %s and no revisionId", out.Source, r2)
	}
	if out.PageView.RevisionID != "" {
		t.Errorf("pageView revisionId = %s, want empty (unsaved candidate)", out.PageView.RevisionID)
	}
	if out.PageView.Page.Title != "Manual Page Title" {
		t.Errorf("page title = %s, want Manual Page Title", out.PageView.Page.Title)
	}
	// The button from the base revision is still in the candidate.
	if len(out.PageView.Page.Elements) != 1 {
		t.Errorf("elements = %+v, want the base button carried over", out.PageView.Page.Elements)
	}
	// No revision was created and the head is unchanged.
	if got := currentHead(t, ts, w); got != headBefore {
		t.Errorf("head after preview = %s, want %s", got, headBefore)
	}
}

// chatCharacterID reads the chat page's character ID from a saved
// revision detail.
func chatCharacterID(t *testing.T, ts *testServer, workID, revID string) string {
	t.Helper()
	status, data, _ := ts.do(t, http.MethodGet, "/api/works/"+workID+"/revisions/"+revID, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("revision detail: status = %d, body = %s", status, data)
	}
	var detail revisionDetail
	decodeJSON(t, data, &detail)
	if detail.Definition == nil {
		t.Fatal("revision detail has no definition")
	}
	page, ok := detail.Definition.Pages["chat"]
	if !ok {
		t.Fatal("definition has no chat page")
	}
	return page.Layout.CharacterID
}

// TestPreviewProposal covers the proposal source for a pending and
// a terminal proposal, and the wrong-work 404.
func TestPreviewProposal(t *testing.T) {
	ts := newTestServer(t)
	w, r1 := ts.mustCreateWork(t, "ppv-1", "ProposalPreview")
	w2, _ := ts.mustCreateWork(t, "ppv-2", "Other")
	prop := mustSaveProposal(t, ts.svc, ts.catalog, w, r1, "ppv-prop", "run-1",
		[]work.Operation{{Op: work.OpSetTitle, Title: "Proposed Title"}})

	// A title change does not show in the page, so the proposal here
	// is verified by source identity and status; the visible
	// candidate check lives in TestPreviewManual.
	status, data, _ := ts.do(t, http.MethodPost, "/api/works/"+w+"/preview",
		`{"source":{"kind":"proposal","proposalId":"`+prop.ID+`"}}`, nil)
	if status != http.StatusOK {
		t.Fatalf("proposal preview: status = %d, body = %s", status, data)
	}
	var out previewResponse
	decodeJSON(t, data, &out)
	if out.Source.Kind != "proposal" || out.Source.ProposalID != prop.ID ||
		out.Source.BaseRevisionID != r1 || out.Source.ProposalStatus != "pending" {
		t.Errorf("source = %+v, want proposal %s pending on %s", out.Source, prop.ID, r1)
	}
	if out.PageView.RevisionID != "" {
		t.Errorf("pageView revisionId = %s, want empty for a proposal candidate", out.PageView.RevisionID)
	}

	// Terminal proposals still preview: the exact candidate is
	// shown, with its status.
	status, data, _ = ts.do(t, http.MethodPost, "/api/proposals/"+prop.ID+"/reject", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("reject: status = %d, body = %s", status, data)
	}
	status, data, _ = ts.do(t, http.MethodPost, "/api/works/"+w+"/preview",
		`{"source":{"kind":"proposal","proposalId":"`+prop.ID+`"}}`, nil)
	if status != http.StatusOK {
		t.Fatalf("terminal proposal preview: status = %d, body = %s", status, data)
	}
	decodeJSON(t, data, &out)
	if out.Source.ProposalStatus != "rejected" {
		t.Errorf("source status = %s, want rejected", out.Source.ProposalStatus)
	}

	// A proposal of another work is not found under this work.
	status, data, _ = ts.do(t, http.MethodPost, "/api/works/"+w2+"/preview",
		`{"source":{"kind":"proposal","proposalId":"`+prop.ID+`"}}`, nil)
	if status != http.StatusNotFound {
		t.Fatalf("foreign proposal preview: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data); got.Error.Code != work.CodeProposalNotFound {
		t.Errorf("code = %s, want proposal_not_found", got.Error.Code)
	}
}

// TestPreviewErrors covers source validation and the 422 path for an
// unknown page.
func TestPreviewErrors(t *testing.T) {
	ts := newTestServer(t)
	w, r1 := ts.mustCreateWork(t, "pe-1", "PreviewErrors")

	cases := []struct {
		name       string
		body       string
		wantStatus int
		wantCode   string
	}{
		{"unknown kind", `{"source":{"kind":"dream","revisionId":"` + r1 + `"}}`, http.StatusBadRequest, work.CodeInvalidInput},
		{"revision without revisionId", `{"source":{"kind":"revision"}}`, http.StatusBadRequest, work.CodeInvalidInput},
		{"manual without baseRevisionId", `{"source":{"kind":"manual","operations":[]}}`, http.StatusBadRequest, work.CodeInvalidInput},
		{"manual without operations", `{"source":{"kind":"manual","baseRevisionId":"` + r1 + `"}}`, http.StatusBadRequest, work.CodeInvalidInput},
		{"stray field on revision source", `{"source":{"kind":"revision","revisionId":"` + r1 + `","operations":[]}}`, http.StatusBadRequest, work.CodeInvalidInput},
		{"stray field on proposal source", `{"source":{"kind":"proposal","proposalId":"p","revisionId":"` + r1 + `"}}`, http.StatusBadRequest, work.CodeInvalidInput},
		{"unknown revision", `{"source":{"kind":"revision","revisionId":"nope"}}`, http.StatusNotFound, work.CodeRevisionNotFound},
		{"unknown proposal", `{"source":{"kind":"proposal","proposalId":"nope"}}`, http.StatusNotFound, work.CodeProposalNotFound},
		{"unknown page", `{"pageId":"nope","source":{"kind":"revision","revisionId":"` + r1 + `"}}`, http.StatusUnprocessableEntity, "invalid_element"},
		{"manual unknown op", `{"source":{"kind":"manual","baseRevisionId":"` + r1 + `","operations":[{"op":"teleport"}]}}`, http.StatusBadRequest, work.CodeInvalidInput},
		{"manual dangling action", `{"source":{"kind":"manual","baseRevisionId":"` + r1 + `","operations":[{"op":"upsert_element","pageId":"chat","element":{"id":"b","kind":"button","label":"x","actionId":"nope"}}]}}`, http.StatusUnprocessableEntity, work.CodeInvalidReference},
		{"missing source", `{}`, http.StatusBadRequest, work.CodeInvalidInput},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, data, _ := ts.do(t, http.MethodPost, "/api/works/"+w+"/preview", tc.body, nil)
			if status != tc.wantStatus {
				t.Fatalf("status = %d, body = %s, want %d", status, data, tc.wantStatus)
			}
			if got := decodeError(t, data); got.Error.Code != tc.wantCode {
				t.Errorf("code = %s, want %s", got.Error.Code, tc.wantCode)
			}
		})
	}
}

// TestPreviewScenePage proves a scene layout preview resolves the
// approved background asset into the PageView.
func TestPreviewScenePage(t *testing.T) {
	ts := newTestServer(t)
	w, r1 := ts.mustCreateWork(t, "psc-1", "Scene")
	ops := `[
	  {"op":"upsert_asset","id":"bg1","asset":{"kind":"image","catalogId":"bookshop_v1"}},
	  {"op":"upsert_page","id":"shop","page":{"title":"Shop","layout":{"kind":"scene","backgroundAssetId":"bg1","aspectRatio":1.5}}},
	  {"op":"set_entry_page","pageId":"shop"}
	]`
	r2 := ts.mustManualSave(t, w, r1, "psc-scene", ops)

	status, data, _ := ts.do(t, http.MethodPost, "/api/works/"+w+"/preview",
		`{"source":{"kind":"revision","revisionId":"`+r2+`"}}`, nil)
	if status != http.StatusOK {
		t.Fatalf("scene preview: status = %d, body = %s", status, data)
	}
	var out previewResponse
	decodeJSON(t, data, &out)
	if out.PageView.Page.ID != "shop" {
		t.Fatalf("page = %s, want shop", out.PageView.Page.ID)
	}
	if out.PageView.Page.Layout.BackgroundAssetID != "bg1" {
		t.Errorf("backgroundAssetId = %s, want bg1", out.PageView.Page.Layout.BackgroundAssetID)
	}
	if a, ok := out.PageView.Assets["bg1"]; !ok || a.CatalogID != "bookshop_v1" {
		t.Errorf("assets = %+v, want bg1 resolved to bookshop_v1", out.PageView.Assets)
	}
}
