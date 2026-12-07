package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/rynvaro/axiom/domain"
)

func TestCreatorStepDiagnosticsIdentifyRepeatsWithoutLoggingValues(t *testing.T) {
	const modelStep = "private-model-step"
	now := time.Unix(1000, 0)
	calls := []domain.ToolCall{
		{ID: "search-a", Name: ToolSearchAssets, Arguments: `{"q":" secret-beach ","role":"background","style":"secret-style"}`},
		{ID: "search-b", Name: ToolSearchAssets, Arguments: `{"role":"background","q":"secret-beach","style":"secret-style","limit":8}`},
		{ID: "search-next", Name: ToolSearchAssets, Arguments: `{"q":"secret-beach","role":"background","style":"secret-style","cursor":"secret-cursor"}`},
		{ID: "search-diff", Name: ToolSearchAssets, Arguments: `{"q":"secret-forest","role":"background","style":"secret-style"}`},
		{ID: "lookup-a", Name: ToolReadResource, Arguments: `{"kind":"page","id":"secret-page"}`},
		{ID: "lookup-b", Name: ToolReadResource, Arguments: `{"id":"secret-page","kind":"page"}`},
		{ID: "proposal-a", Name: ToolProposeChanges, Arguments: `{"operations":[{"op":"set_title","title":"secret-title"}]}`},
		{ID: "proposal-b", Name: ToolProposeChanges, Arguments: `{ "operations" : [{"op":"set_title","title":"secret-title"}] }`},
	}
	snap := domain.RunSnapshot{
		Ref: domain.RunRef{RunID: "report-run", SessionID: "secret-session"},
		Transcript: []domain.Message{{Role: domain.MessageRoleAssistant, ModelStepID: modelStep,
			ToolCalls: calls, Text: "secret-model-output"}},
		Steps: []domain.Step{{ID: modelStep, Ordinal: 1, Kind: domain.StepKindModel, Status: domain.StepStatusSucceeded,
			StartedAt: now, EndedAt: now.Add(3500 * time.Microsecond)}},
	}
	for i, call := range calls {
		snap.Steps = append(snap.Steps, domain.Step{Ordinal: i + 2, Kind: domain.StepKindTool, Status: domain.StepStatusSucceeded,
			ModelStepID: modelStep, ToolCallID: call.ID})
		if call.Name == ToolSearchAssets {
			snap.Transcript = append(snap.Transcript, domain.Message{ToolResult: &domain.ToolResult{
				CallID: call.ID, ModelStepID: modelStep, Text: `{"items":[{"name":"secret-name"}],"nextCursor":"secret-result-cursor"}`,
			}})
		}
	}
	r := buildCreatorDiagnostics(snap, nil, nil, nil, true, false)
	want := map[int]string{
		1: "elapsed_ms=3.500 tool_calls=8 text_bytes=19",
		2: "returned=1 has_more=true query_ref=2",
		3: "query_ref=2 repeat_of=2",
		4: "cursor_set=true",
		5: "query_ref=5",
		7: "repeat_of=6",
		9: "repeat_of=8",
	}
	if len(r.steps) != len(snap.Steps) {
		t.Fatalf("step count: %d", len(r.steps))
	}
	for seq, marker := range want {
		if !strings.Contains(r.steps[seq-1], marker) {
			t.Errorf("step %d missing %q: %s", seq, marker, r.steps[seq-1])
		}
	}
	for _, seq := range []int{2, 4, 5, 6, 8} {
		if strings.Contains(r.steps[seq-1], "repeat_of=") {
			t.Errorf("step %d falsely marked duplicate: %s", seq, r.steps[seq-1])
		}
	}
	if all := r.summary + strings.Join(r.steps, "\n"); strings.Contains(all, "secret") || strings.Contains(all, modelStep) {
		t.Fatalf("diagnostics leaked data: %s", all)
	}
}

func TestCreatorSearchQueryLoggingIsExplicitAndLocal(t *testing.T) {
	long := strings.Repeat("海", 100)
	snap := domain.RunSnapshot{
		Transcript: []domain.Message{{ModelStepID: "model", ToolCalls: []domain.ToolCall{
			{ID: "first", Name: ToolSearchAssets, Arguments: `{"q":" 海边\n海岸\u202e ","role":"background","style":"private-style","cursor":"private-cursor"}`},
			{ID: "long", Name: ToolSearchAssets, Arguments: `{"q":"` + long + `"}`},
		}}},
		Steps: []domain.Step{
			{Ordinal: 1, Kind: domain.StepKindTool, ModelStepID: "model", ToolCallID: "first"},
			{Ordinal: 2, Kind: domain.StepKindTool, ModelStepID: "model", ToolCallID: "long"},
		},
	}
	off := buildCreatorDiagnostics(snap, nil, nil, nil, true, false)
	on := buildCreatorDiagnostics(snap, nil, nil, nil, true, true)
	if on.summary != off.summary || strings.Contains(on.summary+strings.Join(off.steps, ""), "海") {
		t.Fatal("the query escaped the opted-in step sink")
	}
	if !strings.Contains(on.steps[0], `q="海边\n海岸\u202e"`) || strings.Contains(on.steps[0], "\n") ||
		strings.Contains(strings.Join(on.steps, ""), "private-") {
		t.Fatalf("unexpected query disclosure: %q", on.steps[0])
	}
	if !strings.Contains(on.steps[1], `q="`+strings.Repeat("海", 64)+`" q_truncated=true`) {
		t.Fatalf("query was not safely bounded: %q", on.steps[1])
	}
}
