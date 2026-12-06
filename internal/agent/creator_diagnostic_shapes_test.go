package agent

import (
	"fmt"
	"strings"
	"testing"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/loreframe/internal/work"
)

func TestCreatorDiagnosticLookupEquivalence(t *testing.T) {
	for _, pair := range []struct {
		name, leftTool, rightTool, left, right string
		equivalent                             bool
	}{
		{"omitted equals empty filter", ToolListResources, ToolListResources, `{"kind":"page"}`, `{"filter":"","kind":"page"}`, true},
		{"ignore unused page scope", ToolListResources, ToolListResources, `{"kind":"page"}`, `{"kind":"page","pageId":"not-used"}`, true},
		{"fold filter case", ToolListResources, ToolListResources, `{"kind":"page","filter":"Drama"}`, `{"kind":"page","filter":"DRAMA"}`, true},
		{"keep whitespace", ToolListResources, ToolListResources, `{"kind":"page","filter":"Drama"}`, `{"kind":"page","filter":"Drama "}`, false},
		{"distinct filters", ToolListResources, ToolListResources, `{"kind":"page","filter":"Drama"}`, `{"kind":"page","filter":"Comedy"}`, false},
		{"distinct scopes", ToolListResources, ToolListResources, `{"kind":"element","pageId":"a"}`, `{"kind":"element","pageId":"b"}`, false},
		{"read exact ID", ToolReadResource, ToolReadResource, `{"kind":"page","id":"AAA"}`, `{"kind":"page","id":"aaa"}`, false},
		{"read element scoped", ToolReadResource, ToolReadResource, `{"kind":"element","id":"e","parentPageId":"a"}`, `{"kind":"element","id":"e","parentPageId":"b"}`, false},
		{"read non-element ignores parent", ToolReadResource, ToolReadResource, `{"kind":"page","id":"e"}`, `{"kind":"page","id":"e","parentPageId":"ignored"}`, true},
		{"distinct lookup modes", ToolListResources, ToolReadResource, `{"kind":"page"}`, `{"kind":"page","id":"a"}`, false},
	} {
		t.Run(pair.name, func(t *testing.T) {
			a, _, aOK := lookupDiagnostic(domain.ToolCall{Name: pair.leftTool, Arguments: pair.left}, nil)
			b, _, bOK := lookupDiagnostic(domain.ToolCall{Name: pair.rightTool, Arguments: pair.right}, nil)
			if !aOK || !bOK || (a == b) != pair.equivalent {
				t.Fatalf("lookup semantics differ: valid=%t/%t, equivalent=%t", aOK, bOK, a == b)
			}
		})
	}
	var line strings.Builder
	_, d, ok := lookupDiagnostic(domain.ToolCall{Name: ToolListResources, Arguments: `{"kind":"element","pageId":"secretScope","filter":"secretFilter"}`},
		&domain.ToolResult{Text: `{"total":81,"truncated":true,"resources":[{"id":"secretResult"}]}`})
	d.format(&line)
	if !ok || line.String() != ":kind=element:scope=true:filter=true:total=81:cut=true" {
		t.Fatalf("lookup detail=%q", line.String())
	}
}

func TestCreatorDiagnosticBoundedProposalInput(t *testing.T) {
	var note creatorProposalDiagnostic
	note.classifyInput([]byte(`[{"op":"upsert_page","id":"privatePage"},{"op":"privateOp"},{"OP":"upsert_action"},{"op":"upsert_page","op":"upsert_action"}]`))
	var b strings.Builder
	note.format(&b)
	if b.String() != ":ops=4.upsert_page+unknown+unknown+unknown" {
		t.Fatalf("shape=%q", b.String())
	}
	note = creatorProposalDiagnostic{}
	raw := `[` + strings.Repeat(`{"op":"set_title"},`, work.MaxOperations) + `{"op":"set_title"}]`
	note.classifyInput([]byte(raw))
	b.Reset()
	note.format(&b)
	if b.String() != ":ops=unknown."+strings.Repeat("set_title+", maxDiagnosticOperationKinds-1)+"set_title.truncated" {
		t.Fatalf("oversized shape=%q", b.String())
	}
}

func TestCreatorDiagnosticCorrelationWithReusedCallIDs(t *testing.T) {
	steps := make([]domain.Step, 3)
	calls := make(map[creatorDiagnosticKey]domain.ToolCall)
	results := make(map[creatorDiagnosticKey]*domain.ToolResult)
	for i := range steps {
		model := fmt.Sprint(i)
		key := creatorDiagnosticKey{model, "same-call"}
		steps[i] = domain.Step{ModelStepID: model, ToolCallID: key.callID, Kind: domain.StepKindTool}
		calls[key] = domain.ToolCall{ID: key.callID, Name: ToolProposeChanges}
		if i == 1 {
			results[key] = &domain.ToolResult{Failure: &domain.RunError{Code: domain.ErrorToolRejected}}
		}
	}
	notes := []creatorProposalDiagnostic{{callID: "same-call", count: 1}, {callID: "same-call", count: 2}}
	paired := correlateProposalDiagnostics(steps, calls, results, notes)
	if len(paired) != 2 || paired[creatorDiagnosticKey{"0", "same-call"}].count != 1 ||
		paired[creatorDiagnosticKey{"2", "same-call"}].count != 2 {
		t.Fatal("attributed validation evidence to the wrong model round")
	}
	if paired := correlateProposalDiagnostics(steps, calls, results, notes[:1]); len(paired) != 0 {
		t.Fatal("partial observation must stay unknown")
	}
}

func TestCreatorDiagnosticUnknownTerminalModel(t *testing.T) {
	snap := domain.RunSnapshot{
		Config:  domain.RunConfig{Limits: domain.RunLimits{MaxSteps: 1}},
		Failure: &domain.RunError{Code: domain.ErrorLimitExceeded},
		Steps:   []domain.Step{{ID: "s", Kind: domain.StepKindModel, Status: domain.StepStatusSucceeded}},
		Transcript: []domain.Message{{ModelStepID: "unrelated", Role: domain.MessageRoleAssistant,
			ToolCalls: []domain.ToolCall{{ID: "c", Name: ToolProposeChanges}}}},
	}
	if got := creatorLastModelDiagnostic(snap); got != "unknown" {
		t.Fatalf("unsupported conclusion from terminal snapshot: %s", got)
	}
}
