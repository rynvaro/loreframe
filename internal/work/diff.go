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

// ElementOrderChange reports that the full ordered element ID list of
// a page differs between base and candidate, including additions and
// removals, so distinct stacking orders always yield distinct diffs
// (D5 section 7). Before/After are the full element ID lists; a page
// present on one side only has an empty list on the other.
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

// MaxDiffBytes is the rejection limit for the canonical serialized
// Diff (D7 section 9: candidate/diff storage must be bounded). It is
// not a derived worst case: dense small resources can produce diffs
// far larger than both definitions combined. ComputeDiff rejects a
// larger diff with diff_too_large and never truncates. The value
// scales with MaxWorkBytes so ordinary full rewrites stay storable.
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
	if err := checkDiffSize(d, MaxDiffBytes); err != nil {
		return nil, err
	}
	return d, nil
}

// checkDiffSize rejects a diff whose canonical form exceeds limit.
func checkDiffSize(d *Diff, limit int) error {
	data, err := json.Marshal(d)
	if err != nil {
		return fmt.Errorf("diff: %w", err)
	}
	if len(data) > limit {
		return &ValidationError{Phase: PhaseCandidate, Details: []FieldError{{Path: "$", Code: CodeDiffTooLarge,
			Message: fmt.Sprintf("diff is %d bytes, over the %d byte limit", len(data), limit)}}}
	}
	return nil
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

// orderChange reports any difference in the full ordered element ID
// list, including insertions and removals, so the resulting layout
// order is always part of the review evidence.
func orderChange(pageID string, before, after []Element) *ElementOrderChange {
	bIDs, aIDs := elementIDs(before), elementIDs(after)
	if reflect.DeepEqual(bIDs, aIDs) {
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
