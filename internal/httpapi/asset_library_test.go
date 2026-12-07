package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/storage"
	"github.com/rynvaro/loreframe/internal/work"
)

type uploadResult struct {
	RequestID string        `json:"requestId"`
	Asset     assets.Detail `json:"asset"`
}

func configuredAssetServer(t *testing.T, dbPath string) (*storage.Store, http.Handler) {
	return configuredAssetGenerator(t, dbPath, nil, nil)
}

func configuredAssetGenerator(t *testing.T, dbPath string, produce assets.VectorProducer, authorize assets.AuthorizeGenerationSession) (*storage.Store, http.Handler) {
	t.Helper()
	ctx := context.Background()
	catalog, err := assets.Load(filepath.Join("..", "..", "assets", "catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(ctx, dbPath, storage.WithCatalog(catalog))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	lib, err := catalog.OpenLibrary(ctx, store.DB())
	if err != nil {
		t.Fatal(err)
	}
	svc, err := work.NewWorkService(store, catalog)
	if err != nil {
		t.Fatal(err)
	}
	return store, NewServerWithOptions(svc, catalog, store.DB(), []string{"localhost:8080"}, ServerOptions{Library: lib, Generator: assets.NewGenerator(lib, produce, authorize, nil)}).Handler()
}

func assetCall(handler http.Handler, method, path, ct, origin string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://localhost:8080"+path, bytes.NewReader(body))
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	return res
}

func makeUpload(t *testing.T, id, metadata string, image []byte) (string, []byte) {
	t.Helper()
	var data bytes.Buffer
	mp := multipart.NewWriter(&data)
	if err := mp.WriteField("requestId", id); err != nil {
		t.Fatal(err)
	}
	if err := mp.WriteField("metadata", metadata); err != nil {
		t.Fatal(err)
	}
	file, err := mp.CreateFormFile("image", "untrusted-name")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(image); err != nil {
		t.Fatal(err)
	}
	if err := mp.Close(); err != nil {
		t.Fatal(err)
	}
	return mp.FormDataContentType(), data.Bytes()
}

func fixtureRaster(t *testing.T, jpg bool) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 40, 20))
	img.Set(12, 15, color.NRGBA{R: 255, A: 255})
	var data bytes.Buffer
	var err error
	if jpg {
		err = jpeg.Encode(&data, img, nil)
	} else {
		err = png.Encode(&data, img)
	}
	if err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func expectAssetCode(t *testing.T, res *httptest.ResponseRecorder, want int, code string) {
	t.Helper()
	if res.Code != want || (code != "" && decodeError(t, res.Body.Bytes()).Error.Code != code) {
		t.Fatalf("want %d %s, got %d %s", want, code, res.Code, res.Body)
	}
}

func TestSharedUploadReplayDurabilityAndCatalogIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "library.db")
	store, h := configuredAssetServer(t, path)
	filename := "/api/asset-library/uploads"
	meta := `{"name":"Evening room","role":"background","style":"Warm","category":"Living room","aliases":["暖色客厅"],"anchors":{"门":{"x":0.2,"y":0.1,"width":0.5,"height":0.6}}}`
	ct, body := makeUpload(t, "upload_a", meta, fixtureRaster(t, false))
	expectAssetCode(t, assetCall(h, "POST", filename, ct, "https://other.test", body), 403, "forbidden")
	submit := func(h http.Handler) uploadResult {
		res := assetCall(h, "POST", filename, ct, "http://localhost:8080", body)
		expectAssetCode(t, res, 200, "")
		var result uploadResult
		decodeJSON(t, res.Body.Bytes(), &result)
		return result
	}
	original := submit(h)
	if original.RequestID != "upload_a" || original.Asset.Scope.Kind != "shared" ||
		original.Asset.Width != 40 || original.Asset.Height != 20 || original.Asset.Anchors["门"].Width != .5 {
		t.Fatalf("unexpected receipt: %+v", original)
	}
	if got := submit(h); got.Asset.CatalogID != original.Asset.CatalogID {
		t.Fatal("replayed upload changed the ID")
	}
	read := assetCall(h, "GET", original.Asset.ImageURL, "", "", nil)
	expectAssetCode(t, read, 200, "")
	if read.Header().Get("Content-Type") != "image/png" || read.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(read.Header())
	}
	otherType, otherBody := makeUpload(t, "upload_a", strings.Replace(meta, "Evening room", "Other", 1), fixtureRaster(t, false))
	expectAssetCode(t, assetCall(h, "POST", filename, otherType, "", otherBody), 409, "asset_operation_conflict")

	pathSearch := "/api/asset-library/search?collection=shared&q=" + url.QueryEscape("暖色客厅") + "&style=WARM"
	res := assetCall(h, "GET", pathSearch, "", "", nil)
	expectAssetCode(t, res, 200, "")
	var page assets.SearchPage
	decodeJSON(t, res.Body.Bytes(), &page)
	if len(page.Items) != 1 || page.Items[0].CatalogID != original.Asset.CatalogID || len(page.Facets.Styles) != 1 || page.Facets.Styles[0].Count != 1 {
		t.Fatalf("unexpected search page: %s", res.Body)
	}
	if res.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal(res.Header())
	}
	if legacy := assetCall(h, "GET", "/api/assets", "", "", nil); strings.Contains(legacy.Body.String(), original.Asset.CatalogID) {
		t.Fatal("upload leaked into the compatibility manifest list")
	}
	if works := assetCall(h, "GET", "/api/works", "", "", nil); !strings.Contains(works.Body.String(), `"items":[]`) {
		t.Fatal("upload implicitly created a work")
	}

	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	_, h = configuredAssetServer(t, path)
	replayed := submit(h)
	replayBytes := assetCall(h, "GET", original.Asset.ImageURL, "", "", nil)
	if replayed.Asset.CatalogID != original.Asset.CatalogID || replayed.Asset.Digest != original.Asset.Digest ||
		replayed.Asset.Anchors["门"] != original.Asset.Anchors["门"] || !bytes.Equal(read.Body.Bytes(), replayBytes.Body.Bytes()) {
		t.Fatal("restart changed immutable asset identity, image or geometry")
	}
}

