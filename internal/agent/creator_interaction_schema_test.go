package agent

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/rynvaro/axiom/tool"
	"github.com/rynvaro/loreframe/internal/work"
)

func TestCreatorInteractionSchemaPreservesTypedScalars(t *testing.T) {
	defs := creatorToolDefinitions()
	for _, def := range defs {
		if def.Name != ToolProposeChanges {
			continue
		}
		for _, tc := range []struct{ kind, initial, next string }{
			{"boolean", "false", "true"},
			{"integer", "0", "2"},
			{"number", "1.5", "2.25"},
			{"string", `"old"`, `"new"`},
		} {
			t.Run(tc.kind, func(t *testing.T) {
				ops := fmt.Sprintf(`[{"op":"upsert_variable","id":"state","variable":{"type":%q,"default":%s}},{"op":"upsert_action","id":"mark","action":{"when":{"all":[{"variable":"state","equals":%s}]},"effects":[{"kind":"set","variable":"state","value":%s},{"kind":"navigate","pageId":"chat"},{"kind":"notify","text":"Done"}]}}]`, tc.kind, tc.initial, tc.initial, tc.next)
				if err := tool.ValidateArguments(def, `{"operations":`+ops+`}`); err != nil {
					t.Fatalf("kernel tool schema rejected valid %s: %v", tc.kind, err)
				}
				if _, err := work.DecodeOperations([]byte(ops)); err != nil {
					t.Fatalf("work decoder rejected valid %s: %v", tc.kind, err)
				}
			})
		}
		return
	}
	t.Fatal("propose_changes definition missing")
}

func TestCreatorStatefulInteractionUsesAdvertisedSchema(t *testing.T) {
	env := newCreatorTestEnv(t)
	out := env.send(t, "stateful-interaction", "stateful-request", "creator add stateful interaction")
	if out.Kind != CreatorOutcomeProposalSaved || out.Proposal == nil {
		t.Fatalf("outcome=%s, want a saved pending proposal", out.Kind)
	}
	work := out.Proposal.Candidate
	if v := work.Variables["greeted"]; v.Type != "boolean" || string(v.Default) != "false" {
		t.Fatalf("unexpected variable: %+v", v)
	}
	action := work.Actions["greet"]
	if len(action.Effects) != 2 || string(action.Effects[0].Value) != "true" {
		t.Fatalf("unexpected action: %+v", action)
	}
	els := work.Pages["chat"].Elements
	if len(els) != 1 || els[0].ActionID != "greet" {
		t.Fatalf("proposed button not bound to declared action: %+v", els)
	}
	var wire wireRequest
	if err := json.Unmarshal(env.fixture.body(0), &wire); err != nil {
		t.Fatal(err)
	}
	type node struct {
		Properties  map[string]node `json:"properties"`
		Items       *node           `json:"items"`
		Enum        []string        `json:"enum"`
		Description string          `json:"description"`
	}
	for _, def := range wire.Tools {
		if def.Function.Name != ToolProposeChanges {
			continue
		}
		var root node
		if err := json.Unmarshal(def.Function.Parameters, &root); err != nil {
			t.Fatal(err)
		}
		items := root.Properties["operations"].Items
		if items == nil {
			t.Fatal("operation item schema missing")
		}
		variable := items.Properties["variable"]
		effect := items.Properties["action"].Properties["effects"].Items
		if len(variable.Properties["type"].Enum) != 4 || variable.Properties["default"].Description == "" ||
			effect == nil || len(effect.Properties["kind"].Enum) != 3 || effect.Properties["value"].Description == "" {
			t.Fatal("structural variable and effect guidance did not reach the provider")
		}
		return
	}
	t.Fatal("propose_changes wire schema missing")
}

func TestCreatorWorldbookSchemaRequiresExplicitEnablement(t *testing.T) {
	for _, def := range creatorToolDefinitions() {
		if def.Name != ToolProposeChanges {
			continue
		}
		wrap := func(fields string) string {
			return `{"operations":[{"op":"upsert_worldbook_entry","id":"pier","entry":{` + fields + `,"content":"The tide exposes a hidden door."}}]}`
		}
		for _, tc := range []struct {
			fields string
			valid  bool
		}{
			{`"enabled":true,"keywords":["旧码头","老码头"]`, true},
			{`"enabled":false,"keywords":["旧码头"],"when":{"all":[{"variable":"tide","equals":"low"}]}`, true},
			{`"keywords":["旧码头"]`, false},
			{`"enabled":true,"keywords":"旧码头、老码头"`, false},
		} {
			if err := tool.ValidateArguments(def, wrap(tc.fields)); (err == nil) != tc.valid {
				t.Errorf("worldbook arguments %s: got %v, want valid=%t", tc.fields, err, tc.valid)
			}
		}
		return
	}
	t.Fatal("propose_changes definition missing")
}
