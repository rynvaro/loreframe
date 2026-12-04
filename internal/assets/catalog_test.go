package assets

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rynvaro/loreframe/internal/work"
)

// repoCatalog loads the real repository catalog.
func repoCatalog(t *testing.T) *Catalog {
	t.Helper()
	c, err := Load(filepath.Join("..", "..", "assets", "catalog.json"))
	if err != nil {
		t.Fatalf("Load(repo catalog): %v", err)
	}
	return c
}

func TestLoadRepoCatalog(t *testing.T) {
	c := repoCatalog(t)
	if c.Len() != 2 {
		t.Errorf("Len() = %d, want 2", c.Len())
	}
	if got := c.IDs(); len(got) != 2 || got[0] != "bookshop_v1" || got[1] != "parcel_v1" {
		t.Errorf("IDs() = %v, want [bookshop_v1 parcel_v1]", got)
	}
	shop, ok := c.Entry("bookshop_v1")
	if !ok {
		t.Fatal("Entry(bookshop_v1) = not found")
	}
	if shop.Width != 1500 || shop.Height != 1000 || shop.AspectRatio != 1.5 {
		t.Errorf("bookshop_v1 geometry = %dx%d aspect %v, want 1500x1000 aspect 1.5", shop.Width, shop.Height, shop.AspectRatio)
	}
	if _, ok := shop.Anchors["counter"]; !ok {
		t.Error("bookshop_v1 has no counter anchor")
	}
	if shop.Anchors["counter"] != (work.Rect{X: 0.3, Y: 0.55, Width: 0.4, Height: 0.2}) {
		t.Errorf("counter anchor = %+v, want the fixture hotspot rect", shop.Anchors["counter"])
	}
	info, ok := c.Lookup("bookshop_v1")
	if !ok {
		t.Fatal("Lookup(bookshop_v1) = not found")
	}
	if info.Kind != "image" || info.AspectRatio != 1.5 {
		t.Errorf("Lookup(bookshop_v1) = %+v, want image aspect 1.5", info)
	}
	if _, ok := c.Lookup("missing"); ok {
		t.Error("Lookup(missing) = found, want not found")
	}
	path, err := c.Resolve("parcel_v1")
	if err != nil {
		t.Fatalf("Resolve(parcel_v1): %v", err)
	}
	if !strings.HasSuffix(path, filepath.Join("assets", "objects", "parcel.svg")) {
		t.Errorf("Resolve(parcel_v1) = %q, want a path under assets/objects", path)
	}
	if _, err := c.Resolve("missing"); err == nil {
		t.Error("Resolve(missing) = nil error, want error")
	}
}

func TestRepoCatalogValidatesQuietBookshop(t *testing.T) {
	c := repoCatalog(t)
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "works", "quiet-bookshop", "work.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	def, err := work.DecodeAndValidate(data, c)
	if err != nil {
		t.Fatalf("DecodeAndValidate(quiet bookshop with repo catalog): %v", err)
	}
	if def.Title != "The Quiet Bookshop" {
		t.Errorf("title = %q, want %q", def.Title, "The Quiet Bookshop")
	}
}

