package player

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rynvaro/loreframe/internal/work"
)

// loadPageViewFixture parses one reviewed PageView wire fixture.
func loadPageViewFixture(t *testing.T, name string) *PageView {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "pageview", name))
	if err != nil {
		t.Fatal(err)
	}
	var view PageView
	if err := json.Unmarshal(data, &view); err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	return &view
}

// R-06/07: the chat PageView at session start carries the
// character display data, the visible button with enabled state,
// and no actionId anywhere.
func TestPageViewChat(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	view := res.View
	if view.SchemaVersion != 1 || view.RevisionID != "rev_1" || view.StateSequence != 0 {
		t.Fatalf("view header = %+v, want schema 1 rev_1 sequence 0", view)
	}
	if view.Page.ID != "chat" || view.Page.Title != "Messages" {
		t.Fatalf("page = %+v, want chat/Messages", view.Page)
	}
	if view.Page.Layout.Kind != "chat" || view.Page.Layout.CharacterID != "keeper" {
		t.Fatalf("layout = %+v, want chat with character keeper", view.Page.Layout)
	}
	if view.Character == nil || view.Character.ID != "keeper" || view.Character.Name != "Avery" {
		t.Fatalf("character = %+v, want keeper/Avery", view.Character)
	}
	if len(view.Page.Elements) != 1 {
		t.Fatalf("elements = %+v, want exactly the visit button", view.Page.Elements)
	}
	el := view.Page.Elements[0]
	if el.ID != "visit" || el.Kind != "button" || el.Label != "Visit the shop" {
		t.Fatalf("element = %+v, want the visit button", el)
	}
	if !el.Visible || el.Enabled == nil || !*el.Enabled {
		t.Fatalf("element = %+v, want visible and enabled", el)
	}
	assertNoActionID(t, view)
}

// R-06: state changes update visibility and enabled state from
// the server projection. Before delivery the parcel image is
// omitted entirely (including its asset reference); after delivery
// it appears and the counter is disabled.
func TestPageViewVisibilityAndEnabled(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	mustActivate(t, svc, res.SessionID, visitReq(0, "a-1"))

	before := mustInspect(t, svc, res.SessionID).View
	if findElement(before, "parcel_image") != nil {
		t.Fatal("parcel_image must be omitted before delivery")
	}
	if _, ok := before.Assets["parcel_art"]; ok {
		t.Fatal("parcel_art must not be resolved before delivery")
	}
	if el := findElement(before, "counter"); el == nil || el.Enabled == nil || !*el.Enabled {
		t.Fatalf("counter = %+v, want visible and enabled before delivery", el)
	}

	mustActivate(t, svc, res.SessionID, deliverReq(1, "a-2"))
	after := mustInspect(t, svc, res.SessionID).View
	if el := findElement(after, "parcel_image"); el == nil || !el.Visible || el.Enabled != nil {
		t.Fatalf("parcel_image = %+v, want visible with no enabled field", el)
	}
	if el := findElement(after, "counter"); el == nil || el.Enabled == nil || *el.Enabled {
		t.Fatalf("counter = %+v, want visible and disabled after delivery", el)
	}
	if el := findElement(after, "return"); el == nil || el.Enabled == nil || !*el.Enabled {
		t.Fatalf("return = %+v, want visible and enabled", el)
	}
	if _, ok := after.Assets["parcel_art"]; !ok {
		t.Fatal("parcel_art must be resolved after delivery")
	}
	if _, ok := after.Assets["shop_art"]; !ok {
		t.Fatal("shop_art must be resolved for the scene background")
	}
	assertNoActionID(t, after)
	// No filesystem path is ever exposed.
	if strings.Contains(string(mustJSON(t, after)), "backgrounds/") || strings.Contains(string(mustJSON(t, after)), "objects/") {
		t.Fatal("view exposes a filesystem path")
	}
}

func findElement(view *PageView, id string) *ViewElement {
	for i := range view.Page.Elements {
		if view.Page.Elements[i].ID == id {
			return &view.Page.Elements[i]
		}
	}
	return nil
}

// assertNoActionID fails when the marshaled view contains an
// actionId anywhere, even for visible interactive elements.
func assertNoActionID(t *testing.T, view *PageView) {
	t.Helper()
	if strings.Contains(string(mustJSON(t, view)), "actionId") {
		t.Fatalf("view contains actionId: %s", mustJSON(t, view))
	}
}

// The reviewed PageView wire fixtures for T11: the builder output
// for the Quiet Bookshop fixture must match the checked-in files
// exactly.
func TestPageViewGoldenFixtures(t *testing.T) {
	svc, _, _, _ := testService(t, Config{})
	res := mustStart(t, svc, "work_1", "rev_1")
	assertGolden(t, "chat.json", res.View)
	mustActivate(t, svc, res.SessionID, visitReq(0, "g-1"))
	mustActivate(t, svc, res.SessionID, deliverReq(1, "g-2"))
	assertGolden(t, "shop.json", mustInspect(t, svc, res.SessionID).View)
}

func assertGolden(t *testing.T, name string, got *PageView) {
	t.Helper()
	want := loadPageViewFixture(t, name)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PageView %s mismatch:\n got: %s\nwant: %s", name, mustJSON(t, got), mustJSON(t, want))
	}
}

// R-09: a missing approved asset fails clearly at projection
// time instead of exposing a misleading hotspot over missing art.
// An asset-bearing view requires a resolving catalog: without one
// the view fails instead of silently omitting asset metadata.
// A view with no asset references still builds without a catalog.
func TestPageViewMissingAsset(t *testing.T) {
	fix := loadFixture(t)
	def := *fix.def
	assets := make(map[string]work.AssetRef, len(fix.def.Assets))
	for k, v := range fix.def.Assets {
		assets[k] = v
	}
	assets["shop_art"] = work.AssetRef{Kind: "image", CatalogID: "missing_v1"}
	def.Assets = assets
	state := GameState{CurrentPageID: "shop", Values: map[string]any{"parcelDelivered": false}, StateSequence: 0}
	_, err := BuildPageView(&def, "rev_1", "shop", state, fix.catalog)
	if !hasCode(err, CodeExecutionFailed) {
		t.Fatalf("err = %v, want execution_failed for an unapproved asset", err)
	}
	// Without a catalog an asset-bearing view fails clearly.
	if _, err := BuildPageView(&def, "rev_1", "shop", state, nil); !hasCode(err, CodeExecutionFailed) {
		t.Fatalf("view without a catalog = %v, want execution_failed for an asset-bearing page", err)
	}
	// The chat page carries no asset references (the keeper has no
	// avatar), so it still builds without a catalog.
	chat := GameState{CurrentPageID: "chat", Values: map[string]any{"parcelDelivered": false}, StateSequence: 0}
	if _, err := BuildPageView(&def, "rev_1", "chat", chat, nil); err != nil {
		t.Fatalf("asset-free view without a catalog: %v", err)
	}
}
