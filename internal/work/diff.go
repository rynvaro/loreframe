package work

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
)

// ChangeStatus is the lifecycle of one resource between base and
// candidate.
type ChangeStatus string

// Change statuses.
const (
	ChangeAdded   ChangeStatus = "added"
	ChangeUpdated ChangeStatus = "updated"
	ChangeRemoved ChangeStatus = "removed"
)

// Resource kinds used in a diff, listed in output order.
const (
	KindWork           = "work"
	KindCharacter      = "character"
	KindVariable       = "variable"
	KindPage           = "page"
	KindElement        = "element"
	KindAction         = "action"
	KindWorldbookEntry = "worldbook_entry"
	KindAsset          = "asset"
)

// ResourceChange describes one added, updated or removed resource
// (D5 section 7). Before/After hold the typed JSON value; Fields
// lists the affected field paths for updates. A page change covers
// only page-level configuration; its elements are separate changes.
type ResourceChange struct {
	Kind              string          `json:"kind"`
	ID                string          `json:"id,omitempty"`
	PageID            string          `json:"pageId,omitempty"`
	Status            ChangeStatus    `json:"status"`
	Fields            []string        `json:"fields,omitempty"`
	Before            json.RawMessage `json:"before,omitempty"`
	After             json.RawMessage `json:"after,omitempty"`
	UnchangedActionID string          `json:"unchangedActionId,omitempty"`
}

// ElementOrderChange reports that the relative order of elements
// present in both base and candidate changed on a page. Order affects
// layout and stacking. Before/After are the full element ID lists.
type ElementOrderChange struct {
	PageID string   `json:"pageId"`
	Before []string `json:"before"`
	After  []string `json:"after"`
}

// Diff is the deterministic structured difference between a base and
// a validated candidate, computed on the server, never from model
// claims.
type Diff struct {
	Changes      []ResourceChange     `json:"changes"`
	ElementOrder []ElementOrderChange `json:"elementOrder"`
}

// MaxDiffBytes bounds the canonical serialized Diff between two
// definitions that are each within MaxWorkBytes (D7 section 9:
// candidate/diff storage must be bounded). Every ResourceChange carries
// full before/after values, so the worst case (every resource replaced)
// holds the whole base plus the whole candidate; the 64 KiB margin
// covers change envelopes, field paths and element order lists.
// It is derived from MaxWorkBytes rather than configured separately,
// so raising the candidate limit cannot make valid diffs unstorable.
const MaxDiffBytes = 2*MaxWorkBytes + 64<<10

// Empty reports whether the candidate is identical to the base.
func (d *Diff) Empty() bool { return len(d.Changes) == 0 && len(d.ElementOrder) == 0 }

// ComputeDiff compares two valid definitions. Output ordering is
// deterministic: kinds in fixed order, resources by ID, elements by
// page ID then element ID.
func ComputeDiff(base, cand *WorkDefinition) (*Diff, error) {
	if base == nil || cand == nil {
		return nil, fmt.Errorf("diff requires base and candidate")
	}
	d := &Diff{Changes: []ResourceChange{}, ElementOrder: []ElementOrderChange{}}

	type workHead struct {
		SchemaVersion int     `json:"schemaVersion"`
		Title         string  `json:"title"`
		Opening       Opening `json:"opening"`
		EntryPageID   string  `json:"entryPageId"`
	}
	bh := workHead{base.SchemaVersion, base.Title, base.Opening, base.EntryPageID}
	ch := workHead{cand.SchemaVersion, cand.Title, cand.Opening, cand.EntryPageID}
	if c, err := compare(KindWork, "", "", bh, ch, true, true); err != nil {
		return nil, err
	} else if c != nil {
		d.Changes = append(d.Changes, *c)
	}

	if err := diffMap(d, KindCharacter, base.Characters, cand.Characters); err != nil {
		return nil, err
	}
	if err := diffMap(d, KindVariable, base.Variables, cand.Variables); err != nil {
		return nil, err
	}
	if err := diffMap(d, KindPage, pageHeaders(base.Pages), pageHeaders(cand.Pages)); err != nil {
		return nil, err
	}
	if err := diffElements(d, base.Pages, cand.Pages); err != nil {
		return nil, err
	}
	if err := diffMap(d, KindAction, base.Actions, cand.Actions); err != nil {
		return nil, err
	}
	if err := diffMap(d, KindWorldbookEntry, base.Worldbook, cand.Worldbook); err != nil {
		return nil, err
	}
	if err := diffMap(d, KindAsset, base.Assets, cand.Assets); err != nil {
		return nil, err
	}
	return d, nil
}

