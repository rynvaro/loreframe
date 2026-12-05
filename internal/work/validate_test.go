package work

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestValidateValidFixtures(t *testing.T) {
	for _, name := range []string{"valid-full.json"} {
		def, err := Decode(loadFixture(t, name))
		if err != nil {
			t.Fatalf("Decode(%s): %v", name, err)
		}
		if err := Validate(def, nil); err != nil {
			t.Errorf("Validate(%s): %v", name, err)
		}
	}
	def, err := Decode(loadQuietBookshop(t))
	if err != nil {
		t.Fatalf("Decode(quiet bookshop): %v", err)
	}
	if err := Validate(def, nil); err != nil {
		t.Errorf("Validate(quiet bookshop): %v", err)
	}
}

func TestValidateInvalidFixtures(t *testing.T) {
	cases := []struct {
		fixture string
		path    string
		code    string
	}{
		{"unsupported-schema.json", "schemaVersion", CodeUnsupportedSchema},
		{"dangling-action.json", "pages.chat.elements[0].actionId", CodeInvalidReference},
		{"dangling-page.json", "actions.go_shop.effects[0].pageId", CodeInvalidReference},
		{"dangling-asset.json", "pages.chat.elements[2].assetId", CodeInvalidReference},
		{"dangling-variable.json", "actions.deliver.when.all[0].variable", CodeInvalidReference},
		{"invalid-geometry.json", "pages.shop.elements[0].rect", CodeInvalidGeometry},
		{"invalid-rect-negative.json", "pages.shop.elements[0].rect", CodeInvalidGeometry},
		{"hotspot-in-chat.json", "pages.chat.elements[3].kind", CodeInvalidElement},
		{"image-no-rect-scene.json", "pages.shop.elements[1].rect", CodeInvalidElement},
		{"button-no-label.json", "pages.chat.elements[0].label", CodeInvalidElement},
		{"invalid-variable-default.json", "variables.metKeeper.default", CodeInvalidType},
		{"invalid-integer-default.json", "variables.booksRead.default", CodeInvalidType},
		{"unsafe-integer-default.json", "variables.booksRead.default", CodeInvalidType},
		{"nonfinite-number.json", "variables.warmth.default", CodeInvalidType},
		{"invalid-effect.json", "actions.deliver.effects[0].variable", CodeInvalidReference},
		{"wrong-type-effect.json", "actions.deliver.effects[0].value", CodeInvalidType},
		{"empty-keywords.json", "worldbook.delivery.keywords", CodeInvalidInput},
		{"empty-condition.json", "pages.shop.elements[1].visibleWhen", CodeInvalidInput},
		{"duplicate-element-id.json", "pages.chat.elements[3].id", CodeDuplicateKey},
		{"bad-id.json", "pages.bad id", CodeInvalidInput},
		{"unknown-layout.json", "pages.chat.layout.kind", CodeInvalidInput},
		{"unknown-element-kind.json", "pages.chat.elements[1].kind", CodeInvalidInput},
		{"unknown-effect-kind.json", "actions.go_shop.effects[0].kind", CodeInvalidInput},
		{"scene-bad-aspect.json", "pages.shop.layout.aspectRatio", CodeInvalidGeometry},
		{"chat-with-rect.json", "pages.chat.elements[0].rect", CodeInvalidElement},
		{"empty-action-effects.json", "actions.go_shop.effects", CodeInvalidInput},
		{"empty-title.json", "title", CodeInvalidInput},
	}
	for _, tc := range cases {
		def, err := Decode(loadFixture(t, tc.fixture))
		if err != nil {
			t.Fatalf("Decode(%s): %v", tc.fixture, err)
		}
		err = Validate(def, nil)
		if err == nil {
			t.Errorf("Validate(%s) = nil error, want %s at %s", tc.fixture, tc.code, tc.path)
			continue
		}
		if !hasPathCode(err, tc.path, tc.code) {
			t.Errorf("Validate(%s): codes = %v, want %s at %s", tc.fixture, errorCodes(err), tc.code, tc.path)
		}
	}
}

func TestValidateMissingCatalogAsset(t *testing.T) {
	// Without a catalog the reference is internal-only: the asset key
	// exists, so validation passes.
	def, err := Decode(loadFixture(t, "missing-catalog-asset.json"))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if err := Validate(def, nil); err != nil {
		t.Errorf("Validate without catalog: %v", err)
	}
	// With a catalog that lacks the catalogId it must fail clearly.
	catalog := fakeCatalog{ids: map[string]AssetInfo{
		"bookshop_v1": {CatalogID: "bookshop_v1", Kind: "image", Width: 1500, Height: 1000, AspectRatio: 1.5},
	}}
	if err := Validate(def, catalog); !hasPathCode(err, "assets.parcel_art.catalogId", CodeInvalidAsset) {
		t.Errorf("Validate with catalog: codes = %v, want %s at assets.parcel_art.catalogId", errorCodes(err), CodeInvalidAsset)
	}
}

