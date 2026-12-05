package work

import (
	"encoding/json"
	"fmt"
	"testing"
)

// Review P1-1: direct Go callers get the same contract as decoded input.
func TestApplyBatchDirectGoContract(t *testing.T) {
	base := loadBase(t)
	many := make([]Operation, MaxOperations+1)
	for i := range many {
		many[i] = Operation{Op: OpSetTitle, Title: "x"}
	}
	cases := map[string][]Operation{
		"nil batch":       nil,
		"empty batch":     {},
		"over count":      many,
		"nil character":   {{Op: OpUpsertCharacter, ID: "c"}},
		"forbidden field": {{Op: OpSetTitle, Title: "x", ID: "y"}},
		"unknown op":      {{Op: "delete_page", ID: "p"}},
		"invalid id":      {{Op: OpUpsertVariable, ID: "bad id", Variable: &Variable{Type: VarBoolean, Default: json.RawMessage(`true`)}}},
	}
	for name, ops := range cases {
		t.Run(name, func(t *testing.T) {
			cand, err := ApplyBatch(base, ops, nil)
			if cand != nil || !hasCode(err, CodeInvalidInput) || phaseOf(t, err) != PhaseOperation {
				t.Fatalf("want operation-phase invalid_input and no candidate, got cand=%v err=%v", cand != nil, err)
			}
		})
	}
}

// An empty required value from a Go caller reaches final validation
// instead of being dropped and reported as a missing field.
func TestApplyBatchDirectGoEmptyValue(t *testing.T) {
	_, err := ApplyBatch(loadBase(t), []Operation{{Op: OpSetTitle}}, nil)
	d := firstDetail(t, err)
	if d.Path != "title" || d.Code != CodeInvalidInput || phaseOf(t, err) != PhaseCandidate {
		t.Fatalf("got %+v phase %q, want candidate-phase invalid_input at title", d, phaseOf(t, err))
	}
}

// ownedElement returns the t_own element inside the candidate's storage.
func ownedElement(c *WorkDefinition) *Element {
	els := c.Pages["shop"].Elements
	return &els[elementIndex(els, "t_own")]
}

func metKeeper() *Condition {
	return &Condition{All: []Predicate{{Variable: "metKeeper", Equals: json.RawMessage(`true`)}}}
}

// Review P1-1: the candidate and the input operations never share
// mutable storage, in either direction.
func TestApplyBatchOwnsNestedValues(t *testing.T) {
	base := loadBase(t)
	cases := map[string]struct {
		ops        []Operation
		opValue    func([]Operation) string
		candValue  func(*WorkDefinition) string
		mutateOp   func([]Operation)
		mutateCand func(*WorkDefinition)
	}{
		"variable default": {
			ops:        []Operation{{Op: OpUpsertVariable, ID: "v_own", Variable: &Variable{Type: VarString, Default: json.RawMessage(`"orig"`)}}},
			opValue:    func(o []Operation) string { return string(o[0].Variable.Default) },
			candValue:  func(c *WorkDefinition) string { return string(c.Variables["v_own"].Default) },
			mutateOp:   func(o []Operation) { copy(o[0].Variable.Default, `"XXXX"`) },
			mutateCand: func(c *WorkDefinition) { copy(c.Variables["v_own"].Default, `"YYYY"`) },
		},
		"element rect and condition": {
			ops: []Operation{{Op: OpUpsertElement, PageID: "shop", Element: &Element{ID: "t_own", Kind: ElementText, Text: "x",
				Rect: &Rect{X: 0.1, Y: 0.1, Width: 0.2, Height: 0.2}, VisibleWhen: metKeeper()}}},
			opValue: func(o []Operation) string {
				return fmt.Sprint(o[0].Element.Rect.X, string(o[0].Element.VisibleWhen.All[0].Equals))
			},
			candValue: func(c *WorkDefinition) string {
				e := ownedElement(c)
				return fmt.Sprint(e.Rect.X, string(e.VisibleWhen.All[0].Equals))
			},
			mutateOp: func(o []Operation) {
				o[0].Element.Rect.X = 0.5
				copy(o[0].Element.VisibleWhen.All[0].Equals, "fals")
			},
			mutateCand: func(c *WorkDefinition) {
				e := ownedElement(c)
				e.Rect.X = 0.7
				copy(e.VisibleWhen.All[0].Equals, "nope")
			},
		},
		"action effects and condition": {
			ops: []Operation{{Op: OpUpsertAction, ID: "a_own", Action: &Action{When: metKeeper(), Effects: []Effect{{Kind: EffectNotify, Text: "hi"}}}}},
			opValue: func(o []Operation) string {
				return o[0].Action.Effects[0].Text + string(o[0].Action.When.All[0].Equals)
			},
			candValue: func(c *WorkDefinition) string {
				a := c.Actions["a_own"]
				return a.Effects[0].Text + string(a.When.All[0].Equals)
			},
			mutateOp: func(o []Operation) {
				o[0].Action.Effects[0].Text = "op"
				copy(o[0].Action.When.All[0].Equals, "fals")
			},
			mutateCand: func(c *WorkDefinition) {
				a := c.Actions["a_own"]
				a.Effects[0].Text = "cand"
				copy(a.When.All[0].Equals, "nope")
			},
		},
		"worldbook keywords and condition": {
			ops: []Operation{{Op: OpUpsertWorldbookEntry, ID: "w_own", Entry: &WorldbookEntry{Enabled: true, Keywords: []string{"key"}, When: metKeeper(), Content: "c"}}},
			opValue: func(o []Operation) string {
				return o[0].Entry.Keywords[0] + string(o[0].Entry.When.All[0].Equals)
			},
			candValue: func(c *WorkDefinition) string {
				e := c.Worldbook["w_own"]
				return e.Keywords[0] + string(e.When.All[0].Equals)
			},
			mutateOp: func(o []Operation) {
				o[0].Entry.Keywords[0] = "op"
				copy(o[0].Entry.When.All[0].Equals, "fals")
			},
			mutateCand: func(c *WorkDefinition) {
				e := c.Worldbook["w_own"]
				e.Keywords[0] = "cand"
				copy(e.When.All[0].Equals, "nope")
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cand, err := ApplyBatch(base, tc.ops, nil)
			if err != nil {
				t.Fatalf("apply: %v", err)
			}
			want := tc.candValue(cand)
			if op := tc.opValue(tc.ops); want != op {
				t.Fatalf("candidate %q differs from operation %q before mutation", want, op)
			}
			tc.mutateOp(tc.ops)
			if got := tc.candValue(cand); got != want {
				t.Fatalf("mutating the operation changed the candidate: %q -> %q", want, got)
			}
			opNow := tc.opValue(tc.ops)
			tc.mutateCand(cand)
			if got := tc.opValue(tc.ops); got != opNow {
				t.Fatalf("mutating the candidate changed the operation: %q -> %q", opNow, got)
			}
		})
	}
}

// Review P2: the duplicate-key detail keeps its specific path and code.
func TestDecodeOperationsDuplicateKeyPath(t *testing.T) {
	_, err := DecodeOperations([]byte(`[{"op":"set_title","title":"a","title":"b"}]`))
	d := firstDetail(t, err)
	if d.Code != CodeDuplicateKey || d.Path != "operations[0].title" {
		t.Fatalf("detail = %+v, want duplicate_key at operations[0].title", d)
	}
}
