package work

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// fullDef returns a definition whose canonical serialized form is
// exactly MaxWorkBytes, padded through one string variable named varID.
func fullDef(t *testing.T, varID, fill string) *WorkDefinition {
	t.Helper()
	mk := func(pad string) *WorkDefinition {
		return &WorkDefinition{
			SchemaVersion: 1,
			Title:         "Big",
			Characters:    map[string]Character{"keeper": {Name: "Avery", Persona: "Keeper"}},
			Opening:       Opening{CharacterID: "keeper", Text: "Hello"},
			EntryPageID:   "chat",
			Pages: map[string]Page{"chat": {
				Title:    "Messages",
				Layout:   Layout{Kind: LayoutChat, CharacterID: "keeper"},
				Elements: []Element{},
			}},
			Variables: map[string]Variable{varID: {Type: VarString, Default: json.RawMessage(`"` + pad + `"`)}},
			Actions:   map[string]Action{},
			Worldbook: map[string]WorldbookEntry{},
			Assets:    map[string]AssetRef{},
		}
	}
	data, err := json.Marshal(mk(""))
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	def := mk(strings.Repeat(fill, MaxWorkBytes-len(data)))
	if data, err = json.Marshal(def); err != nil || len(data) != MaxWorkBytes {
		t.Fatalf("fullDef: %d bytes (err %v), want exactly %d", len(data), err, MaxWorkBytes)
	}
	return def
}

// denseDef builds 64 chat pages with 64 minimal text elements each,
// element IDs prefix00..prefix63 (review P1-3 counterexample).
func denseDef(t *testing.T, prefix string) *WorkDefinition {
	t.Helper()
	def := fullDef(t, "v", "a")
	def.Variables = map[string]Variable{}
	def.Pages = map[string]Page{}
	for p := 0; p < 64; p++ {
		els := make([]Element, 64)
		for e := range els {
			els[e] = Element{ID: fmt.Sprintf("%s%02d", prefix, e), Kind: ElementText, Text: "x"}
		}
		id := fmt.Sprintf("p%02d", p)
		def.Pages[id] = Page{Title: "P", Layout: Layout{Kind: LayoutChat, CharacterID: "keeper"}, Elements: els}
	}
	def.EntryPageID = "p00"
	if data := mustMarshal(t, def); len(data) > MaxWorkBytes {
		t.Fatalf("denseDef is %d bytes, over MaxWorkBytes", len(data))
	}
	return def
}

// An ordinary full rewrite of two maximal definitions stays storable.
func TestDiffFullRewriteWithinLimit(t *testing.T) {
	if _, err := ComputeDiff(fullDef(t, "old", "a"), fullDef(t, "new", "b")); err != nil {
		t.Fatalf("full rewrite rejected: %v", err)
	}
}

// Dense small resources amplify envelope overhead past the limit;
// ComputeDiff must reject explicitly rather than truncate.
func TestDiffDenseResourcesRejected(t *testing.T) {
	d, err := ComputeDiff(denseDef(t, "a"), denseDef(t, "b"))
	if d != nil || !hasCode(err, CodeDiffTooLarge) {
		t.Fatalf("want diff_too_large and no diff, got diff=%v err=%v", d != nil, err)
	}
}

func TestDiffSizeExactLimit(t *testing.T) {
	base := loadBase(t)
	cand := mustApply(t, base, `[{"op":"set_title","title":"Limit"}]`)
	d := mustDiff(t, base, cand)
	n := len(mustMarshal(t, d))
	if err := checkDiffSize(d, n); err != nil {
		t.Fatalf("diff at limit rejected: %v", err)
	}
	err := checkDiffSize(d, n-1)
	if !hasCode(err, CodeDiffTooLarge) {
		t.Fatalf("want diff_too_large one byte over, got %v", err)
	}
	if dt := firstDetail(t, err); !strings.Contains(dt.Message, fmt.Sprint(n)) {
		t.Fatalf("message %q should name the size", dt.Message)
	}
}