// writeTestCatalog creates a temporary catalog directory with one
// SVG asset and returns the manifest path. mutate may change the
// manifest text or the asset bytes before Load.
func writeTestCatalog(t *testing.T, mutate func(dir string)) string {
	t.Helper()
	dir := t.TempDir()
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="400" height="200" viewBox="0 0 400 200"><rect width="400" height="200" fill="#fff"/></svg>`
	if err := os.WriteFile(filepath.Join(dir, "art.svg"), []byte(svg), 0o644); err != nil {
		t.Fatalf("write svg: %v", err)
	}
	sum := sha256.Sum256([]byte(svg))
	manifest := fmt.Sprintf(`{"version": 1, "assets": {"art_v1": {"kind": "image", "path": "art.svg", "digest": "sha256:%s", "width": 400, "height": 200, "aspectRatio": 2.0, "description": "Test art."}}}`,
		hex.EncodeToString(sum[:]))
	if err := os.WriteFile(filepath.Join(dir, "catalog.json"), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if mutate != nil {
		mutate(dir)
	}
	return filepath.Join(dir, "catalog.json")
}

func TestLoadRejects(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(dir string)
	}{
		{"missing file", func(dir string) {
			_ = os.Remove(filepath.Join(dir, "art.svg"))
		}},
		{"digest mismatch", func(dir string) {
			_ = os.WriteFile(filepath.Join(dir, "art.svg"), []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="1" height="1"/>`), 0o644)
		}},
		{"not svg", func(dir string) {
			// Keep the digest valid by rewriting the manifest too.
			data := []byte(`<html></html>`)
			_ = os.WriteFile(filepath.Join(dir, "art.svg"), data, 0o644)
			sum := sha256.Sum256(data)
			manifest := fmt.Sprintf(`{"version": 1, "assets": {"art_v1": {"kind": "image", "path": "art.svg", "digest": "sha256:%s", "width": 400, "height": 200, "aspectRatio": 2.0}}}`,
				hex.EncodeToString(sum[:]))
			_ = os.WriteFile(filepath.Join(dir, "catalog.json"), []byte(manifest), 0o644)
		}},
		{"traversal path", func(dir string) {
			data, _ := os.ReadFile(filepath.Join(dir, "catalog.json"))
			_ = os.WriteFile(filepath.Join(dir, "catalog.json"), []byte(strings.Replace(string(data), `"art.svg"`, `"../art.svg"`, 1)), 0o644)
		}},
		{"absolute path", func(dir string) {
			data, _ := os.ReadFile(filepath.Join(dir, "catalog.json"))
			_ = os.WriteFile(filepath.Join(dir, "catalog.json"), []byte(strings.Replace(string(data), `"art.svg"`, `"/etc/passwd"`, 1)), 0o644)
		}},
		{"wrong kind", func(dir string) {
			data, _ := os.ReadFile(filepath.Join(dir, "catalog.json"))
			_ = os.WriteFile(filepath.Join(dir, "catalog.json"), []byte(strings.Replace(string(data), `"image"`, `"video"`, 1)), 0o644)
		}},
		{"aspect mismatch", func(dir string) {
			data, _ := os.ReadFile(filepath.Join(dir, "catalog.json"))
			_ = os.WriteFile(filepath.Join(dir, "catalog.json"), []byte(strings.Replace(string(data), `"aspectRatio": 2.0`, `"aspectRatio": 1.0`, 1)), 0o644)
		}},
		{"bad version", func(dir string) {
			data, _ := os.ReadFile(filepath.Join(dir, "catalog.json"))
			_ = os.WriteFile(filepath.Join(dir, "catalog.json"), []byte(strings.Replace(string(data), `"version": 1`, `"version": 2`, 1)), 0o644)
		}},
		{"unknown field", func(dir string) {
			data, _ := os.ReadFile(filepath.Join(dir, "catalog.json"))
			_ = os.WriteFile(filepath.Join(dir, "catalog.json"), []byte(strings.Replace(string(data), `"description": "Test art."`, `"description": "Test art.", "surprise": true`, 1)), 0o644)
		}},
		{"bad anchor", func(dir string) {
			data, _ := os.ReadFile(filepath.Join(dir, "catalog.json"))
			_ = os.WriteFile(filepath.Join(dir, "catalog.json"), []byte(strings.Replace(string(data), `"description": "Test art."`, `"description": "Test art.", "anchors": {"bad": {"x": 0.9, "y": 0.9, "width": 0.5, "height": 0.5}}`, 1)), 0o644)
		}},
		{"duplicate key", func(dir string) {
			data, _ := os.ReadFile(filepath.Join(dir, "catalog.json"))
			_ = os.WriteFile(filepath.Join(dir, "catalog.json"), []byte(strings.Replace(string(data), `"version": 1`, `"version": 1, "version": 1`, 1)), 0o644)
		}},
	}
	for _, tc := range cases {
		path := writeTestCatalog(t, tc.mutate)
		if _, err := Load(path); err == nil {
			t.Errorf("Load(%s) = nil error, want error", tc.name)
		}
	}
	// The unmutated catalog loads.
	if _, err := Load(writeTestCatalog(t, nil)); err != nil {
		t.Errorf("Load(valid test catalog): %v", err)
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("Load(missing file) = nil error, want error")
	}
}

func TestResolveStaysInsideRoot(t *testing.T) {
	dir := t.TempDir()
	// A symlink inside the catalog root pointing outside must not
	// resolve outside the root.
	outside := filepath.Join(t.TempDir(), "outside.svg")
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"/>`
	if err := os.WriteFile(outside, []byte(svg), 0o644); err != nil {
		t.Fatalf("write outside svg: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.svg")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	sum := sha256.Sum256([]byte(svg))
	manifest := fmt.Sprintf(`{"version": 1, "assets": {"link_v1": {"kind": "image", "path": "link.svg", "digest": "sha256:%s", "width": 10, "height": 10, "aspectRatio": 1.0}}}`,
		hex.EncodeToString(sum[:]))
	if err := os.WriteFile(filepath.Join(dir, "catalog.json"), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if _, err := Load(filepath.Join(dir, "catalog.json")); err == nil {
		t.Error("Load(symlink escaping root) = nil error, want error")
	}
}
