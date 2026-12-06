package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/work"
)

type scopedWork struct {
	WorkID     string `json:"workId"`
	RevisionID string `json:"revisionId"`
}

func seedAssetWork(t *testing.T, h func(string, string, []byte) *httptest.ResponseRecorder, title string) scopedWork {
	t.Helper()
	body, err := json.Marshal(map[string]any{"requestId": "create_" + title, "title": title,
		"opening": "Welcome", "character": map[string]string{"name": "Mira", "persona": "A guide."}})
	if err != nil {
		t.Fatal(err)
	}
	res := h("POST", "/api/works", body)
	expectAssetCode(t, res, 201, "")
	var reply scopedWork
	decodeJSON(t, res.Body.Bytes(), &reply)
	return reply
}

func TestStoryAssetScopePromotionAndHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "story.db")
	store, handler := configuredAssetServer(t, path)
	call := func(method, route string, body []byte) *httptest.ResponseRecorder {
		return assetCall(handler, method, route, "application/json", "", body)
	}
	a := seedAssetWork(t, call, "Amber")
	b := seedAssetWork(t, call, "Blue")
	aBase := "/api/works/" + a.WorkID + "/asset-library"
	bBase := "/api/works/" + b.WorkID + "/asset-library"
	post := func(base, request, name string) *httptest.ResponseRecorder {
		t.Helper()
		meta, err := json.Marshal(assets.Metadata{Name: name, Role: "background", Style: "Ink", Anchors: map[string]work.Rect{
			"door": {X: .1, Y: .2, Width: .3, Height: .4},
		}})
		if err != nil {
			t.Fatal(err)
		}
		ct, body := makeUpload(t, request, string(meta), fixtureRaster(t, false))
		return assetCall(handler, "POST", base+"/uploads", ct, "", body)
	}
	first := post(aBase, "story_operation", "Amber room")
	expectAssetCode(t, first, 200, "")
	var private uploadResult
	decodeJSON(t, first.Body.Bytes(), &private)
	id := private.Asset.CatalogID
	if private.Asset.Scope.Kind != "story" || private.Asset.Scope.WorkID != a.WorkID || private.Asset.ImageURL != aBase+"/items/"+id+"/image" {
		t.Fatal(first.Body.String())
	}
	expectAssetCode(t, post(bBase, "story_operation", "Amber room"), 409, "asset_operation_conflict")
	expectAssetCode(t, post("/api/asset-library", "story_operation", "Amber room"), 409, "asset_operation_conflict")
	expectAssetCode(t, post(aBase, "another_upload", "Other amber room"), 200, "")
	for _, route := range []string{"/api/assets/" + id, "/api/asset-library/items/" + id, bBase + "/items/" + id, bBase + "/items/" + id + "/image"} {
		expectAssetCode(t, call("GET", route, nil), 404, "asset_not_found")
	}
	for _, route := range []string{bBase + "/search", "/api/asset-library/search?collection=shared"} {
		out := call("GET", route, nil)
		expectAssetCode(t, out, 200, "")
		if strings.Contains(out.Body.String(), id) || strings.Contains(out.Body.String(), `"value":"ink"`) {
			t.Fatalf("private metadata or facets escaped: %s", out.Body)
		}
	}
	scoped := call("GET", aBase+"/search?collection=story&limit=1", nil)
	var before assets.SearchPage
	decodeJSON(t, scoped.Body.Bytes(), &before)
	if len(before.Items) != 1 || before.NextCursor == "" || len(before.Facets.Styles) != 1 || before.Facets.Styles[0].Count != 2 {
		t.Fatal(scoped.Body.String())
	}
	expectAssetCode(t, post(bBase, "blue_own", "Blue room"), 200, "")
	expectAssetCode(t, call("GET", aBase+"/search?collection=story&limit=1&cursor="+before.NextCursor, nil), 200, "")
	expectAssetCode(t, call("GET", bBase+"/search?collection=story&limit=1&cursor="+before.NextCursor, nil), 400, "asset_cursor_invalid")
	img := call("GET", private.Asset.ImageURL, nil)
	expectAssetCode(t, img, 200, "")
	if img.Header().Get("Cache-Control") != "private, no-store" || img.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(img.Header())
	}

	ops := `[
		{"op":"upsert_asset","id":"art","asset":{"kind":"image","catalogId":"` + id + `"}},
		{"op":"upsert_page","id":"room","page":{"title":"Room","layout":{"kind":"scene","backgroundAssetId":"art","aspectRatio":2}}},
		{"op":"upsert_element","pageId":"room","element":{"id":"object","kind":"image","assetId":"art","alt":"Portrait","rect":{"x":0.1,"y":0.2,"width":0.3,"height":0.4}}},
		{"op":"upsert_character","id":"character_1","character":{"name":"Mira","persona":"A guide.","avatarAssetId":"art"}}]`
	manual := func(w scopedWork) *httptest.ResponseRecorder {
		return call("POST", "/api/works/"+w.WorkID+"/revisions", []byte(`{"requestId":"edit_story","baseRevisionId":"`+w.RevisionID+`","operations":`+ops+`}`))
	}
	manualPreview := func(w scopedWork) *httptest.ResponseRecorder {
		return call("POST", "/api/works/"+w.WorkID+"/preview", []byte(`{"source":{"kind":"manual","baseRevisionId":"`+w.RevisionID+`","operations":`+ops+`},"pageId":"room"}`))
	}
	expectAssetCode(t, manualPreview(a), 200, "")
	expectAssetCode(t, manualPreview(b), 422, "invalid_work")
	expectAssetCode(t, manual(b), 422, "invalid_work")
	created := manual(a)
	expectAssetCode(t, created, 201, "")
	var saved scopedWork
	decodeJSON(t, created.Body.Bytes(), &saved)
	for _, page := range []string{"room", "chat"} {
		preview := call("POST", "/api/works/"+a.WorkID+"/preview", []byte(`{"source":{"kind":"revision","revisionId":"`+saved.RevisionID+`"},"pageId":"`+page+`"}`))
		expectAssetCode(t, preview, 200, "")
		if !strings.Contains(preview.Body.String(), id) {
			t.Fatal(preview.Body.String())
		}
	}
	moved := call("POST", "/api/works/"+a.WorkID+"/revisions", []byte(`{"requestId":"move_head","baseRevisionId":"`+
		saved.RevisionID+`","operations":[{"op":"set_title","title":"Amber new head"}]}`))
	expectAssetCode(t, moved, 201, "")
	var latest scopedWork
	decodeJSON(t, moved.Body.Bytes(), &latest)
	share := func(base, requestID string) *httptest.ResponseRecorder {
		return call("POST", base+"/items/"+id+"/share", []byte(`{"requestId":"`+requestID+`"}`))
	}
	expectAssetCode(t, share(bBase, "share_amber"), 404, "asset_not_found")
	expectAssetCode(t, share(aBase, "story_operation"), 409, "asset_operation_conflict")
	// Roll back both policy change and replay row if the ledger write fails.
	if _, err := store.DB().Exec(`CREATE TRIGGER fail_share BEFORE INSERT ON library_operations WHEN NEW.kind='share' BEGIN SELECT RAISE(ABORT,'fixture'); END`); err != nil {
		t.Fatal(err)
	}
	expectAssetCode(t, share(aBase, "share_amber"), 500, "storage_failed")
	expectAssetCode(t, call("GET", "/api/assets/"+id, nil), 404, "asset_not_found")
	if _, err := store.DB().Exec(`DROP TRIGGER fail_share`); err != nil {
		t.Fatal(err)
	}
	promoted := share(aBase, "share_amber")
	expectAssetCode(t, promoted, 200, "")
	var shared uploadResult
	decodeJSON(t, promoted.Body.Bytes(), &shared)
	if shared.Asset.CatalogID != id || shared.Asset.Scope.Kind != "shared" || shared.Asset.Scope.WorkID != "" ||
		shared.Asset.Digest != private.Asset.Digest || shared.Asset.Anchors["door"] != private.Asset.Anchors["door"] {
		t.Fatal(promoted.Body.String())
	}
	expectAssetCode(t, share(aBase, "once_more"), 409, "asset_scope_conflict")
	expectAssetCode(t, share(bBase, "share_amber"), 409, "asset_scope_conflict")
	expectAssetCode(t, call("GET", aBase+"/search?collection=story&limit=1&cursor="+before.NextCursor, nil), 400, "asset_cursor_invalid")
	for _, route := range []string{private.Asset.ImageURL, bBase + "/items/" + id + "/image", "/api/assets/" + id} {
		out := call("GET", route, nil)
		expectAssetCode(t, out, 200, "")
		if !bytes.Equal(out.Body.Bytes(), img.Body.Bytes()) {
			t.Fatal("promotion changed image bytes")
		}
	}
	historical := call("POST", "/api/works/"+a.WorkID+"/preview", []byte(`{"source":{"kind":"revision","revisionId":"`+saved.RevisionID+`"},"pageId":"room"}`))
	expectAssetCode(t, historical, 200, "")
	if !strings.Contains(historical.Body.String(), id) || !strings.Contains(historical.Body.String(), saved.RevisionID) {
		t.Fatal(historical.Body.String())
	}
	head := call("GET", "/api/works/"+a.WorkID, nil)
	if !strings.Contains(head.Body.String(), latest.RevisionID) {
		t.Fatal(head.Body.String())
	}
	expectAssetCode(t, manual(b), 201, "")
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	_, handler = configuredAssetServer(t, path)
	expectAssetCode(t, share(aBase, "share_amber"), 200, "")
	replay := post(aBase, "story_operation", "Amber room")
	expectAssetCode(t, replay, 200, "")
	var replayed uploadResult
	decodeJSON(t, replay.Body.Bytes(), &replayed)
	if replayed.Asset.CatalogID != id || replayed.Asset.Scope.Kind != "shared" {
		t.Fatal(replay.Body.String())
	}
}
