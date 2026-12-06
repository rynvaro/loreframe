package agent

import (
	"testing"

	"github.com/rynvaro/loreframe/internal/work"
)

func TestUsesChosenAssetInAffectedVisualResource(t *testing.T) {
	scene := func(asset string, elements ...work.Element) work.Page {
		return work.Page{Title: "Scene", Layout: work.Layout{BackgroundAssetID: asset}, Elements: elements}
	}
	button := work.Element{ID: "go", Kind: work.ElementButton, ActionID: "enter"}
	navigate := func(page string) work.Action {
		return work.Action{Effects: []work.Effect{{Kind: work.EffectNavigate, PageID: page}}}
	}
	fixture := func() *work.WorkDefinition {
		return &work.WorkDefinition{
			Pages:   map[string]work.Page{"coast": scene("chosen"), "other": scene("other"), "chat": {}},
			Assets:  map[string]work.AssetRef{"chosen": {CatalogID: "exact"}, "other": {CatalogID: "substitute"}},
			Actions: map[string]work.Action{},
		}
	}
	for _, tt := range []struct {
		name string
		edit func(base, candidate *work.WorkDefinition)
		want bool
	}{
		{"independent backgrounds can change together", func(_, d *work.WorkDefinition) {
			d.Pages["new-coast"] = scene("chosen")
			d.Pages["new-town"] = scene("other")
		}, true},
		{"hotspot on existing chosen background", func(_, d *work.WorkDefinition) {
			d.Pages["coast"] = scene("chosen", work.Element{ID: "door", Kind: work.ElementHotspot})
		}, true},
		{"new entrance into existing chosen scene", func(_, d *work.WorkDefinition) {
			d.Pages["chat"] = work.Page{Elements: []work.Element{button}}
			d.Actions["enter"] = navigate("coast")
		}, true},
		{"retarget attached navigation into existing chosen scene", func(b, d *work.WorkDefinition) {
			b.Pages["chat"] = work.Page{Elements: []work.Element{button}}
			d.Pages["chat"] = b.Pages["chat"]
			b.Actions["enter"] = navigate("other")
			d.Actions["enter"] = navigate("coast")
		}, true},
		{"substitution while the exact image is elsewhere unchanged", func(_, d *work.WorkDefinition) {
			d.Pages["new-coast"] = scene("other")
		}, false},
		{"unused work reference", func(_, d *work.WorkDefinition) {
			d.Assets["unused"] = work.AssetRef{CatalogID: "exact"}
		}, false},
		{"unused navigation action", func(_, d *work.WorkDefinition) {
			d.Actions["enter"] = navigate("coast")
		}, false},
		{"existing route is not an excuse for an unrelated edit", func(b, d *work.WorkDefinition) {
			b.Pages["chat"] = work.Page{Elements: []work.Element{button}}
			d.Pages["chat"] = b.Pages["chat"]
			b.Actions["enter"] = navigate("coast")
			d.Actions["enter"] = navigate("coast")
			d.Pages["new-town"] = scene("other")
		}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			base, candidate := fixture(), fixture()
			tt.edit(base, candidate)
			if got := usesChosenAsset(base, candidate, "exact", "background"); got != tt.want {
				t.Fatalf("usesChosenAsset = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestUsesChosenAssetMatchesVisualRole(t *testing.T) {
	base := &work.WorkDefinition{}
	candidate := &work.WorkDefinition{
		Assets: map[string]work.AssetRef{"art": {CatalogID: "exact"}},
		Pages:  map[string]work.Page{"room": {Elements: []work.Element{{ID: "picture", Kind: work.ElementImage, AssetID: "art"}}}},
	}
	if !usesChosenAsset(base, candidate, "exact", "object") || usesChosenAsset(base, candidate, "exact", "background") {
		t.Fatal("an image element qualifies only in the object role")
	}
}
