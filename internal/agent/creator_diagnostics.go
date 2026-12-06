package agent

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/rynvaro/axiom/domain"
)

// CreatorServiceOption configures a creator service at construction.
type CreatorServiceOption func(*CreatorService)

// WithCreatorDiagnostics sends one redacted terminal summary to a local
// sink. The sink must be safe for concurrent calls. No data is retained by
// the service or exposed through an HTTP route.
func WithCreatorDiagnostics(sink func(string)) CreatorServiceOption {
	return func(s *CreatorService) { s.diagnostics = sink }
}

type creatorDiagnosticCall struct {
	name   string
	repeat bool
}

func creatorDiagnosticLine(snap domain.RunSnapshot, outcome *CreatorOutcome, err error) string {
	type key struct{ modelStep, callID string }
	calls := make(map[key]creatorDiagnosticCall)
	results := make(map[key]*domain.RunError)
	lookups := make(map[[2]string]bool)
	for _, message := range snap.Transcript {
		for _, call := range message.ToolCalls {
			record := creatorDiagnosticCall{name: "unknown_tool"}
			switch call.Name {
			case ToolListResources, ToolReadResource:
				query := [2]string{call.Name, call.Arguments}
				record.name, record.repeat = call.Name, lookups[query]
				lookups[query] = true
			case ToolProposeChanges:
				record.name = call.Name
			}
			calls[key{message.ModelStepID, call.ID}] = record
		}
		if r := message.ToolResult; r != nil {
			results[key{r.ModelStepID, r.CallID}] = r.Failure
		}
	}
	result := "unknown"
	var creatorErr *CreatorError
	if errors.As(err, &creatorErr) {
		result = creatorErr.Code
	} else if outcome != nil {
		result = string(outcome.Kind)
	}
	var line strings.Builder
	fmt.Fprintf(&line, "CREATOR_DIAG run=%s steps=%d/%d terminal=%s code=%s outcome=%s sequence=",
		snap.Ref.RunID, len(snap.Steps), snap.Config.Limits.MaxSteps, snap.Status, creatorDiagnosticCode(snap.Failure), result)
	for i, step := range snap.Steps {
		if i == CreatorMaxSteps {
			line.WriteString(",truncated")
			break
		}
		if i > 0 {
			line.WriteByte(',')
		}
		callKey := key{step.ModelStepID, step.ToolCallID}
		call := calls[callKey]
		name := string(step.Kind)
		if step.Kind == domain.StepKindTool {
			name = call.name
			if name == "" {
				name = "unknown_tool"
			}
		}
		fmt.Fprintf(&line, "%d:%s:%s", step.Ordinal, name, step.Status)
		failure := step.Failure
		if toolFailure := results[callKey]; step.Kind == domain.StepKindTool && toolFailure != nil {
			failure = toolFailure
		}
		if failure != nil {
			fmt.Fprintf(&line, ":%s", failure.Code)
			if name == ToolProposeChanges {
				fmt.Fprintf(&line, ":%s", creatorProposalRejection(failure))
			}
		}
		if call.repeat {
			line.WriteString(":repeat_lookup")
		}
	}
	return line.String()
}

func creatorDiagnosticCode(failure *domain.RunError) string {
	if failure == nil {
		return "none"
	}
	return string(failure.Code)
}

// Only emit literal diagnostic categories, never substrings of a tool's
// failure message. Even a domain validation path can include authored IDs.
var missingProposalID = regexp.MustCompile(`^proposal rejected \(operation\): (?:[^;]+; )*invalid_input at operations\[[0-9]+\]\.id \(required field missing\);`)

func creatorProposalRejection(failure *domain.RunError) string {
	msg := failure.Message
	switch {
	case failure.Code == domain.ErrorToolRejected:
		return "tool_schema"
	case missingProposalID.MatchString(msg):
		return "missing_operation_id"
	case strings.HasPrefix(msg, "proposal rejected (request):"):
		return "malformed_operations"
	case strings.HasPrefix(msg, "proposal rejected (operation):"):
		return "invalid_operation" + operationDiagnosticSuffix(msg)
	case strings.HasPrefix(msg, "proposal rejected (candidate):"):
		switch {
		case strings.Contains(msg, " invalid_reference at "):
			return "candidate_reference"
		case strings.Contains(msg, " invalid_geometry at "):
			return "candidate_geometry"
		default:
			return "candidate_validation"
		}
	case msg == "tool result budget exceeded":
		return "result_budget"
	default:
		return "other"
	}
}
