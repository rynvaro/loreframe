package work

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"
)

// pageOf returns the page ID holding the element with the given ID.
func pageOf(t *testing.T, def *WorkDefinition, elementID string) string {
	t.Helper()
	for _, id := range unionKeys(def.Pages, def.Pages) {
		if elementIndex(def.Pages[id].Elements, elementID) >= 0 {
			return id
		}
	}
	t.Fatalf("element %q not found", elementID)
	return ""
}

func mustApply(t *testing.T, base *WorkDefinition, src string) *WorkDefinition {
	t.Helper()
	cand, err := ApplyBatch(base, mustOps(t, src), nil)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	return cand
}

func mustDiff(t *testing.T, base, cand *WorkDefinition) *Diff {
	t.Helper()
	d, err := ComputeDiff(base, cand)
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	return d
}

func TestDiffIdenticalIsEmpty(t *testing.T) {
	base := loadBase(t)
	cand, err := cloneDefinition(base)
	if err != nil {
		t.Fatal(err)
	}
	if d := mustDiff(t, base, cand); !d.Empty() {
		t.Fatalf("want empty diff, got %+v", d)
	}
}

// D5 section 4 example: a button becomes a hotspot through one
// upsert_element with the same element ID and actionId; the action is
// not modified and the element keeps its position.
func TestReplaceButtonWithHotspotPreservesActionID(t *testing.T) {
	base := loadBase(t)
	pageID := pageOf(t, base, "return")
	idx := elementIndex(base.Pages[pageID].Elements, "return")
	el := base.Pages[pageID].Elements[idx]
	if el.Kind != ElementButton || el.ActionID == "" {
		t.Fatalf("fixture element return = %+v, want bound button", el)
	}
	if el.Rect == nil {
		t.Fatal("fixture scene button must have a rect")
	}
	el.Kind = ElementHotspot
	op := map[string]any{"op": "upsert_element", "pageId": pageID, "element": el}
	src := string(mustMarshal(t, []any{op}))

	cand := mustApply(t, base, src)
	got := cand.Pages[pageID].Elements
	if got[idx].ID != "return" || got[idx].Kind != ElementHotspot || got[idx].ActionID != el.ActionID {
		t.Fatalf("replaced element = %+v", got[idx])
	}
	if len(got) != len(base.Pages[pageID].Elements) {
		t.Fatalf("element count changed: %d -> %d", len(base.Pages[pageID].Elements), len(got))
	}
	if base.Pages[pageID].Elements[idx].Kind != ElementButton {
		t.Fatal("base was mutated")
	}

	d := mustDiff(t, base, cand)
	if len(d.ElementOrder) != 0 {
		t.Fatalf("unexpected order change: %+v", d.ElementOrder)
	}
	if len(d.Changes) != 1 {
		t.Fatalf("want exactly one change, got %+v", d.Changes)
	}
	c := d.Changes[0]
	if c.Kind != KindElement || c.ID != "return" || c.PageID != pageID || c.Status != ChangeUpdated {
		t.Fatalf("change = %+v", c)
	}
	if fmt.Sprint(c.Fields) != "[kind]" {
		t.Fatalf("fields = %v, want [kind]", c.Fields)
	}
	if c.UnchangedActionID != el.ActionID {
		t.Fatalf("unchangedActionId = %q, want %q", c.UnchangedActionID, el.ActionID)
	}
}

func TestDiffElementOrderChange(t *testing.T) {
	base := loadBase(t)
	pageID := pageOf(t, base, "visit")
	el := base.Pages[pageID].Elements[elementIndex(base.Pages[pageID].Elements, "visit")]
	remove := map[string]any{"op": "remove_element", "pageId": pageID, "elementId": "visit"}
	add := map[string]any{"op": "upsert_element", "pageId": pageID, "element": el}
	cand := mustApply(t, base, string(mustMarshal(t, []any{remove, add})))

	d := mustDiff(t, base, cand)
	if len(d.Changes) != 0 {
		t.Fatalf("content unchanged, got changes %+v", d.Changes)
	}
	if len(d.ElementOrder) != 1 || d.ElementOrder[0].PageID != pageID {
		t.Fatalf("want one order change on %s, got %+v", pageID, d.ElementOrder)
	}
	after := d.ElementOrder[0].After
	if after[len(after)-1] != "visit" {
		t.Fatalf("after order = %v, want visit last", after)
	}
}