func TestAssetValidationPaginationAndAtomicPublication(t *testing.T) {
	store, h := configuredAssetServer(t, filepath.Join(t.TempDir(), "library.db"))
	raster := fixtureRaster(t, true)
	post := func(id, meta string, data []byte) *httptest.ResponseRecorder {
		ct, body := makeUpload(t, id, meta, data)
		return assetCall(h, "POST", "/api/asset-library/uploads", ct, "", body)
	}
	const base = `{"name":"Shelf","role":"object","style":"Ink"}`
	for _, tc := range []struct {
		meta, code string
		image      []byte
		status     int
	}{
		{`{"name":"A","Name":"B","role":"object"}`, "malformed_request", raster, 400},
		{`{"name":"A","name":"B","role":"object"}`, "malformed_request", raster, 400},
		{`{"name":"A","role":"object","anchors":{"door":{"x":null,"y":0,"width":0.1,"height":0.1}}}`, "malformed_request", raster, 400},
		{`{"name":"A","role":"object","anchors":{"door":{"x":0.9,"y":0,"width":0.5,"height":0.1}}}`, "invalid_input", raster, 400},
		{base, "unsupported_media_type", []byte("<svg xmlns='http://www.w3.org/2000/svg'/>"), 415},
		{base, "request_too_large", make([]byte, assets.MaxUploadBytes+1), 413},
	} {
		expectAssetCode(t, post("bad_request", tc.meta, tc.image), tc.status, tc.code)
	}
	// Inject a storage failure between the asset insert and operation record.
	if _, err := store.DB().Exec(`CREATE TRIGGER fail_upload BEFORE INSERT ON library_operations BEGIN SELECT RAISE(ABORT,'fixture'); END`); err != nil {
		t.Fatal(err)
	}
	expectAssetCode(t, post("replay_after_failure", base, raster), 500, "storage_failed")
	if res := assetCall(h, "GET", "/api/asset-library/search?collection=shared", "", "", nil); !strings.Contains(res.Body.String(), `"items":[]`) {
		t.Fatalf("failed registration became visible: %s", res.Body)
	}
	if _, err := store.DB().Exec(`DROP TRIGGER fail_upload`); err != nil {
		t.Fatal(err)
	}
	ct, body := makeUpload(t, "replay_after_failure", base, raster)
	var wg sync.WaitGroup
	out := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); out <- assetCall(h, "POST", "/api/asset-library/uploads", ct, "", body) }()
	}
	wg.Wait()
	close(out)
	ids := map[string]bool{}
	for res := range out {
		expectAssetCode(t, res, 200, "")
		var receipt uploadResult
		decodeJSON(t, res.Body.Bytes(), &receipt)
		ids[receipt.Asset.CatalogID] = true
		if receipt.Asset.MediaType != "image/jpeg" || receipt.Asset.HasAnchors || len(receipt.Asset.Anchors) != 0 {
			t.Fatal("unmarked JPEG must upload unchanged in purpose and without fabricated anchors")
		}
	}
	if len(ids) != 1 {
		t.Fatal(ids)
	}
	expectAssetCode(t, post("second", base, raster), 200, "")
	const search = "/api/asset-library/search?collection=shared&limit=1"
	res := assetCall(h, "GET", search, "", "", nil)
	var page assets.SearchPage
	decodeJSON(t, res.Body.Bytes(), &page)
	if page.NextCursor == "" || len(page.Items) != 1 || page.Facets.Styles[0].Count != 2 {
		t.Fatal(res.Body.String())
	}
	cursor := page.NextCursor
	res = assetCall(h, "GET", search+"&cursor="+cursor, "", "", nil)
	var second assets.SearchPage
	decodeJSON(t, res.Body.Bytes(), &second)
	if len(second.Items) != 1 || second.Items[0].CatalogID == page.Items[0].CatalogID || second.NextCursor != "" {
		t.Fatal(res.Body.String())
	}
	expectAssetCode(t, assetCall(h, "GET", search+"&q=changed&cursor="+cursor, "", "", nil), 400, "asset_cursor_invalid")
	expectAssetCode(t, assetCall(h, "GET", search+"&cursor="+cursor+"bad", "", "", nil), 400, "asset_cursor_invalid")
	expectAssetCode(t, post("third", base, raster), 200, "")
	expectAssetCode(t, assetCall(h, "GET", search+"&cursor="+cursor, "", "", nil), 400, "asset_cursor_invalid")
	expectAssetCode(t, assetCall(h, "GET", search+"&collection=system", "", "", nil), 400, "invalid_input")
}

