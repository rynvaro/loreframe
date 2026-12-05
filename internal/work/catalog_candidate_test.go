package work_test

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/work"
)

func hasCandidateDetail(err error, path, code string) bool {
	var ve *work.ValidationError
	if !errors.As(err, &ve) || ve.Phase != work.PhaseCandidate {
		return false
	}
	for _, d := range ve.Details {
		if d.Path == path && d.Code == code {
			return true
		}
	}
	return false
}

// Review P1-1: candidates are validated against the real approved
// catalog, as a manual save or proposal does.
func TestApplyBatchWithRepoCatalog(t *testing.T) {
	cat, err := assets.Load(filepath.Join("..", "..", "assets", "catalog.json"))
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "works", "quiet-bookshop", "work.json"))
	if err != nil {
		t.Fatal(err)
	}
	base, err := work.DecodeAndValidate(data, cat)
	if err != nil {
		t.Fatalf("base fixture: %v", err)
	}

	asset := func(catalogID string) []work.Operation {
		return []work.Operation{{Op: work.OpUpsertAsset, ID: "extra_art", Asset: &work.AssetRef{Kind: "image", CatalogID: catalogID}}}
	}
	cand, err := work.ApplyBatch(base, asset("parcel_v1"), cat)
	if err != nil {
		t.Fatalf("approved asset rejected: %v", err)
	}
	if got := cand.Assets["extra_art"].CatalogID; got != "parcel_v1" {
		t.Fatalf("asset catalogId = %q, want parcel_v1", got)
	}
	if _, err := work.ApplyBatch(base, asset("missing_v9"), cat); !hasCandidateDetail(err, "assets.extra_art.catalogId", work.CodeInvalidAsset) {
		t.Fatalf("want candidate-phase invalid_asset for an unapproved catalog ID, got %v", err)
	}

	var scenes []string
	for id, p := range base.Pages {
		if p.Layout.Kind == work.LayoutScene {
			scenes = append(scenes, id)
		}
	}
	if len(scenes) == 0 {
		t.Fatal("fixture has no scene page")
	}
	sort.Strings(scenes)
	p := base.Pages[scenes[0]]
	layout := p.Layout
	layout.AspectRatio = 2.0
	ops := []work.Operation{{Op: work.OpUpsertPage, ID: scenes[0], Page: &work.PageHeader{Title: p.Title, Layout: layout}}}
	if _, err := work.ApplyBatch(base, ops, cat); !hasCandidateDetail(err, "pages."+scenes[0]+".layout.aspectRatio", work.CodeInvalidGeometry) {
		t.Fatalf("want candidate-phase invalid_geometry for a mismatched aspect ratio, got %v", err)
	}
}
