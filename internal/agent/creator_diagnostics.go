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

type creatorDiagnosticKey struct{ modelStep, callID string }

func creatorDiagnosticLine(snap domain.RunSnapshot, outcome *CreatorOutcome, err error, proposals []creatorProposalDiagnostic) string {
	calls := make(map[creatorDiagnosticKey]domain.ToolCall)
	results := make(map[creatorDiagnosticKey]*domain.ToolResult)
	for _, message := range snap.Transcript {
		for _, call := range message.ToolCalls {
			calls[creatorDiagnosticKey{message.ModelStepID, call.ID}] = call
		}
		if r := message.ToolResult; r != nil {
			results[creatorDiagnosticKey{r.ModelStepID, r.CallID}] = r
		}
	}
	proposalSteps := correlateProposalDiagnostics(snap.Steps, calls, results, proposals)
	lookups := make(map[creatorLookupKey]bool)
	result := "unknown"
	var creatorErr *CreatorError
	if errors.As(err, &creatorErr) {
		result = creatorErr.Code
	} else if outcome != nil {
		result = string(outcome.Kind)
	}
	var line strings.Builder
	fmt.Fprintf(&line, "CREATOR_DIAG run=%s steps=%d/%d terminal=%s code=%s outcome=%s last_model=%s sequence=",
		snap.Ref.RunID, len(snap.Steps), snap.Config.Limits.MaxSteps, snap.Status, creatorDiagnosticCode(snap.Failure), result, creatorLastModelDiagnostic(snap))
	for i, step := range snap.Steps {
		if i == CreatorMaxSteps {
			line.WriteString(",truncated")
			break
		}
		if i > 0 {
			line.WriteByte(',')
		}
		key := creatorDiagnosticKey{step.ModelStepID, step.ToolCallID}
		call := calls[key]
		name := string(step.Kind)
		if step.Kind == domain.StepKindTool {
			switch call.Name {
			case ToolListResources, ToolReadResource, ToolProposeChanges:
				name = call.Name
			default:
				name = "unknown_tool"
			}
		}
		fmt.Fprintf(&line, "%d:%s:%s", step.Ordinal, name, step.Status)
		failure := step.Failure
		if r := results[key]; step.Kind == domain.StepKindTool && r != nil && r.Failure != nil {
			failure = r.Failure
		}
		if failure != nil {
			fmt.Fprintf(&line, ":%s", failure.Code)
			if name == ToolProposeChanges {
				fmt.Fprintf(&line, ":%s", creatorProposalRejection(failure))
			}
		}
		switch name {
		case ToolListResources, ToolReadResource:
			identity, d, ok := lookupDiagnostic(call, results[key])
			if ok {
				d.format(&line)
				if lookups[identity] {
					line.WriteString(":repeat_lookup")
				}
				lookups[identity] = true
			} else {
				line.WriteString(":lookup=unknown")
			}
		case ToolProposeChanges:
			if note, ok := proposalSteps[key]; ok {
				note.format(&line)
			} else {
				line.WriteString(":ops=unknown")
			}
		}
	}
	return line.String()
}

// ToolCall IDs are only per model invocation. Match the complete ordered
// list of executor observations to proposal steps; an interrupted or
// uncorrelatable list is unavailable rather than attached to another round.
func correlateProposalDiagnostics(steps []domain.Step, calls map[creatorDiagnosticKey]domain.ToolCall,
	results map[creatorDiagnosticKey]*domain.ToolResult, notes []creatorProposalDiagnostic) map[creatorDiagnosticKey]creatorProposalDiagnostic {
	keys := make([]creatorDiagnosticKey, 0, len(notes))
	for _, s := range steps {
		key := creatorDiagnosticKey{s.ModelStepID, s.ToolCallID}
		if s.Kind != domain.StepKindTool || calls[key].Name != ToolProposeChanges {
			continue
		}
		if s.Failure != nil && s.Failure.Code == domain.ErrorToolRejected {
			continue
		}
		if result := results[key]; result != nil && result.Failure != nil && result.Failure.Code == domain.ErrorToolRejected {
			continue
		}
		keys = append(keys, key)
	}
	if len(keys) != len(notes) || len(notes) == 0 {
		return nil
	}
	matched := make(map[creatorDiagnosticKey]creatorProposalDiagnostic, len(keys))
	for i, key := range keys {
		if key.callID == "" || key.callID != notes[i].callID {
			return nil
		}
		matched[key] = notes[i]
	}
	return matched
}

func creatorLastModelDiagnostic(snap domain.RunSnapshot) string {
	if snap.Status == domain.RunStatusCompleted && snap.FinalMessageID != "" {
		for _, m := range snap.Transcript {
			if m.ID == snap.FinalMessageID && m.Role == domain.MessageRoleAssistant && m.Text != "" && len(m.ToolCalls) == 0 {
				return "text_completed"
			}
		}
	}
	if snap.Failure == nil || snap.Failure.Code != domain.ErrorLimitExceeded ||
		snap.Config.Limits.MaxSteps < 1 || len(snap.Steps) != snap.Config.Limits.MaxSteps {
		return "unknown"
	}
	for i := len(snap.Steps) - 1; i >= 0; i-- {
		step := snap.Steps[i]
		if step.Kind != domain.StepKindModel {
			continue
		}
		if step.Status != domain.StepStatusSucceeded {
			return "unknown"
		}
		for _, m := range snap.Transcript {
			if m.Role != domain.MessageRoleAssistant || m.ModelStepID != step.ID {
				continue
			}
			for _, call := range m.ToolCalls {
				executed := false
				for _, toolStep := range snap.Steps[i+1:] {
					if toolStep.Kind == domain.StepKindTool && toolStep.ModelStepID == step.ID && toolStep.ToolCallID == call.ID {
						executed = true
						break
					}
				}
				if !executed {
					return "tool_unexecuted_at_budget"
				}
			}
		}
		break
	}
	return "unknown"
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
