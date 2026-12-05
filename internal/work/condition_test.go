package work

import (
	"encoding/json"
	"testing"
)

func mustCondition(t *testing.T, data string) *Condition {
	t.Helper()
	var c Condition
	if err := json.Unmarshal([]byte(data), &c); err != nil {
		t.Fatalf("unmarshal condition %s: %v", data, err)
	}
	return &c
}

func TestEvaluate(t *testing.T) {
	vars := map[string]Variable{
		"done":  {Type: VarBoolean, Default: json.RawMessage("false")},
		"count": {Type: VarInteger, Default: json.RawMessage("0")},
		"score": {Type: VarNumber, Default: json.RawMessage("0.5")},
		"name":  {Type: VarString, Default: json.RawMessage(`"a"`)},
	}
	cases := []struct {
		name    string
		cond    *Condition
		values  map[string]any
		want    bool
		wantErr bool
	}{
		{"nil is true", nil, map[string]any{}, true, false},
		{"boolean match", mustCondition(t, `{"all":[{"variable":"done","equals":true}]}`),
			map[string]any{"done": true}, true, false},
		{"boolean mismatch", mustCondition(t, `{"all":[{"variable":"done","equals":true}]}`),
			map[string]any{"done": false}, false, false},
		{"boolean no coercion", mustCondition(t, `{"all":[{"variable":"done","equals":true}]}`),
			map[string]any{"done": "true"}, false, true},
		{"integer match", mustCondition(t, `{"all":[{"variable":"count","equals":3}]}`),
			map[string]any{"count": int64(3)}, true, false},
		{"integer float64 value", mustCondition(t, `{"all":[{"variable":"count","equals":3}]}`),
			map[string]any{"count": float64(3)}, false, true},
		{"integer out-of-range value", mustCondition(t, `{"all":[{"variable":"count","equals":3}]}`),
			map[string]any{"count": int64(9007199254740992)}, false, true},
		{"integer mismatch", mustCondition(t, `{"all":[{"variable":"count","equals":3}]}`),
			map[string]any{"count": int64(4)}, false, false},
		{"number match", mustCondition(t, `{"all":[{"variable":"score","equals":0.5}]}`),
			map[string]any{"score": 0.5}, true, false},
		{"number int value", mustCondition(t, `{"all":[{"variable":"score","equals":1}]}`),
			map[string]any{"score": int64(1)}, true, false},
		{"string match", mustCondition(t, `{"all":[{"variable":"name","equals":"a"}]}`),
			map[string]any{"name": "a"}, true, false},
		{"string mismatch", mustCondition(t, `{"all":[{"variable":"name","equals":"a"}]}`),
			map[string]any{"name": "b"}, false, false},
		{"string no coercion", mustCondition(t, `{"all":[{"variable":"name","equals":"1"}]}`),
			map[string]any{"name": int64(1)}, false, true},
		{"conjunction all true", mustCondition(t, `{"all":[{"variable":"done","equals":true},{"variable":"count","equals":2}]}`),
			map[string]any{"done": true, "count": int64(2)}, true, false},
		{"conjunction one false", mustCondition(t, `{"all":[{"variable":"done","equals":true},{"variable":"count","equals":2}]}`),
			map[string]any{"done": true, "count": int64(3)}, false, false},
		{"undeclared variable", mustCondition(t, `{"all":[{"variable":"nope","equals":1}]}`),
			map[string]any{}, false, true},
		{"missing value", mustCondition(t, `{"all":[{"variable":"done","equals":true}]}`),
			map[string]any{}, false, true},
		{"wrong operand type", mustCondition(t, `{"all":[{"variable":"count","equals":"3"}]}`),
			map[string]any{"count": int64(3)}, false, true},
	}
	for _, tc := range cases {
		got, err := Evaluate(tc.cond, vars, tc.values)
		if tc.wantErr {
			if err == nil {
				t.Errorf("Evaluate(%s) = %v, want error", tc.name, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("Evaluate(%s): %v", tc.name, err)
			continue
		}
		if got != tc.want {
			t.Errorf("Evaluate(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestEvaluateEmptyCondition(t *testing.T) {
	vars := map[string]Variable{}
	cond := &Condition{All: []Predicate{}}
	if got, err := Evaluate(cond, vars, map[string]any{}); err == nil {
		t.Errorf("Evaluate(empty all) = %v, nil error; want an error", got)
	}
}