// Membership changes are order evidence too: the full ordered ID
// lists are reported so the resulting stacking order is reviewable.
func TestDiffRemovalReportsFullOrder(t *testing.T) {
	base := loadBase(t)
	pageID := pageOf(t, base, "motto")
	cand := mustApply(t, base, fmt.Sprintf(`[{"op":"remove_element","pageId":%q,"elementId":"motto"}]`, pageID))
	d := mustDiff(t, base, cand)
	if len(d.Changes) != 1 || d.Changes[0].Status != ChangeRemoved || d.Changes[0].After != nil {
		t.Fatalf("want one removal, got %+v", d.Changes)
	}
	if len(d.ElementOrder) != 1 || d.ElementOrder[0].PageID != pageID {
		t.Fatalf("want one order entry on %s, got %+v", pageID, d.ElementOrder)
	}
	oc := d.ElementOrder[0]
	if fmt.Sprint(oc.Before) != fmt.Sprint(elementIDs(base.Pages[pageID].Elements)) ||
		fmt.Sprint(oc.After) != fmt.Sprint(elementIDs(cand.Pages[pageID].Elements)) {
		t.Fatalf("order = %+v, want full before/after lists", oc)
	}
}

func textOp(pageID, id string) string {
	return fmt.Sprintf(`{"op":"upsert_element","pageId":%q,"element":{"id":%q,"kind":"text","text":"hi"}}`, pageID, id)
}

// Review P1-2: appending b then c versus c then b yields distinct
// candidates and must yield distinct diffs.
func TestDiffAppendOrderIsDistinct(t *testing.T) {
	base := loadBase(t)
	pageID := pageOf(t, base, "visit")
	bc := mustApply(t, base, "["+textOp(pageID, "t_b")+","+textOp(pageID, "t_c")+"]")
	cb := mustApply(t, base, "["+textOp(pageID, "t_c")+","+textOp(pageID, "t_b")+"]")
	dbc, dcb := mustDiff(t, base, bc), mustDiff(t, base, cb)
	if bytes.Equal(mustMarshal(t, dbc), mustMarshal(t, dcb)) {
		t.Fatal("different append orders produced identical diffs")
	}
	for _, tc := range []struct {
		d    *Diff
		last []string
	}{{dbc, []string{"t_b", "t_c"}}, {dcb, []string{"t_c", "t_b"}}} {
		if len(tc.d.ElementOrder) != 1 {
			t.Fatalf("want one order entry, got %+v", tc.d.ElementOrder)
		}
		after := tc.d.ElementOrder[0].After
		if fmt.Sprint(after[len(after)-2:]) != fmt.Sprint(tc.last) {
			t.Fatalf("after = %v, want tail %v", after, tc.last)
		}
	}
}

// Reorder combined with membership change: remove one element and
// move another to the end in the same batch.
func TestDiffReorderWithMembershipChange(t *testing.T) {
	base := loadBase(t)
	pageID := pageOf(t, base, "visit")
	els := base.Pages[pageID].Elements
	visit := els[elementIndex(els, "visit")]
	ops := []any{
		map[string]any{"op": "remove_element", "pageId": pageID, "elementId": "motto"},
		map[string]any{"op": "remove_element", "pageId": pageID, "elementId": "visit"},
		map[string]any{"op": "upsert_element", "pageId": pageID, "element": visit},
	}
	cand := mustApply(t, base, string(mustMarshal(t, ops)))
	d := mustDiff(t, base, cand)
	if len(d.ElementOrder) != 1 {
		t.Fatalf("want one order entry, got %+v", d.ElementOrder)
	}
	oc := d.ElementOrder[0]
	if fmt.Sprint(oc.Before) != fmt.Sprint(elementIDs(els)) || fmt.Sprint(oc.After) != fmt.Sprint(elementIDs(cand.Pages[pageID].Elements)) {
		t.Fatalf("order = %+v", oc)
	}
	if oc.After[len(oc.After)-1] != "visit" {
		t.Fatalf("after = %v, want visit last", oc.After)
	}
}

// A new page with several elements reports an empty before list and
// the insertion order after.
func TestDiffNewPageReportsOrder(t *testing.T) {
	base := loadBase(t)
	header := mustMarshal(t, PageHeader{Title: "New", Layout: base.Pages[firstPage(t, base)].Layout})
	src := fmt.Sprintf(`[{"op":"upsert_page","id":"p_new","page":%s},%s,%s]`, header, textOp("p_new", "t_y"), textOp("p_new", "t_x"))
	cand, err := ApplyBatch(base, mustOps(t, src), nil)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	d := mustDiff(t, base, cand)
	var found bool
	for _, oc := range d.ElementOrder {
		if oc.PageID == "p_new" {
			found = true
			if len(oc.Before) != 0 || fmt.Sprint(oc.After) != "[t_y t_x]" {
				t.Fatalf("new page order = %+v", oc)
			}
		}
	}
	if !found {
		t.Fatalf("no order entry for new page: %+v", d.ElementOrder)
	}
}

