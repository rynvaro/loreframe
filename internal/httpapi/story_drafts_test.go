package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/rynvaro/loreframe/internal/agent"
	"github.com/rynvaro/loreframe/internal/storydraft"
	"github.com/rynvaro/loreframe/internal/work"
)

func TestStoryDraftManualWireContract(t *testing.T) {
	env := newTestServer(t)
	server := NewServerWithOptions(env.svc, env.catalog, env.store.DB(), []string{"localhost:8080"}, ServerOptions{Drafts: env.store})
	h := server.Handler()
	request := func(method, path, body, origin string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost:8080"+path, strings.NewReader(body))
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, status, w.Body.String())
		}
		if strings.HasPrefix(path, storyDraftPath) && w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal("draft response can be cached")
		}
		return w.Body.String()
	}
	assertCode := func(body, code string) {
		t.Helper()
		var envelope errorEnvelope
		if err := json.Unmarshal([]byte(body), &envelope); err != nil || envelope.Error.Code != code {
			t.Fatalf("want %s, got %s (%v)", code, body, err)
		}
	}
	assertCode(request("POST", storyDraftPath, `{"requestId":"create-one"}`, "https://other.example", 403), "forbidden")
	created := request("POST", storyDraftPath, `{"requestId":"create-one"}`, "http://localhost:8080", 201)
	var draft storydraft.Draft
	if err := json.Unmarshal([]byte(created), &draft); err != nil || draft.ID == "" || draft.Version != 1 || draft.State != storydraft.Active {
		t.Fatalf("bad draft: %s: %v", created, err)
	}
	path := storyDraftPath + "/" + draft.ID
	for _, body := range []string{
		`{"requestId":"save-one","expectedVersion":1,"content":{"title":"a","title":"b"}}`,
		`{"requestId":"save-one","expectedVersion":1,"content":{"Title":"a"}}`,
		`{"requestId":"save-one","expectedVersion":1,"content":{"title":null}}`,
	} {
		assertCode(request("PUT", path, body, "", 400), "malformed_request")
	}
	assertCode(request("PUT", path, `{"requestId":"save-one","expectedVersion":1}`, "", 400), "invalid_input")
	assertCode(request("POST", path+"/discard", `{"requestId":"discard-one"}`, "", 400), "invalid_input")
	saved := request("PUT", path, `{"requestId":"save-one","expectedVersion":1,"content":{"brief":"Private brief","title":"Seaside"}}`, "", 200)
	if got := request("GET", path, "", "", 200); got != saved {
		t.Fatalf("read should equal saved representation: %s", got)
	}
	list := request("GET", storyDraftPath, "", "", 200)
	if strings.Contains(list, "Private brief") || !strings.Contains(list, "Seaside") {
		t.Fatalf("draft list must be a summary: %s", list)
	}
	stale := request("POST", path+"/discard", `{"requestId":"stale-discard","expectedVersion":1}`, "", 409)
	assertCode(stale, "draft_version_conflict")
	if !strings.Contains(stale, `"currentVersion":2`) {
		t.Fatalf("missing current version: %s", stale)
	}
	assertCode(request("POST", path+"/confirm", `{"requestId":"incomplete","expectedVersion":2}`, "", 400), "invalid_input")
	request("PUT", path, `{"requestId":"save-two","expectedVersion":2,"content":{"title":"Seaside","characterName":"Ava","characterPersona":"Friendly","opening":"Hello"}}`, "", 200)
	confirmed := request("POST", path+"/confirm", `{"requestId":"confirm-one","expectedVersion":3}`, "", 200)
	var result storydraft.Draft
	if err := json.Unmarshal([]byte(confirmed), &result); err != nil || result.WorkID == "" || result.RevisionID == "" || result.State != storydraft.Converted {
		t.Fatalf("bad conversion: %s: %v", confirmed, err)
	}
	if got := request("POST", path+"/confirm", `{"requestId":"confirm-one","expectedVersion":3}`, "", 200); got != confirmed {
		t.Fatalf("wire replay changed: %s", got)
	}
	if got := request("GET", storyDraftPath, "", "", 200); strings.TrimSpace(got) != `{"items":[]}` {
		t.Fatalf("converted drafts excluded: %s", got)
	}
	request("GET", "/api/works/"+result.WorkID+"/revisions/"+result.RevisionID, "", "", 200)
}

