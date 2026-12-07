//go:build loreframe_embed

package main

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/rynvaro/loreframe/internal/assets"
)

func TestReleaseEmbedsFrontendAndApprovedAssets(t *testing.T) {
	if bundledCatalog == nil || bundledWeb == nil {
		t.Fatal("embedded release defaults were not installed")
	}
	index, err := fs.ReadFile(bundledWeb, "index.html")
	if err != nil || !bytes.Contains(index, []byte("/assets/")) {
		t.Fatalf("production index is missing or does not reference built assets: %v", err)
	}
	cat, err := assets.LoadEmbedded(bundledCatalog)
	if err != nil {
		t.Fatal(err)
	}
	catalogPath := filepath.Join("..", "..", "assets", "catalog.json")
	disk, err := assets.Load(catalogPath)
	if err != nil {
		t.Fatal(err)
	}
	if cat.Root() != "" || !slices.Equal(cat.IDs(), disk.IDs()) {
		t.Fatalf("embedded catalog IDs %v differ from disk %v", cat.IDs(), disk.IDs())
	}
	for _, id := range disk.IDs() {
		e, _ := disk.Entry(id)
		want, err := os.ReadFile(filepath.Join(filepath.Dir(catalogPath), e.Path))
		if err != nil {
			t.Fatal(err)
		}
		got, err := cat.Read(id)
		if err != nil || !bytes.Equal(want, got) {
			t.Fatalf("embedded %s differs from the approved source: %v", id, err)
		}
		if _, err := cat.Resolve(id); err == nil {
			t.Fatalf("embedded %s unexpectedly resolved to a disk path", id)
		}
	}
}