func TestValidateAspectRatioAgainstCatalog(t *testing.T) {
	catalog := fakeCatalog{ids: map[string]AssetInfo{
		"bookshop_v1": {CatalogID: "bookshop_v1", Kind: "image", Width: 1500, Height: 1000, AspectRatio: 1.5},
		"parcel_v1":   {CatalogID: "parcel_v1", Kind: "image", Width: 300, Height: 250, AspectRatio: 1.2},
	}}
	def, err := Decode(loadFixture(t, "valid-full.json"))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if err := Validate(def, catalog); err != nil {
		t.Errorf("Validate(valid-full with catalog): %v", err)
	}
	mismatch, err := Decode(loadFixture(t, "aspect-mismatch.json"))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if err := Validate(mismatch, catalog); !hasPathCode(err, "pages.shop.layout.aspectRatio", CodeInvalidGeometry) {
		t.Errorf("Validate(aspect-mismatch): codes = %v, want %s", errorCodes(err), CodeInvalidGeometry)
	}
	// A ratio within the 1% tolerance passes.
	within, err := Decode(loadFixture(t, "valid-full.json"))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	shop := within.Pages["shop"]
	shop.Layout.AspectRatio = 1.51
	within.Pages["shop"] = shop
	if err := Validate(within, catalog); err != nil {
		t.Errorf("Validate(1.51 vs 1.5): %v", err)
	}
}

// fakeCatalog is a minimal in-memory Catalog for validation tests.
type fakeCatalog struct {
	ids map[string]AssetInfo
}

func (f fakeCatalog) Lookup(catalogID string) (AssetInfo, bool) {
	info, ok := f.ids[catalogID]
	return info, ok
}

func TestValidateCollectsMultipleErrors(t *testing.T) {
	def, err := Decode(loadFixture(t, "empty-title.json"))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	def.SchemaVersion = 99
	def.EntryPageID = "missing"
	err = Validate(def, nil)
	if err == nil {
		t.Fatal("Validate = nil error, want errors")
	}
	for _, want := range []struct{ path, code string }{
		{"schemaVersion", CodeUnsupportedSchema},
		{"title", CodeInvalidInput},
		{"entryPageId", CodeInvalidReference},
	} {
		if !hasPathCode(err, want.path, want.code) {
			t.Errorf("Validate: missing %s at %s; codes = %v", want.code, want.path, errorCodes(err))
		}
	}
}

func TestValidationErrorMessage(t *testing.T) {
	def, err := Decode(loadFixture(t, "empty-title.json"))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	err = Validate(def, nil)
	if err == nil {
		t.Fatal("Validate = nil error, want error")
	}
	if err.Error() == "" {
		t.Error("ValidationError.Error() is empty")
	}
}

// TestValidateSingleDialogueCharacter covers the D2 v0.1 invariant:
// every chat layout binds the same character as the opening.
// valid-full.json has two characters (keeper, visitor) with the
// opening and the chat page on keeper.
func TestValidateSingleDialogueCharacter(t *testing.T) {
	def, err := Decode(loadFixture(t, "valid-full.json"))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if err := Validate(def, nil); err != nil {
		t.Fatalf("Validate(same character): %v", err)
	}
	chat := def.Pages["chat"]
	chat.Layout.CharacterID = "visitor"
	def.Pages["chat"] = chat
	err = Validate(def, nil)
	if err == nil {
		t.Fatal("Validate(opening=keeper, chat=visitor) = nil error, want error")
	}
	if !hasPathCode(err, "pages.chat.layout.characterId", CodeInvalidElement) {
		t.Errorf("Validate(mismatch): codes = %v, want %s at pages.chat.layout.characterId", errorCodes(err), CodeInvalidElement)
	}
}

// TestValidateMutatedDecodedDefinition covers the shared validator
// contract: a decoded definition mutated in Go code is judged by its
// field values, with no stale decode presence.
func TestValidateMutatedDecodedDefinition(t *testing.T) {
	def, err := Decode(loadFixture(t, "valid-full.json"))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	// Setting a forbidden field on a decoded chat layout must fail.
	chat := def.Pages["chat"]
	chat.Layout.BackgroundAssetID = "shop_art"
	def.Pages["chat"] = chat
	if err := Validate(def, nil); !hasPathCode(err, "pages.chat.layout.backgroundAssetId", CodeInvalidElement) {
		t.Errorf("Validate(mutated forbidden layout field): codes = %v, want %s", errorCodes(err), CodeInvalidElement)
	}
	// Adding an actionId to a decoded image element must fail. The
	// portrait image is elements[2] of the chat page.
	def, err = Decode(loadFixture(t, "valid-full.json"))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	chat = def.Pages["chat"]
	chat.Elements[2].ActionID = "go_shop"
	def.Pages["chat"] = chat
	if err := Validate(def, nil); !hasPathCode(err, "pages.chat.elements[2].actionId", CodeInvalidElement) {
		t.Errorf("Validate(mutated image actionId): codes = %v, want %s", errorCodes(err), CodeInvalidElement)
	}
	// Setting a required field after decode is accepted: clearing
	// the chat character fails, restoring it passes.
	def, err = Decode(loadFixture(t, "valid-full.json"))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	chat = def.Pages["chat"]
	chat.Layout.CharacterID = ""
	def.Pages["chat"] = chat
	if err := Validate(def, nil); !hasPathCode(err, "pages.chat.layout.characterId", CodeInvalidElement) {
		t.Errorf("Validate(cleared characterId): codes = %v, want %s", errorCodes(err), CodeInvalidElement)
	}
	chat.Layout.CharacterID = "keeper"
	def.Pages["chat"] = chat
	if err := Validate(def, nil); err != nil {
		t.Errorf("Validate(restored characterId): %v", err)
	}
}