func TestStoryDraftAvatarAcceptsSharedNotStoryPrivate(t *testing.T) {
	env := newTestServer(t)
	lib, err := env.catalog.OpenLibrary(context.Background(), env.store.DB())
	if err != nil {
		t.Fatal(err)
	}
	server := NewServerWithOptions(env.svc, env.catalog, env.store.DB(), []string{"localhost:8080"}, ServerOptions{Drafts: env.store, Library: lib})
	handler := server.Handler()
	call := func(method, path string, body []byte) *httptest.ResponseRecorder {
		return assetCall(handler, method, path, "application/json", "", body)
	}
	owner := seedAssetWork(t, call, "AvatarOwner")
	upload := func(base, id string) string {
		t.Helper()
		ct, body := makeUpload(t, id, `{"name":"Portrait","role":"avatar"}`, fixtureRaster(t, false))
		res := assetCall(handler, "POST", base+"/uploads", ct, "", body)
		expectAssetCode(t, res, 200, "")
		var reply uploadResult
		decodeJSON(t, res.Body.Bytes(), &reply)
		return reply.Asset.CatalogID
	}
	private := upload("/api/works/"+owner.WorkID+"/asset-library", "private-avatar")
	shared := upload("/api/asset-library", "shared-avatar")
	created := call("POST", storyDraftPath, []byte(`{"requestId":"create-draft"}`))
	expectAssetCode(t, created, 201, "")
	var d storydraft.Draft
	decodeJSON(t, created.Body.Bytes(), &d)
	path := storyDraftPath + "/" + d.ID
	save := func(id string) *httptest.ResponseRecorder {
		body, err := json.Marshal(map[string]any{"requestId": "avatar-edit", "expectedVersion": 1, "content": storydraft.Content{Title: "Tide", CharacterName: "Ava", CharacterPersona: "Friendly", Opening: "Hello", AvatarCatalogID: id}})
		if err != nil {
			t.Fatal(err)
		}
		return call("PUT", path, body)
	}
	expectAssetCode(t, save(private), 400, "invalid_input")
	out := save(shared)
	expectAssetCode(t, out, 200, "")
	confirmed := call("POST", path+"/confirm", []byte(`{"requestId":"confirm-draft","expectedVersion":2}`))
	expectAssetCode(t, confirmed, 200, "")
	decodeJSON(t, confirmed.Body.Bytes(), &d)
	rev, err := env.store.Revision(context.Background(), d.WorkID, d.RevisionID)
	if err != nil {
		t.Fatal(err)
	}
	c := rev.Definition.Characters["character_1"]
	if got := rev.Definition.Assets[c.AvatarAssetID].CatalogID; got != shared {
		t.Fatalf("confirmed avatar %q want %q", got, shared)
	}
}

func TestStoryDraftUTF8FieldLimitsAndInvalidAvatarOnWire(t *testing.T) {
	env := newTestServer(t)
	s := NewServerWithOptions(env.svc, env.catalog, env.store.DB(), []string{"localhost:8080"}, ServerOptions{Drafts: env.store})
	handler := s.Handler()
	call := func(method, path string, body any, status int, code string) *httptest.ResponseRecorder {
		t.Helper()
		var data []byte
		if body != nil {
			var err error
			data, err = json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
		}
		res := assetCall(handler, method, path, "application/json", "", data)
		expectAssetCode(t, res, status, code)
		return res
	}
	var d storydraft.Draft
	res := call("POST", storyDraftPath, map[string]string{"requestId": "create-fields"}, 201, "")
	decodeJSON(t, res.Body.Bytes(), &d)
	path := storyDraftPath + "/" + d.ID
	exact := func(n int) string { return strings.Repeat("海", n/3) + strings.Repeat("a", n%3) }
	for _, f := range []struct {
		name string
		max  int
	}{
		{"brief", storydraft.MaxBriefBytes}, {"title", work.MaxNameLength},
		{"characterName", work.MaxNameLength}, {"characterPersona", work.MaxTextLength},
		{"opening", work.MaxTextLength},
	} {
		t.Run(f.name, func(t *testing.T) {
			version := d.Version
			in := map[string]any{"requestId": "field-" + f.name, "expectedVersion": version}
			in["content"] = map[string]string{f.name: exact(f.max + 1)}
			call("PUT", path, in, 400, "invalid_input")
			var current storydraft.Draft
			res := call("GET", path, nil, 200, "")
			decodeJSON(t, res.Body.Bytes(), &current)
			if !reflect.DeepEqual(current, d) {
				t.Fatalf("rejected field changed the draft: version %d != %d", current.Version, version)
			}
			// The previously rejected operation did not claim this ID.
			in["content"] = map[string]string{f.name: exact(f.max)}
			res = call("PUT", path, in, 200, "")
			decodeJSON(t, res.Body.Bytes(), &d)
			if d.Version != version+1 || !strings.Contains(res.Body.String(), exact(f.max)) {
				t.Fatalf("field at UTF-8 byte limit was not saved intact: version=%d", d.Version)
			}
		})
	}
	version := d.Version
	in := map[string]any{"requestId": "avatar", "expectedVersion": version}
	for _, avatar := range []string{"../invalid", "no_such_catalog_item"} {
		in["content"] = map[string]string{"avatarCatalogId": avatar}
		call("PUT", path, in, 400, "invalid_input")
	}
	in["content"] = map[string]string{}
	res = call("PUT", path, in, 200, "")
	decodeJSON(t, res.Body.Bytes(), &d)
	if d.Version != version+1 || d.Content.AvatarCatalogID != "" {
		t.Fatalf("rejected avatars changed version or content: %+v", d)
	}
	for table, want := range map[string]int{"story_draft_operations": 7, "works": 0, "work_revisions": 0, "change_proposals": 0} {
		var n int
		if err := env.store.DB().QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != want {
			t.Fatalf("%s count=%d want=%d: %v", table, n, want, err)
		}
	}
}

