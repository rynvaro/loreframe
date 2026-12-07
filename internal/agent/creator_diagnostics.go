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

// WithCreatorStepDiagnostics adds bounded, redacted rows for individual steps
// after reconciliation. Search terms are omitted unless separately enabled.
func WithCreatorStepDiagnostics(sink func(string)) CreatorServiceOption {
	return func(s *CreatorService) { s.stepDiagnostics = sink }
}

// WithCreatorSearchQueryDiagnostics discloses only the bounded search term
// in the local step sink. It does not affect summaries or the activity feed.
func WithCreatorSearchQueryDiagnostics() CreatorServiceOption {
	return func(s *CreatorService) { s.searchQueryDiagnostics = true }
}

type creatorDiagnosticKey struct{ modelStep, callID string }

type creatorDiagnosticsReport struct {
	summary string
	steps   []string
}

func creatorDiagnosticLine(snap domain.RunSnapshot, outcome *CreatorOutcome, err error, proposals []creatorProposalDiagnostic) string {
	return buildCreatorDiagnostics(snap, outcome, err, proposals, false, false).summary
}

func buildCreatorDiagnostics(snap domain.RunSnapshot, outcome *CreatorOutcome, err error, proposals []creatorProposalDiagnostic, withSteps, withQuery bool) creatorDiagnosticsReport {
	calls := make(map[creatorDiagnosticKey]domain.ToolCall)
	results := make(map[creatorDiagnosticKey]*domain.ToolResult)
	modelMessages := make(map[string]domain.Message)
	modelOrdinals := make(map[string]int)
	for _, message := range snap.Transcript {
		for _, call := range message.ToolCalls {
			calls[creatorDiagnosticKey{message.ModelStepID, call.ID}] = call
		}
		if r := message.ToolResult; r != nil {
			results[creatorDiagnosticKey{r.ModelStepID, r.CallID}] = r
		}
		if withSteps && message.Role == domain.MessageRoleAssistant {
			modelMessages[message.ModelStepID] = message
		}
	}
	proposalSteps := correlateProposalDiagnostics(snap.Steps, calls, results, proposals)
	lookups := make(map[creatorLookupKey]int)
	searches := make(map[creatorSearchDiagnosticKey]int)
	queries := make(map[string]int)
	batches := make(map[string]int)
	result := "unknown"
	var creatorErr *CreatorError
	if errors.As(err, &creatorErr) {
		result = creatorErr.Code
	} else if outcome != nil {
		result = string(outcome.Kind)
	}
	var report creatorDiagnosticsReport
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
		call, toolResult := calls[key], results[key]
		name := string(step.Kind)
		if step.Kind == domain.StepKindTool {
			name = safeCreatorActivityTool(call.Name)
			if name == "" {
				name = "unknown_tool"
			}
		} else if withSteps && step.Kind == domain.StepKindModel {
			modelOrdinals[step.ID] = step.Ordinal
		}
		failure := step.Failure
		if toolResult != nil && toolResult.Failure != nil {
			failure = toolResult.Failure
		}

		var failureTags, tags strings.Builder
		rejection := ""
		if failure != nil {
			fmt.Fprintf(&failureTags, ":%s", failure.Code)
			if name == ToolProposeChanges {
				rejection = creatorProposalRejection(failure)
				fmt.Fprintf(&failureTags, ":%s", rejection)
			}
		}
		var repeatOf, queryRef int
		var searchQuery *string
		repeatedLookup := false
		switch name {
		case ToolListResources, ToolReadResource:
			if identity, d, ok := lookupDiagnostic(call, toolResult); ok {
				d.format(&tags)
				repeatOf = rememberDiagnosticCall(lookups, identity, step.Ordinal)
				repeatedLookup = repeatOf > 0
			} else {
				tags.WriteString(":lookup=unknown")
			}
		case ToolSearchAssets:
			if identity, d, ok := searchDiagnostic(call, toolResult); ok {
				d.format(&tags)
				if withQuery {
					searchQuery = &identity.query
				}
				repeatOf = rememberDiagnosticCall(searches, identity, step.Ordinal)
				repeatedLookup = repeatOf > 0
				if withSteps && d.query {
					queryRef = rememberDiagnosticCall(queries, identity.query, step.Ordinal)
					if queryRef == 0 {
						queryRef = step.Ordinal
					}
				}
			} else {
				tags.WriteString(":search=unknown")
			}
		case ToolProposeChanges:
			if note, ok := proposalSteps[key]; ok {
				note.format(&tags)
			} else {
				tags.WriteString(":ops=unknown")
			}
			if withSteps {
				if identity, ok := proposalArgumentIdentity(call); ok {
					repeatOf = rememberDiagnosticCall(batches, identity, step.Ordinal)
				}
			}
		}
		fmt.Fprintf(&line, "%d:%s:%s%s%s", step.Ordinal, name, step.Status, failureTags.String(), tags.String())
		if repeatedLookup {
			line.WriteString(":repeat_lookup")
		}
		if withSteps {
			report.steps = append(report.steps, creatorStepDiagnosticLine(snap.Ref.RunID, step, name, failure, rejection, tags.String(),
				repeatOf, queryRef, modelOrdinals[step.ModelStepID], modelMessages[step.ID], toolResult, searchQuery))
		}
	}
	report.summary = line.String()
	return report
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