func TestAssetCursorAcceptsSystemPagination(t *testing.T) {
	_, h := configuredAssetServer(t, filepath.Join(t.TempDir(), "library.db"))
	const route = "/api/asset-library/search?collection=system&limit=1"
	first := assetCall(h, "GET", route, "", "", nil)
	var a, b assets.SearchPage
	if err := json.Unmarshal(first.Body.Bytes(), &a); err != nil || a.NextCursor == "" {
		t.Fatal(first.Body.String())
	}
	second := assetCall(h, "GET", route+"&cursor="+a.NextCursor, "", "", nil)
	decodeJSON(t, second.Body.Bytes(), &b)
	if len(a.Items) != 1 || len(b.Items) != 1 || a.Items[0].CatalogID == b.Items[0].CatalogID {
		t.Fatal(second.Body.String())
	}
}

func TestLibraryUnicodeFacetRoundTrip(t *testing.T) {
	_, h := configuredAssetServer(t, filepath.Join(t.TempDir(), "library.db"))
	// Each ligature expands to three ASCII letters. The last letter
	// brings the accepted facet exactly to the 64-scalar wire limit.
	expanded := strings.Repeat("ffi", 21) + "x"
	valid := strings.Repeat("ﬃ", 21) + "Ｘ"
	over := strings.Repeat("ﬃ", 64)
	post := func(id, category, style string) *httptest.ResponseRecorder {
		t.Helper()
		meta, err := json.Marshal(assets.Metadata{Name: id, Role: "background", Category: category, Style: style})
		if err != nil {
			t.Fatal(err)
		}
		ct, body := makeUpload(t, id, string(meta), fixtureRaster(t, false))
		return assetCall(h, "POST", "/api/asset-library/uploads", ct, "", body)
	}
	expectAssetCode(t, post("oversized_style", "Room", over), 400, "invalid_input")
	expectAssetCode(t, post("oversized_category", over, "Warm"), 400, "invalid_input")
	first := post("fitting_ligatures", valid, valid)
	expectAssetCode(t, first, 200, "")
	var saved uploadResult
	decodeJSON(t, first.Body.Bytes(), &saved)
	expectAssetCode(t, post("other", "Kitchen", "Ink"), 200, "")
	const route = "/api/asset-library/search?collection=shared"
	expectAssetCode(t, assetCall(h, "GET", route+"&style="+url.QueryEscape(over), "", "", nil), 400, "invalid_input")
	expectAssetCode(t, assetCall(h, "GET", route+"&category="+url.QueryEscape(over), "", "", nil), 400, "invalid_input")
	list := assetCall(h, "GET", route, "", "", nil)
	expectAssetCode(t, list, 200, "")
	var page assets.SearchPage
	decodeJSON(t, list.Body.Bytes(), &page)
	for key, facets := range map[string][]assets.Facet{"style": page.Facets.Styles, "category": page.Facets.Categories} {
		var selected string
		for _, facet := range facets {
			if facet.Value == expanded {
				selected = facet.Value
				if facet.Count != 1 {
					t.Fatalf("%s count = %d, want 1", key, facet.Count)
				}
			}
		}
		if selected == "" {
			t.Fatalf("%s missing normalized facet: %+v", key, facets)
		}
		for _, value := range []string{valid, selected} {
			res := assetCall(h, "GET", route+"&"+key+"="+url.QueryEscape(value), "", "", nil)
			expectAssetCode(t, res, 200, "")
			var filtered assets.SearchPage
			decodeJSON(t, res.Body.Bytes(), &filtered)
			if len(filtered.Items) != 1 || filtered.Items[0].CatalogID != saved.Asset.CatalogID {
				t.Fatalf("%s filter returned %+v", key, filtered)
			}
		}
	}
}

