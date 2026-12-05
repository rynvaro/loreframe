package httpapi

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCapabilities checks the frozen descriptor set comes from the
// work package, so the validator, the endpoint and the creator agent
// agree by construction.
func TestCapabilities(t *testing.T) {
	ts := newTestServer(t)
	status, data, _ := ts.do(t, http.MethodGet, "/api/capabilities", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, body = %s", status, data)
	}
	var caps capabilityResponse
	decodeJSON(t, data, &caps)
	if caps.SchemaVersion != 1 {
		t.Errorf("schemaVersion = %d, want 1", caps.SchemaVersion)
	}
	if len(caps.Layouts) == 0 || len(caps.Components) == 0 || len(caps.Effects) == 0 || len(caps.VariableTypes) == 0 {
		t.Errorf("capabilities = %+v, want non-empty descriptor sets", caps)
	}
	// The endpoint must not leak internal limits as capabilities.
	if strings.Contains(string(data), "max") {
		t.Errorf("capabilities body mentions limits: %s", data)
	}
}

// TestAssetList checks the approved-catalog listing.
func TestAssetList(t *testing.T) {
	ts := newTestServer(t)
	status, data, _ := ts.do(t, http.MethodGet, "/api/assets", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, body = %s", status, data)
	}
	var list listResponse[assetSummary]
	decodeJSON(t, data, &list)
	if len(list.Items) < 1 {
		t.Fatalf("items = %+v, want the approved catalog", list)
	}
	var found *assetSummary
	for i := range list.Items {
		if list.Items[i].CatalogID == "bookshop_v1" {
			found = &list.Items[i]
		}
	}
	if found == nil {
		t.Fatalf("bookshop_v1 not listed: %+v", list.Items)
	}
	if found.Kind != "image" || found.Width != 1500 || found.Height != 1000 || found.AspectRatio != 1.5 {
		t.Errorf("bookshop_v1 = %+v, want image 1500x1000 aspect 1.5", found)
	}
	if found.Description == "" || len(found.Anchors) == 0 {
		t.Errorf("bookshop_v1 missing description/anchors: %+v", found)
	}
	// No filesystem paths leak into the listing.
	if strings.Contains(string(data), "/") && strings.Contains(string(data), "assets/") {
		t.Errorf("asset list leaks a path: %s", data)
	}
}

// TestAssetBytes checks immutable byte serving and safe headers.
func TestAssetBytes(t *testing.T) {
	ts := newTestServer(t)
	want, err := os.ReadFile(filepath.Join("..", "..", "assets", "backgrounds", "bookshop.svg"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	status, data, h := ts.do(t, http.MethodGet, "/api/assets/bookshop_v1", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, body = %s", status, data)
	}
	if string(data) != string(want) {
		t.Errorf("asset bytes differ from the catalog file (%d vs %d bytes)", len(data), len(want))
	}
	if ct := h.Get("Content-Type"); ct != "image/svg+xml" {
		t.Errorf("Content-Type = %s, want image/svg+xml", ct)
	}
	if etag := h.Get("ETag"); !strings.HasPrefix(etag, `"sha256:`) {
		t.Errorf("ETag = %s, want a sha256 digest", etag)
	}
	if cc := h.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("Cache-Control = %s, want immutable", cc)
	}
	if v := h.Get("X-Content-Type-Options"); v != "nosniff" {
		t.Errorf("X-Content-Type-Options = %s, want nosniff", v)
	}
	if csp := h.Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") {
		t.Errorf("Content-Security-Policy = %s, want sandbox", csp)
	}
}

// TestAssetNotFound covers unknown IDs and traversal attempts: the
// catalog ID is a lookup key, never a path, so nothing outside the
// catalog is reachable.
func TestAssetNotFound(t *testing.T) {
	ts := newTestServer(t)
	for _, id := range []string{
		"nope",
		"..%2F..%2Fcatalog.json",
		"bookshop_v1%2F..%2F..%2Fetc%2Fpasswd",
		"bookshop_v1%00",
	} {
		status, data, _ := ts.do(t, http.MethodGet, "/api/assets/"+id, nil, nil)
		if status == http.StatusOK {
			t.Errorf("asset %q: status 200, want an error", id)
		}
		if status == http.StatusNotFound {
			if got := decodeError(t, data); got.Error.Code != "asset_not_found" {
				t.Errorf("asset %q: code = %s, want asset_not_found", id, got.Error.Code)
			}
		}
	}
}

// TestAssetDigestMismatch proves a file changed after catalog load
// fails closed with storage_failed instead of serving unpinned
// bytes. The tampered catalog is a temp copy; the repo catalog is
// never touched.
func TestAssetDigestMismatch(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join("..", "..", "assets")
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatalf("read assets dir: %v", err)
	}
	for _, e := range entries {
		if e.IsDir() {
			sub, err := os.ReadDir(filepath.Join(src, e.Name()))
			if err != nil {
				t.Fatalf("read %s: %v", e.Name(), err)
			}
			if err := os.MkdirAll(filepath.Join(dir, e.Name()), 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			for _, f := range sub {
				data, err := os.ReadFile(filepath.Join(src, e.Name(), f.Name()))
				if err != nil {
					t.Fatalf("read file: %v", err)
				}
				if err := os.WriteFile(filepath.Join(dir, e.Name(), f.Name()), data, 0o644); err != nil {
					t.Fatalf("write file: %v", err)
				}
			}
			continue
		}
		data, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatalf("read file: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, e.Name()), data, 0o644); err != nil {
			t.Fatalf("write file: %v", err)
		}
	}
	// Load the clean catalog first, then tamper with one SVG: the
	// catalog load verifies digests, but every Read re-verifies, so
	// a file changed after load must fail closed at serve time.
	ts := newTestServerWithCatalog(t, filepath.Join(dir, "catalog.json"), nil)
	svgPath := filepath.Join(dir, "backgrounds", "bookshop.svg")
	f, err := os.OpenFile(svgPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open svg: %v", err)
	}
	if _, err := f.WriteString("\n<!-- tampered -->"); err != nil {
		t.Fatalf("tamper svg: %v", err)
	}
	_ = f.Close()

	status, data, _ := ts.do(t, http.MethodGet, "/api/assets/bookshop_v1", nil, nil)
	if status != http.StatusInternalServerError {
		t.Fatalf("tampered asset: status = %d, body = %s", status, data)
	}
	if got := decodeError(t, data); got.Error.Code != "storage_failed" {
		t.Errorf("code = %s, want storage_failed", got.Error.Code)
	}
}