func TestDiffUpsertPageKeepsElements(t *testing.T) {
	base := loadBase(t)
	pageID := pageOf(t, base, "visit")
	p := base.Pages[pageID]
	op := map[string]any{"op": "upsert_page", "id": pageID,
		"page": PageHeader{Title: p.Title + " (renamed)", Layout: p.Layout}}
	cand := mustApply(t, base, string(mustMarshal(t, []any{op})))
	if !bytes.Equal(mustMarshal(t, cand.Pages[pageID].Elements), mustMarshal(t, p.Elements)) {
		t.Fatal("upsert_page changed elements")
	}
	d := mustDiff(t, base, cand)
	if len(d.Changes) != 1 || d.Changes[0].Kind != KindPage || fmt.Sprint(d.Changes[0].Fields) != "[title]" {
		t.Fatalf("want one page title change, got %+v", d.Changes)
	}
	if len(d.ElementOrder) != 0 {
		t.Fatalf("unexpected order change: %+v", d.ElementOrder)
	}
}

func TestDiffIsDeterministic(t *testing.T) {
	base := loadBase(t)
	cand := mustApply(t, base, `[{"op":"set_title","title":"New title"},`+
		`{"op":"upsert_variable","id":"zz_new","variable":{"type":"boolean","default":false}},`+
		`{"op":"upsert_variable","id":"aa_new","variable":{"type":"boolean","default":true}}]`)
	first := mustMarshal(t, mustDiff(t, base, cand))
	for i := 0; i < 20; i++ {
		if got := mustMarshal(t, mustDiff(t, base, cand)); !bytes.Equal(got, first) {
			t.Fatalf("diff not deterministic:\n%s\n%s", first, got)
		}
	}
	d := mustDiff(t, base, cand)
	if d.Changes[0].Kind != KindWork || fmt.Sprint(d.Changes[0].Fields) != "[title]" {
		t.Fatalf("first change = %+v", d.Changes[0])
	}
	var vars []string
	for _, c := range d.Changes {
		if c.Kind == KindVariable {
			vars = append(vars, c.ID)
		}
	}
	if fmt.Sprint(vars) != "[aa_new zz_new]" {
		t.Fatalf("variable changes = %v, want sorted", vars)
	}
}

// E-04: a batch from a manual edit buffer and the same batch from an
// AI propose_changes call go through one decoder and one interpreter
// and yield the same candidate and diff.
func TestManualAndAIBatchesYieldSameCandidate(t *testing.T) {
	src := `[{"op":"set_title","title":"Shared"},{"op":"remove_element","pageId":"chat","elementId":"motto"}]`
	base := loadBase(t)
	manual := mustApply(t, base, src)

	var reencoded []json.RawMessage
	if err := json.Unmarshal([]byte(src), &reencoded); err != nil {
		t.Fatal(err)
	}
	ai := mustApply(t, base, string(mustMarshal(t, reencoded)))

	if !bytes.Equal(mustMarshal(t, manual), mustMarshal(t, ai)) {
		t.Fatal("manual and AI candidates differ")
	}
	if !bytes.Equal(mustMarshal(t, mustDiff(t, base, manual)), mustMarshal(t, mustDiff(t, base, ai))) {
		t.Fatal("manual and AI diffs differ")
	}
}

// E-05: a batch whose final references are invalid returns no
// candidate and leaves the base unchanged.
func TestFailedBatchLeavesBaseUnchanged(t *testing.T) {
	base := loadBase(t)
	before := mustMarshal(t, base)
	src := `[{"op":"set_title","title":"Changed"},{"op":"set_entry_page","pageId":"missing_page"}]`
	cand, err := ApplyBatch(base, mustOps(t, src), nil)
	if err == nil || cand != nil {
		t.Fatalf("want rejection, got cand=%v err=%v", cand != nil, err)
	}
	if !hasCode(err, CodeInvalidReference) {
		t.Fatalf("want invalid_reference, got %v", errorCodes(err))
	}
	if !bytes.Equal(mustMarshal(t, base), before) {
		t.Fatal("base mutated by failed batch")
	}
}
