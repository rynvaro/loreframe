package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/rynvaro/axiom/domain"
)

func TestCreatorDiagnosticsReportsActionableRejection(t *testing.T) {
	env := newCreatorTestEnv(t)
	var summaries, steps []string
	svc, err := NewCreatorService(env.rt, env.works, env.store, testCreatorCatalog(t),
		WithCreatorDiagnostics(func(line string) { summaries = append(summaries, line) }),
		WithCreatorStepDiagnostics(func(line string) { steps = append(steps, line) }))
	if err != nil {
		t.Fatal(err)
	}
	env.svc = svc
	out := env.send(t, "diagnostic-session", "diagnostic-request", "creator add character with missing id")
	if out.Kind != CreatorOutcomeProposalSaved || len(summaries) != 1 {
		t.Fatalf("outcome=%s, summaries=%d", out.Kind, len(summaries))
	}
	for _, token := range []string{"CREATOR_DIAG run=" + string(out.Ref.RunID), "steps=5/32", "outcome=proposal_saved",
		"2:propose_changes:failed:tool_error:missing_operation_id", "4:propose_changes:succeeded"} {
		if !strings.Contains(summaries[0], token) {
			t.Errorf("summary %q missing %q", summaries[0], token)
		}
	}
	if len(steps) != 5 ||
		!strings.Contains(steps[1], "step=2 kind=propose_changes status=failed code=tool_error") ||
		!strings.Contains(steps[1], "model_step=1 rejection=missing_operation_id") ||
		!strings.Contains(steps[3], "step=4 kind=propose_changes status=succeeded") ||
		!strings.Contains(steps[0], "tool_calls=1") {
		t.Fatalf("unexpected step diagnostics: %q", steps)
	}
	for _, secret := range []string{"diagnostic-session", "diagnostic-request", "Brook", "bookseller", "operations["} {
		if strings.Contains(summaries[0], secret) || strings.Contains(strings.Join(steps, "\n"), secret) {
			t.Fatalf("summary leaks %q", secret)
		}
	}
}

func TestCreatorDiagnosticsRedactsUnknownToolAndRepeatedLookup(t *testing.T) {
	snapshot := domain.RunSnapshot{
		Transcript: []domain.Message{{ModelStepID: "private-step", ToolCalls: []domain.ToolCall{
			{ID: "a", Name: ToolListResources, Arguments: `{"kind":"page","filter":"secret-argument"}`},
			{ID: "b", Name: ToolListResources, Arguments: `{"kind":"page","filter":"secret-argument"}`},
			{ID: "c", Name: "secret-unregistered-tool"},
			{ID: "d", Name: ToolProposeChanges},
		}}, {ToolResult: &domain.ToolResult{ModelStepID: "private-step", CallID: "d", Failure: &domain.RunError{
			Code: domain.ErrorTool, Message: "proposal rejected (candidate): invalid_reference at secret-resource-id;",
		}}}},
		Steps: []domain.Step{
			{Ordinal: 1, ModelStepID: "private-step", ToolCallID: "a", Kind: domain.StepKindTool, Status: "succeeded"},
			{Ordinal: 2, ModelStepID: "private-step", ToolCallID: "b", Kind: domain.StepKindTool, Status: "succeeded"},
			{Ordinal: 3, ModelStepID: "private-step", ToolCallID: "c", Kind: domain.StepKindTool, Status: "failed"},
			{Ordinal: 4, ModelStepID: "private-step", ToolCallID: "d", Kind: domain.StepKindTool, Status: "failed"},
		},
	}
	line := creatorDiagnosticLine(snapshot, nil, nil, nil)
	want := "1:list_resources:succeeded:kind=page:scope=false:filter=true:total=unknown:cut=unknown,2:list_resources:succeeded:kind=page:scope=false:filter=true:total=unknown:cut=unknown:repeat_lookup,3:unknown_tool:failed,4:propose_changes:failed:tool_error:candidate_reference:ops=unknown"
	if !strings.HasSuffix(line, want) || strings.Contains(line, "secret") || strings.Contains(line, "private-step") {
		t.Fatalf("unexpected diagnostic line: %q", line)
	}
}

func TestCreatorDiagnosticPinpointsMalformedAction(t *testing.T) {
	env := newCreatorTestEnv(t)
	var summary string
	svc, err := NewCreatorService(env.rt, env.works, env.store, testCreatorCatalog(t),
		WithCreatorDiagnostics(func(line string) { summary = line }))
	if err != nil {
		t.Fatal(err)
	}
	env.svc = svc
	out := env.send(t, "diagnostic-session", "diagnostic-request", "creator add interaction with malformed action")
	if out.Kind != CreatorOutcomeProposalSaved || out.Proposal == nil {
		t.Fatalf("outcome=%s, want pending proposal", out.Kind)
	}
	want := "2:propose_changes:failed:tool_error:invalid_operation:op0.unknown_field.action"
	if !strings.Contains(summary, want) || !strings.Contains(summary, "4:propose_changes:succeeded") {
		t.Fatalf("diagnostic = %q, want %q and successful correction", summary, want)
	}
	wire := string(env.fixture.body(1))
	// The assistant tool-call history still contains the malformed input
	// by design. Inspect only the correlated tool result, not that history.
	var request wireRequest
	if err := json.Unmarshal([]byte(wire), &request); err != nil {
		t.Fatal(err)
	}
	for _, m := range request.Messages {
		if m.Role != "tool" {
			continue
		}
		if strings.Contains(m.Content, "secretExampleField") || strings.Contains(m.Content, "private value") ||
			strings.Contains(summary, "secretExampleField") || strings.Contains(summary, "private value") {
			t.Fatal("the diagnostic or tool feedback exposed raw content")
		}
		if strings.Contains(m.Content, "reason=unknown_field,field=action") {
			return
		}
	}
	t.Fatal("the provider did not receive the bounded operation guidance")
}
