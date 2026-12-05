package work

import (
	"encoding/json"
	"strings"
	"testing"
)

// canonicalEmptyBase is a minimal chat-only work whose collections
// are all present but empty where the contract allows it, plus one
// worldbook entry, one variable and one action so the nested
// collection requirements are exercised too.
const canonicalEmptyBase = `{"schemaVersion":1,"title":"T","characters":{"keeper":{"name":"Keeper","persona":"P"}},"variables":{"metKeeper":{"type":"boolean","default":false}},"pages":{"chat":{"title":"Messages","layout":{"kind":"chat","characterId":"keeper"},"elements":[{"id":"visit","kind":"button","label":"Visit","actionId":"go"}]},"empty":{"title":"Empty","layout":{"kind":"chat","characterId":"keeper"},"elements":[]}},"actions":{"go":{"effects":[{"kind":"notify","text":"hi"}]}},"worldbook":{"w1":{"enabled":true,"keywords":["rain"],"when":{"all":[{"variable":"metKeeper","equals":true}]},"content":"It rains."}},"assets":{},"entryPageId":"chat","opening":{"characterId":"keeper","text":"hi"}}`

// TestCanonicalEmptyCollectionsRoundTrip covers the canonical
// empty-collection contract: a definition that passes Decode and
// Validate must survive Marshal and DecodeAndValidate, with empty
// collections staying {} / [] and never null. The work has a newly
// created empty page (non-nil empty Elements) alongside the chat
// page, and the same shape is also built in Go code.
func TestCanonicalEmptyCollectionsRoundTrip(t *testing.T) {
	def, err := Decode([]byte(canonicalEmptyBase))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if err := Validate(def, nil); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	data, err := json.Marshal(def)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	for _, nullField := range []string{`"variables":null`, `"worldbook":null`, `"actions":null`, `"assets":null`, `"characters":null`, `"pages":null`, `"elements":null`, `"effects":null`} {
		if strings.Contains(string(data), nullField) {
			t.Errorf("Marshal contains %s; empty collections must be {} / [], never null", nullField)
		}
	}
	again, err := DecodeAndValidate(data, nil)
	if err != nil {
		t.Fatalf("DecodeAndValidate(marshaled): %v", err)
	}
	if again.Characters == nil || again.Variables == nil || again.Pages == nil ||
		again.Actions == nil || again.Worldbook == nil || again.Assets == nil {
		t.Error("round-tripped definition has a nil collection map")
	}
	if again.Pages["empty"].Elements == nil {
		t.Error("round-tripped empty page has nil Elements")
	}
	if again.Worldbook["w1"].Enabled != true {
		t.Error("round-tripped worldbook entry lost enabled=true")
	}

	// The same minimal shape built in Go code round-trips too.
	built := &WorkDefinition{
		SchemaVersion: 1,
		Title:         "T",
		Characters:    map[string]Character{"keeper": {Name: "Keeper", Persona: "P"}},
		Variables:     map[string]Variable{"metKeeper": {Type: VarBoolean, Default: json.RawMessage("false")}},
		Pages: map[string]Page{
			"chat": {
				Title:  "Messages",
				Layout: Layout{Kind: LayoutChat, CharacterID: "keeper"},
				Elements: []Element{
					{ID: "visit", Kind: ElementButton, Label: "Visit", ActionID: "go"},
				},
			},
			"empty": {
				Title:    "Empty",
				Layout:   Layout{Kind: LayoutChat, CharacterID: "keeper"},
				Elements: []Element{},
			},
		},
		Actions:     map[string]Action{"go": {Effects: []Effect{{Kind: EffectNotify, Text: "hi"}}}},
		Worldbook:   map[string]WorldbookEntry{"w1": {Enabled: true, Keywords: []string{"rain"}, When: &Condition{All: []Predicate{{Variable: "metKeeper", Equals: json.RawMessage("true")}}}, Content: "It rains."}},
		Assets:      map[string]AssetRef{},
		Opening:     Opening{CharacterID: "keeper", Text: "hi"},
		EntryPageID: "chat",
	}
	if err := Validate(built, nil); err != nil {
		t.Fatalf("Validate(Go-constructed minimal work): %v", err)
	}
	builtData, err := json.Marshal(built)
	if err != nil {
		t.Fatalf("Marshal(Go-constructed): %v", err)
	}
	if _, err := DecodeAndValidate(builtData, nil); err != nil {
		t.Fatalf("DecodeAndValidate(marshaled Go-constructed work): %v", err)
	}
}

// withoutTopKey removes one top-level key from a JSON document.
func withoutTopKey(t *testing.T, data, key string) []byte {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(data), &fields); err != nil {
		t.Fatalf("unmarshal base: %v", err)
	}
	delete(fields, key)
	out, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("marshal without %s: %v", key, err)
	}
	return out
}

