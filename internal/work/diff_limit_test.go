package work

import (
	"encoding/json"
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

// TestDiffWorstCaseWithinBound replaces the dominant resource of a
// full base with a different one of a full candidate, so the diff
// carries both definitions almost entirely.
func TestDiffWorstCaseWithinBound(t *testing.T) {
	if MaxDiffBytes != 2*MaxWorkBytes+64<<10 {
		t.Fatalf("MaxDiffBytes = %d, want 2*MaxWorkBytes + 64 KiB", MaxDiffBytes)
	}
	base := fullDef(t, "old", "a")
	cand := fullDef(t, "new", "b")
	d, err := ComputeDiff(base, cand)
	if err != nil {
		t.Fatalf("ComputeDiff: %v", err)
	}
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatalf("Marshal diff: %v", err)
	}
	if len(data) > MaxDiffBytes {
		t.Fatalf("worst-case diff is %d bytes, over MaxDiffBytes %d", len(data), MaxDiffBytes)
	}
	// Guard that the case is really near worst: almost both sides.
	if len(data) < 2*MaxWorkBytes-4<<10 {
		t.Fatalf("worst-case diff is only %d bytes; test no longer exercises the bound", len(data))
	}
}
