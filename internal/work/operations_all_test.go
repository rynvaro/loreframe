package work

import (
	"bytes"
	"fmt"
	"testing"
)

// allOpsBatch uses every D5 operation once against valid-full.json.
const allOpsBatch = `[
{"op":"set_title","title":"All ops"},
{"op":"upsert_character","id":"guide","character":{"name":"Gia","persona":"A guide"}},
{"op":"set_opening","opening":{"characterId":"keeper","text":"Hello again."}},
{"op":"upsert_variable","id":"visits","variable":{"type":"integer","default":3}},
{"op":"upsert_page","id":"lobby","page":{"title":"Lobby","layout":{"kind":"chat","characterId":"keeper"}}},
{"op":"upsert_element","pageId":"lobby","element":{"id":"hint","kind":"text","text":"Look around."}},
{"op":"set_entry_page","pageId":"lobby"},
{"op":"remove_element","pageId":"chat","elementId":"motto"},
{"op":"upsert_action","id":"go_lobby","action":{"effects":[{"kind":"navigate","pageId":"lobby"}]}},
{"op":"upsert_worldbook_entry","id":"lobby_lore","entry":{"enabled":true,"keywords":["lobby"],"content":"The lobby is quiet."}},
{"op":"upsert_asset","id":"lobby_art","asset":{"kind":"image","catalogId":"bookshop_v1"}}
]`

// Review P2: every one of the eleven operations is applied and checked.
func TestApplyBatchAllOperations(t *testing.T) {
	ops := mustOps(t, allOpsBatch)
	seen := map[OpName]bool{}
	for _, op := range ops {
		seen[op.Op] = true
	}
	for name := range opFields {
		if !seen[name] {
			t.Fatalf("batch does not cover %s", name)
		}
	}
	if len(seen) != len(opFields) {
		t.Fatalf("batch covers %d operations, want %d", len(seen), len(opFields))
	}

	base := loadBase(t)
	baseBefore, opsBefore := mustMarshal(t, base), mustMarshal(t, ops)
	cand, err := ApplyBatch(base, ops, nil)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !bytes.Equal(baseBefore, mustMarshal(t, base)) {
		t.Fatal("base was mutated")
	}
	if !bytes.Equal(opsBefore, mustMarshal(t, ops)) {
		t.Fatal("operations were mutated")
	}

	checks := []struct {
		op string
		ok bool
	}{
		{"set_title", cand.Title == "All ops"},
		{"upsert_character", cand.Characters["guide"].Name == "Gia"},
		{"set_opening", cand.Opening.Text == "Hello again."},
		{"upsert_variable", cand.Variables["visits"].Type == VarInteger && string(cand.Variables["visits"].Default) == "3"},
		{"upsert_page", cand.Pages["lobby"].Title == "Lobby"},
		{"upsert_element", fmt.Sprint(elementIDs(cand.Pages["lobby"].Elements)) == "[hint]"},
		{"set_entry_page", cand.EntryPageID == "lobby"},
		{"remove_element", fmt.Sprint(elementIDs(cand.Pages["chat"].Elements)) == "[visit portrait]"},
		{"upsert_action", len(cand.Actions["go_lobby"].Effects) == 1 && cand.Actions["go_lobby"].Effects[0].PageID == "lobby"},
		{"upsert_worldbook_entry", fmt.Sprint(cand.Worldbook["lobby_lore"].Keywords) == "[lobby]"},
		{"upsert_asset", cand.Assets["lobby_art"].CatalogID == "bookshop_v1"},
	}
	for _, c := range checks {
		if !c.ok {
			t.Errorf("%s was not applied", c.op)
		}
	}

	kinds := map[string]bool{}
	for _, c := range mustDiff(t, base, cand).Changes {
		kinds[c.Kind] = true
	}
	for _, k := range []string{KindWork, KindCharacter, KindVariable, KindPage, KindElement, KindAction, KindWorldbookEntry, KindAsset} {
		if !kinds[k] {
			t.Errorf("diff has no %s change", k)
		}
	}
}

// Every operation kind survives canonical encode and strict decode.
func TestOperationsRoundTrip(t *testing.T) {
	ops := mustOps(t, allOpsBatch)
	data := mustMarshal(t, ops)
	again, err := DecodeOperations(data)
	if err != nil {
		t.Fatalf("decode re-encoded batch: %v", err)
	}
	if !bytes.Equal(data, mustMarshal(t, again)) {
		t.Fatalf("round trip changed the batch:\n%s\n%s", data, mustMarshal(t, again))
	}
}