// TestValidateSizeBound covers the canonical serialized work bound in
// the shared validation contract: a legal-count but over-byte
// candidate is rejected with a single size error, without further
// semantic validation.
func TestValidateSizeBound(t *testing.T) {
	def := &WorkDefinition{
		SchemaVersion: 1,
		Title:         "Big",
		Characters:    map[string]Character{"keeper": {Name: "Avery", Persona: "Keeper"}},
		Opening:       Opening{CharacterID: "keeper", Text: "Hello"},
		EntryPageID:   "chat",
		Pages: map[string]Page{"chat": {
			Title:  "Messages",
			Layout: Layout{Kind: LayoutChat, CharacterID: "keeper"},
		}},
		Variables: map[string]Variable{"big": {Type: VarString, Default: json.RawMessage(`"` + strings.Repeat("x", 300*1024) + `"`)}},
	}
	err := Validate(def, nil)
	if err == nil {
		t.Fatal("Validate(300 KiB default) = nil error, want a size error")
	}
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("Validate(300 KiB default): error is %T, want *ValidationError", err)
	}
	if len(ve.Details) != 1 {
		t.Fatalf("Validate(300 KiB default): %d problems, want exactly 1 (the size error)", len(ve.Details))
	}
	if ve.Details[0].Path != "$" || ve.Details[0].Code != CodeCandidateTooLarge {
		t.Errorf("Validate(300 KiB default): detail = %+v, want path $ code %s", ve.Details[0], CodeCandidateTooLarge)
	}
}

// TestEncodeDecodeRoundTrip covers the canonical serialized form:
// a decoded definition marshals back to a document that decodes and
// validates again, within the size bound.
func TestEncodeDecodeRoundTrip(t *testing.T) {
	for _, name := range []string{"valid-full.json"} {
		def, err := Decode(loadFixture(t, name))
		if err != nil {
			t.Fatalf("Decode(%s): %v", name, err)
		}
		data, err := json.Marshal(def)
		if err != nil {
			t.Fatalf("Marshal(%s): %v", name, err)
		}
		if len(data) > MaxWorkBytes {
			t.Fatalf("Marshal(%s) is %d bytes, over the %d byte limit", name, len(data), MaxWorkBytes)
		}
		again, err := Decode(data)
		if err != nil {
			t.Fatalf("Decode(marshaled %s): %v", name, err)
		}
		if again.Title != def.Title {
			t.Errorf("round trip title = %q, want %q", again.Title, def.Title)
		}
		if err := Validate(again, nil); err != nil {
			t.Errorf("Validate(round-tripped %s): %v", name, err)
		}
	}
	def, err := Decode(loadQuietBookshop(t))
	if err != nil {
		t.Fatalf("Decode(quiet bookshop): %v", err)
	}
	data, err := json.Marshal(def)
	if err != nil {
		t.Fatalf("Marshal(quiet bookshop): %v", err)
	}
	again, err := Decode(data)
	if err != nil {
		t.Fatalf("Decode(marshaled quiet bookshop): %v", err)
	}
	if err := Validate(again, nil); err != nil {
		t.Errorf("Validate(round-tripped quiet bookshop): %v", err)
	}
}

// TestValidateGoConstructedDefinition covers definitions built in Go
// code rather than decoded from JSON: value-based validation must
// accept fields that are set in the struct. Empty collections are
// initialized explicitly: a nil map would marshal as null and fail
// the canonical round trip, so it is rejected by Validate.
func TestValidateGoConstructedDefinition(t *testing.T) {
	def := &WorkDefinition{
		SchemaVersion: 1,
		Title:         "Scratch",
		Characters:    map[string]Character{"keeper": {Name: "Avery", Persona: "Keeper"}},
		Opening:       Opening{CharacterID: "keeper", Text: "Hello"},
		EntryPageID:   "chat",
		Variables:     map[string]Variable{},
		Worldbook:     map[string]WorldbookEntry{},
		Assets:        map[string]AssetRef{},
		Pages: map[string]Page{"chat": {
			Title:  "Messages",
			Layout: Layout{Kind: LayoutChat, CharacterID: "keeper"},
			Elements: []Element{
				{ID: "visit", Kind: ElementButton, Label: "Visit", ActionID: "go"},
			},
		}},
		Actions: map[string]Action{"go": {Effects: []Effect{{Kind: EffectNotify, Text: "hi"}}}},
	}
	if err := Validate(def, nil); err != nil {
		t.Errorf("Validate(Go-constructed definition): %v", err)
	}
}
