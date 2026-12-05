package agent

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/rynvaro/loreframe/internal/work"
)

func testWorldbookDef() *work.WorkDefinition {
	return &work.WorkDefinition{
		Variables: map[string]work.Variable{
			"metKeeper": {Type: work.VarBoolean, Default: json.RawMessage("false")},
			"mood":      {Type: work.VarString, Default: json.RawMessage(`"calm"`)},
		},
		Worldbook: map[string]work.WorldbookEntry{
			"lantern": {
				Enabled:  true,
				Keywords: []string{"lantern", "light"},
				Content:  "The lantern burns with a blue flame.",
			},
			"parcel": {
				Enabled:  true,
				Keywords: []string{"parcel"},
				Content:  "The parcel holds a rare book.",
				When: &work.Condition{All: []work.Predicate{
					{Variable: "metKeeper", Equals: json.RawMessage("true")},
				}},
			},
			"rain": {
				Enabled:  true,
				Keywords: []string{"rain"},
				Content:  "Rain on the roof.",
				When: &work.Condition{All: []work.Predicate{
					{Variable: "mood", Equals: json.RawMessage(`"gloomy"`)},
				}},
			},
			"closed": {
				Enabled:  false,
				Keywords: []string{"lantern"},
				Content:  "This entry is disabled.",
			},
			"empty": {
				Enabled:  true,
				Keywords: []string{""},
				Content:  "An entry with only an empty keyword.",
			},
			"none": {
				Enabled:  true,
				Keywords: []string{},
				Content:  "An entry with no keywords.",
			},
		},
	}
}

func TestMatchWorldbookHit(t *testing.T) {
	def := testWorldbookDef()
	matched, reasons, err := MatchWorldbook(def, "Tell me about the LANTERN.", map[string]any{"metKeeper": false, "mood": "calm"})
	if err != nil {
		t.Fatalf("MatchWorldbook() = %v, want nil", err)
	}
	if got := matchedIDs(matched); !reflect.DeepEqual(got, []string{"lantern"}) {
		t.Fatalf("matched = %v, want [lantern]", got)
	}
	if matched[0].Content != "The lantern burns with a blue flame." {
		t.Fatalf("matched content = %q", matched[0].Content)
	}
	want := map[string]string{
		"lantern": "matched",
		"parcel":  "no keyword match",
		"rain":    "no keyword match",
		"closed":  "disabled",
		"empty":   "no keyword match",
		"none":    "no keyword match",
	}
	for _, r := range reasons {
		wantMatched := want[r.ID] == "matched"
		if want[r.ID] != r.Reason || wantMatched != r.Matched {
			t.Fatalf("reason for %q = %+v, want reason %q", r.ID, r, want[r.ID])
		}
	}
}

func TestMatchWorldbookStatePredicate(t *testing.T) {
	def := testWorldbookDef()
	// The parcel entry needs metKeeper=true; with false it misses
	// even though the keyword is present.
	matched, _, err := MatchWorldbook(def, "Where is the parcel?", map[string]any{"metKeeper": false, "mood": "calm"})
	if err != nil {
		t.Fatal(err)
	}
	if len(matched) != 0 {
		t.Fatalf("matched = %v, want none (state predicate false)", matchedIDs(matched))
	}
	matched, _, err = MatchWorldbook(def, "Where is the parcel?", map[string]any{"metKeeper": true, "mood": "calm"})
	if err != nil {
		t.Fatal(err)
	}
	if got := matchedIDs(matched); !reflect.DeepEqual(got, []string{"parcel"}) {
		t.Fatalf("matched = %v, want [parcel]", got)
	}
	// The rain entry needs mood=gloomy.
	matched, _, err = MatchWorldbook(def, "Is it raining?", map[string]any{"metKeeper": true, "mood": "gloomy"})
	if err != nil {
		t.Fatal(err)
	}
	if got := matchedIDs(matched); !reflect.DeepEqual(got, []string{"rain"}) {
		t.Fatalf("matched = %v, want [rain]", got)
	}
}

func TestMatchWorldbookSortedAndLiteral(t *testing.T) {
	def := &work.WorkDefinition{
		Worldbook: map[string]work.WorldbookEntry{
			"zeta":  {Enabled: true, Keywords: []string{"apple"}, Content: "zeta"},
			"alpha": {Enabled: true, Keywords: []string{"apple"}, Content: "alpha"},
			"mid":   {Enabled: true, Keywords: []string{"apple"}, Content: "mid"},
			"dot":   {Enabled: true, Keywords: []string{"a.c"}, Content: "literal dot"},
		},
	}
	matched, reasons, err := MatchWorldbook(def, "apple", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := matchedIDs(matched); !reflect.DeepEqual(got, []string{"alpha", "mid", "zeta"}) {
		t.Fatalf("matched = %v, want sorted [alpha mid zeta]", got)
	}
	if got := reasonIDs(reasons); !reflect.DeepEqual(got, []string{"alpha", "dot", "mid", "zeta"}) {
		t.Fatalf("reason order = %v, want sorted IDs", got)
	}
	// "a.c" is a literal keyword: it must not match "abc".
	matched, _, err = MatchWorldbook(def, "abc", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(matched) != 0 {
		t.Fatalf("matched = %v, want none (literal keyword)", matchedIDs(matched))
	}
	matched, _, err = MatchWorldbook(def, "a.c", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := matchedIDs(matched); !reflect.DeepEqual(got, []string{"dot"}) {
		t.Fatalf("matched = %v, want [dot]", got)
	}
}

func TestMatchWorldbookUnicodeCaseInsensitive(t *testing.T) {
	def := &work.WorkDefinition{
		Worldbook: map[string]work.WorldbookEntry{
			"cafe": {Enabled: true, Keywords: []string{"café"}, Content: "The café is warm."},
		},
	}
	matched, _, err := MatchWorldbook(def, "Tell me about the CAFÉ.", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := matchedIDs(matched); !reflect.DeepEqual(got, []string{"cafe"}) {
		t.Fatalf("matched = %v, want [cafe] (Unicode case-insensitive literal match)", got)
	}
}

func TestMatchWorldbookPredicateError(t *testing.T) {
	def := &work.WorkDefinition{
		Worldbook: map[string]work.WorldbookEntry{
			"broken": {
				Enabled:  true,
				Keywords: []string{"x"},
				When: &work.Condition{All: []work.Predicate{
					{Variable: "undeclared", Equals: json.RawMessage("true")},
				}},
			},
		},
	}
	if _, _, err := MatchWorldbook(def, "x", nil); err == nil {
		t.Fatal("MatchWorldbook() = nil, want an evaluation error, not a silent miss")
	}
}

func TestMatchWorldbookNilDefinition(t *testing.T) {
	if _, _, err := MatchWorldbook(nil, "x", nil); err == nil {
		t.Fatal("MatchWorldbook(nil) = nil, want an error")
	}
}

func TestMatchWorldbookDoesNotMutateDefinition(t *testing.T) {
	def := testWorldbookDef()
	before, _ := json.Marshal(def)
	if _, _, err := MatchWorldbook(def, "lantern parcel rain", map[string]any{"metKeeper": true, "mood": "gloomy"}); err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(def)
	if string(before) != string(after) {
		t.Fatal("MatchWorldbook mutated the definition")
	}
}

func matchedIDs(matched []MatchedEntry) []string {
	ids := make([]string, len(matched))
	for i := range matched {
		ids[i] = matched[i].ID
	}
	return ids
}

func reasonIDs(reasons []MatchReason) []string {
	ids := make([]string, len(reasons))
	for i := range reasons {
		ids[i] = reasons[i].ID
	}
	return ids
}