func pageHeaders(pages map[string]Page) map[string]PageHeader {
	out := make(map[string]PageHeader, len(pages))
	for id, p := range pages {
		out[id] = PageHeader{Title: p.Title, Layout: p.Layout}
	}
	return out
}

func diffMap[V any](d *Diff, kind string, before, after map[string]V) error {
	for _, id := range unionKeys(before, after) {
		b, inB := before[id]
		a, inA := after[id]
		c, err := compare(kind, id, "", b, a, inB, inA)
		if err != nil {
			return err
		}
		if c != nil {
			d.Changes = append(d.Changes, *c)
		}
	}
	return nil
}

func diffElements(d *Diff, before, after map[string]Page) error {
	for _, pageID := range unionKeys(before, after) {
		be := elementMap(before[pageID].Elements)
		ae := elementMap(after[pageID].Elements)
		for _, id := range unionKeys(be, ae) {
			b, inB := be[id]
			a, inA := ae[id]
			c, err := compare(KindElement, id, pageID, b, a, inB, inA)
			if err != nil {
				return err
			}
			if c == nil {
				continue
			}
			if c.Status == ChangeUpdated && b.ActionID != "" && b.ActionID == a.ActionID {
				c.UnchangedActionID = b.ActionID
			}
			d.Changes = append(d.Changes, *c)
		}
		if oc := orderChange(pageID, before[pageID].Elements, after[pageID].Elements); oc != nil {
			d.ElementOrder = append(d.ElementOrder, *oc)
		}
	}
	return nil
}

func elementMap(elements []Element) map[string]Element {
	m := make(map[string]Element, len(elements))
	for _, e := range elements {
		m[e.ID] = e
	}
	return m
}

// orderChange compares the relative order of IDs present on both
// sides. Pure insertions and removals are not order changes.
func orderChange(pageID string, before, after []Element) *ElementOrderChange {
	bIDs, aIDs := elementIDs(before), elementIDs(after)
	inA := make(map[string]bool, len(aIDs))
	for _, id := range aIDs {
		inA[id] = true
	}
	inB := make(map[string]bool, len(bIDs))
	for _, id := range bIDs {
		inB[id] = true
	}
	var bc, ac []string
	for _, id := range bIDs {
		if inA[id] {
			bc = append(bc, id)
		}
	}
	for _, id := range aIDs {
		if inB[id] {
			ac = append(ac, id)
		}
	}
	if reflect.DeepEqual(bc, ac) {
		return nil
	}
	return &ElementOrderChange{PageID: pageID, Before: bIDs, After: aIDs}
}

func elementIDs(elements []Element) []string {
	ids := make([]string, len(elements))
	for i, e := range elements {
		ids[i] = e.ID
	}
	return ids
}

func compare(kind, id, pageID string, before, after any, inB, inA bool) (*ResourceChange, error) {
	c := &ResourceChange{Kind: kind, ID: id, PageID: pageID}
	var err error
	if inB {
		if c.Before, err = json.Marshal(before); err != nil {
			return nil, fmt.Errorf("diff %s %q: %w", kind, id, err)
		}
	}
	if inA {
		if c.After, err = json.Marshal(after); err != nil {
			return nil, fmt.Errorf("diff %s %q: %w", kind, id, err)
		}
	}
	switch {
	case inB && !inA:
		c.Status = ChangeRemoved
	case !inB && inA:
		c.Status = ChangeAdded
	case inB && inA:
		fields, err := changedFields(c.Before, c.After)
		if err != nil {
			return nil, fmt.Errorf("diff %s %q: %w", kind, id, err)
		}
		if len(fields) == 0 {
			return nil, nil
		}
		c.Status = ChangeUpdated
		c.Fields = fields
	default:
		return nil, nil
	}
	return c, nil
}

// changedFields compares two JSON values structurally. Objects are
// descended field by field; arrays and scalars compare as a whole.
func changedFields(before, after json.RawMessage) ([]string, error) {
	var b, a any
	if err := json.Unmarshal(before, &b); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(after, &a); err != nil {
		return nil, err
	}
	var out []string
	walkFields("", b, a, &out)
	return out, nil
}

func walkFields(prefix string, b, a any, out *[]string) {
	bm, bok := b.(map[string]any)
	am, aok := a.(map[string]any)
	if bok && aok {
		for _, k := range unionKeys(bm, am) {
			p := k
			if prefix != "" {
				p = prefix + "." + k
			}
			walkFields(p, bm[k], am[k], out)
		}
		return
	}
	if !reflect.DeepEqual(b, a) {
		if prefix == "" {
			prefix = "$"
		}
		*out = append(*out, prefix)
	}
}

func unionKeys[V1, V2 any](a map[string]V1, b map[string]V2) []string {
	keys := make([]string, 0, len(a)+len(b))
	for k := range a {
		keys = append(keys, k)
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}