func TestBidirectionalAssetSearchUsesSharedRankAndScope(t *testing.T) {
	_, handler := configuredAssetServer(t, filepath.Join(t.TempDir(), "reverse.db"))
	call := func(method, route string, body []byte) *httptest.ResponseRecorder {
		return assetCall(handler, method, route, "application/json", "", body)
	}
	amber := seedAssetWork(t, call, "Amber")
	blue := seedAssetWork(t, call, "Blue")
	amberBase := "/api/works/" + amber.WorkID + "/asset-library"
	blueBase := "/api/works/" + blue.WorkID + "/asset-library"
	const sharedBase = "/api/asset-library"
	const query = "quiet bookshop exterior"
	post := func(base, request string, meta assets.Metadata) string {
		t.Helper()
		raw, err := json.Marshal(meta)
		if err != nil {
			t.Fatal(err)
		}
		ct, body := makeUpload(t, request, string(raw), fixtureRaster(t, false))
		res := assetCall(handler, "POST", base+"/uploads", ct, "", body)
		expectAssetCode(t, res, 200, "")
		var result uploadResult
		decodeJSON(t, res.Body.Bytes(), &result)
		return result.Asset.CatalogID
	}
	exact := post(sharedBase, "exact_bookshop", assets.Metadata{Name: query, Category: "Outdoor", Role: "background", Style: "Clear"})
	post(sharedBase, "ignored_object", assets.Metadata{Name: "bookshop", Role: "object", Category: "Object"})
	private := post(amberBase, "private_bookshop", assets.Metadata{Name: "bookshop", Category: "Private", Role: "background", Style: "Ink"})
	search := func(route string) assets.SearchPage {
		t.Helper()
		res := call("GET", route, nil)
		expectAssetCode(t, res, 200, "")
		var out assets.SearchPage
		decodeJSON(t, res.Body.Bytes(), &out)
		return out
	}
	filter := "q=" + url.QueryEscape(query) + "&role=background"
	route := blueBase + "/search?collection=available&limit=1&" + filter
	first := search(route)
	if len(first.Items) != 1 || first.Items[0].CatalogID != exact || first.NextCursor == "" ||
		len(first.Facets.Roles) != 1 || first.Facets.Roles[0].Count != 2 ||
		len(first.Facets.Categories) != 2 || first.Facets.Categories[0].Value != "bookshop" ||
		first.Facets.Categories[1].Value != "outdoor" {
		t.Fatalf("direct hit should rank first with only visible background facets: %+v", first)
	}
	second := search(route + "&cursor=" + url.QueryEscape(first.NextCursor))
	if len(second.Items) != 1 || second.Items[0].CatalogID != "bookshop_v1" || second.NextCursor != "" {
		t.Fatalf("bundled reverse hit should occupy the second page: %+v", second)
	}
	expectAssetCode(t, call("GET", strings.Replace(route, "quiet+", "other+", 1)+"&cursor="+url.QueryEscape(first.NextCursor), nil), 400, "asset_cursor_invalid")

	owner := search(amberBase + "/search?collection=available&" + filter)
	visible := map[string]bool{}
	for _, item := range owner.Items {
		visible[item.CatalogID] = true
	}
	if len(visible) != 3 || !visible[private] || !visible[exact] || !visible["bookshop_v1"] ||
		owner.Items[0].CatalogID != exact {
		t.Fatalf("owner scope or exact-before-reverse ranking changed: %+v", owner)
	}
	privatePage := search(amberBase + "/search?collection=story&" + filter + "&category=private&style=ink")
	if len(privatePage.Items) != 1 || privatePage.Items[0].CatalogID != private {
		t.Fatalf("exact filters excluded authorized reverse hit: %+v", privatePage)
	}
	if got := search(amberBase + "/search?collection=story&" + filter + "&category=private&style=dark+ink"); len(got.Items) != 0 {
		t.Fatalf("reverse query matching loosened an exact style filter: %+v", got)
	}
}