// TestDecodeRejectsMissingCollections covers the wire boundary:
// every collection field must be present (empty {} / [] is fine),
// and a present collection must never be null. The same holds for
// the explicitly required WorldbookEntry.enabled.
func TestDecodeRejectsMissingCollections(t *testing.T) {
	for _, key := range []string{"characters", "variables", "pages", "actions", "worldbook", "assets"} {
		if _, err := Decode(withoutTopKey(t, canonicalEmptyBase, key)); err == nil {
			t.Errorf("Decode(missing %q) = nil error, want error", key)
		}
	}
	cases := []struct {
		name string
		data string
	}{
		{"missing elements on empty page", strings.Replace(canonicalEmptyBase, `,"elements":[]`, ``, 1)},
		{"missing effects on action", strings.Replace(canonicalEmptyBase, `"go":{"effects":[{"kind":"notify","text":"hi"}]}`, `"go":{}`, 1)},
		{"missing all on condition", strings.Replace(canonicalEmptyBase, `"when":{"all":[{"variable":"metKeeper","equals":true}]}`, `"when":{}`, 1)},
		{"missing enabled on worldbook entry", strings.Replace(canonicalEmptyBase, `"enabled":true,`, ``, 1)},
		{"null variables", strings.Replace(canonicalEmptyBase, `"variables":{"metKeeper":{"type":"boolean","default":false}}`, `"variables":null`, 1)},
		{"null elements on empty page", strings.Replace(canonicalEmptyBase, `,"elements":[]`, `,"elements":null`, 1)},
		{"null enabled on worldbook entry", strings.Replace(canonicalEmptyBase, `"enabled":true`, `"enabled":null`, 1)},
		{"null effects on action", strings.Replace(canonicalEmptyBase, `"effects":[{"kind":"notify","text":"hi"}]`, `"effects":null`, 1)},
	}
	for _, tc := range cases {
		if _, err := Decode([]byte(tc.data)); err == nil {
			t.Errorf("Decode(%s) = nil error, want error", tc.name)
		}
	}
}

// TestValidateRejectsNilCollections covers the validator half of the
// canonical contract: a Go-constructed definition with a nil
// collection is rejected, naming the field. Validate never
// normalizes nil to empty.
func TestValidateRejectsNilCollections(t *testing.T) {
	base := func() *WorkDefinition {
		return &WorkDefinition{
			SchemaVersion: 1,
			Title:         "T",
			Characters:    map[string]Character{"keeper": {Name: "Keeper", Persona: "P"}},
			Variables:     map[string]Variable{},
			Pages: map[string]Page{"chat": {
				Title:    "Messages",
				Layout:   Layout{Kind: LayoutChat, CharacterID: "keeper"},
				Elements: []Element{},
			}},
			Actions:     map[string]Action{},
			Worldbook:   map[string]WorldbookEntry{},
			Assets:      map[string]AssetRef{},
			Opening:     Opening{CharacterID: "keeper", Text: "hi"},
			EntryPageID: "chat",
		}
	}
	cases := []struct {
		name string
		mut  func(*WorkDefinition)
		path string
	}{
		{"nil characters", func(d *WorkDefinition) { d.Characters = nil }, "characters"},
		{"nil variables", func(d *WorkDefinition) { d.Variables = nil }, "variables"},
		{"nil pages", func(d *WorkDefinition) { d.Pages = nil }, "pages"},
		{"nil actions", func(d *WorkDefinition) { d.Actions = nil }, "actions"},
		{"nil worldbook", func(d *WorkDefinition) { d.Worldbook = nil }, "worldbook"},
		{"nil assets", func(d *WorkDefinition) { d.Assets = nil }, "assets"},
		{"nil elements", func(d *WorkDefinition) {
			p := d.Pages["chat"]
			p.Elements = nil
			d.Pages["chat"] = p
		}, "pages.chat.elements"},
		{"nil effects", func(d *WorkDefinition) {
			d.Actions = map[string]Action{"go": {}}
		}, "actions.go.effects"},
		{"nil condition all", func(d *WorkDefinition) {
			d.Actions = map[string]Action{"go": {When: &Condition{}, Effects: []Effect{{Kind: EffectNotify, Text: "hi"}}}}
		}, "actions.go.when"},
	}
	for _, tc := range cases {
		def := base()
		tc.mut(def)
		if err := Validate(def, nil); !hasPathCode(err, tc.path, CodeInvalidInput) {
			t.Errorf("Validate(%s): codes = %v, want %s at %s", tc.name, errorCodes(err), CodeInvalidInput, tc.path)
		}
	}
}