func TestStoryDraftInitialWorldbookWireAndMatcher(t *testing.T) {
	env := newTestServer(t)
	s := NewServerWithOptions(env.svc, env.catalog, env.store.DB(), []string{"localhost:8080"}, ServerOptions{Drafts: env.store})
	handler := s.Handler()
	call := func(method, path, body string, status int, code string) *httptest.ResponseRecorder {
		t.Helper()
		res := assetCall(handler, method, path, "application/json", "", []byte(body))
		expectAssetCode(t, res, status, code)
		return res
	}
	var d storydraft.Draft
	created := call("POST", storyDraftPath, `{"requestId":"initial-draft"}`, 201, "")
	decodeJSON(t, created.Body.Bytes(), &d)
	path := storyDraftPath + "/" + d.ID
	update := func(request string, version int64, rows string) string {
		return fmt.Sprintf(`{"requestId":%q,"expectedVersion":%d,"content":{"title":"Sea","characterName":"Ava","characterPersona":"Guide","opening":"Welcome"%s}}`, request, version, rows)
	}
	for _, raw := range []string{`null`, `[null]`, `[{"Keywords":[]}]`, `[{"keywords":[null]}]`, `[{"keywords":[],"keywords":[]}]`, `[{"content":null}]`} {
		call("PUT", path, update("strict", 1, `,"initialWorldbook":`+raw), 400, "malformed_request")
	}
	noRows := call("PUT", path, update("empty-save", 1, ""), 200, "")
	emptyRows := call("PUT", path, update("empty-save", 1, `,"initialWorldbook":[]`), 200, "")
	if noRows.Body.String() != emptyRows.Body.String() || strings.Contains(emptyRows.Body.String(), "initialWorldbook") {
		t.Fatal("empty worldbook changed replay bytes")
	}
	equal := call("PUT", path, update("equal-save", 2, `,"initialWorldbook":[]`), 200, "")
	if equal.Body.String() != noRows.Body.String() {
		t.Fatal("empty worldbook advanced version")
	}
	partial := call("PUT", path, update("partial", 2, `,"initialWorldbook":[{"content":"  The door is revealed at low tide.  "}]`), 200, "")
	if out := call("GET", path, "", 200, ""); out.Body.String() != partial.Body.String() {
		t.Fatal("partial row or spelling not retained")
	}
	fail := call("POST", path+"/confirm", `{"requestId":"confirm","expectedVersion":3}`, 400, "invalid_input")
	if !strings.Contains(fail.Body.String(), "content.initialWorldbook[0].keywords") {
		t.Fatalf("missing row path: %s", fail.Body.String())
	}
	var count int
	if err := env.store.DB().QueryRow("SELECT count(*) FROM works").Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial conversion created a Work: %d %v", count, err)
	}
	call("PUT", path, update("complete", 3, `,"initialWorldbook":[{"content":" "},{"keywords":[" Lighthouse ","","Lighthouse","灯塔"],"content":"  The door is revealed at low tide.  "}]`), 200, "")
	confirm := call("POST", path+"/confirm", `{"requestId":"confirm","expectedVersion":4}`, 200, "")
	decodeJSON(t, confirm.Body.Bytes(), &d)
	rev, err := env.store.Revision(context.Background(), d.WorkID, d.RevisionID)
	if err != nil {
		t.Fatal(err)
	}
	if rev.Definition.Opening.Text != "Welcome" || len(rev.Definition.Pages) != 1 || len(rev.Definition.Worldbook) != 1 {
		t.Fatalf("wrong confirmed Work: %+v", rev.Definition)
	}
	for _, msg := range []string{"I see the lighthouse.", "看看灯塔"} {
		hits, _, err := agent.MatchWorldbook(rev.Definition, msg, nil)
		if err != nil || len(hits) != 1 || hits[0].ID != "initial_lore_1" || hits[0].Content != "The door is revealed at low tide." {
			t.Fatalf("worldbook matching %q: %+v %v", msg, hits, err)
		}
	}
	if hits, _, err := agent.MatchWorldbook(rev.Definition, "Hello", nil); err != nil || len(hits) != 0 {
		t.Fatalf("nonmatch: %+v %v", hits, err)
	}
}
