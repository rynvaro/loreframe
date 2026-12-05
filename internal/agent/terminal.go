package agent

import "github.com/rynvaro/axiom/domain"

// Shared terminal-reconciliation helpers, owned by T08 (#37). The
// dialogue path (T07) and the creator path (T08) both reconcile a
// terminal Run against the Session snapshot that published it, and
// both must classify a terminal Run failure the same way. These are
// the single definitions both paths use, so a combined tree never
// declares them twice and the two paths cannot drift apart. No
// second registry or coordinator: a helper here is a pure function
// over the snapshots, never shared mutable state.

// historyHas reports whether the published session history holds a
// message with the given ID from the given Run. Both the message
// identity and the Run identity must match: an ID alone proves
// nothing when another Run could have produced a message with the
// same ID.
func historyHas(history []domain.Message, messageID, runID string) bool {
	for i := range history {
		if history[i].ID == messageID && history[i].RunID == runID {
			return true
		}
	}
	return false
}

// historyHasRun reports whether the published session history holds
// any message from the given Run. Under Isolate a failed or
// cancelled Run publishes nothing, so any message from it is
// inconsistent stored state.
func historyHasRun(history []domain.Message, runID string) bool {
	for i := range history {
		if history[i].RunID == runID {
			return true
		}
	}
	return false
}

// terminalFailureClass is the shared classification of a terminal
// Run failure. It distinguishes the two timeout forms (Run deadline
// and single-invocation timeout) from step-budget exhaustion: only
// the timeout forms are model_timeout (HTTP 504); step exhaustion
// is a generic model failure. The classes name the outcome, not a
// new error taxonomy: callers map them onto the existing player
// codes.
type terminalFailureClass int

const (
	// terminalFailureModel is a generic model or provider failure,
	// including protocol violations.
	terminalFailureModel terminalFailureClass = iota
	// terminalFailureTimeout is a Run deadline or an invocation
	// timeout: the Run ran out of time.
	terminalFailureTimeout
	// terminalFailureCancelled is an explicitly cancelled Run.
	terminalFailureCancelled
	// terminalFailureStepBudget is an exhausted step budget: the
	// Run stopped for taking too many steps, not for timing out.
	terminalFailureStepBudget
	// terminalFailureInternal is an internal engine failure.
	terminalFailureInternal
	// terminalFailureStorage is a storage failure.
	terminalFailureStorage
)

// classifyTerminalFailure maps a pinned Axiom terminal RunError to
// the shared class. The pinned messages are fixed strings in the
// engine (internal/execution/run_terminal.go and run_model.go at
// the pinned revision): "run deadline exceeded" and "run step
// budget exhausted" are ErrorLimitExceeded, "model invocation
// timed out" is ErrorModel. An ErrorLimitExceeded failure with any
// other message is classified as step budget: a timeout is only
// claimed for the pinned timeout forms, never by default.
func classifyTerminalFailure(failure *domain.RunError) terminalFailureClass {
	if failure == nil {
		return terminalFailureModel
	}
	switch failure.Code {
	case domain.ErrorLimitExceeded:
		if failure.Message == "run deadline exceeded" {
			return terminalFailureTimeout
		}
		return terminalFailureStepBudget
	case domain.ErrorModel:
		if failure.Message == "model invocation timed out" {
			return terminalFailureTimeout
		}
		return terminalFailureModel
	case domain.ErrorCancelled:
		return terminalFailureCancelled
	case domain.ErrorInternal:
		return terminalFailureInternal
	case domain.ErrorStorage:
		return terminalFailureStorage
	default:
		return terminalFailureModel
	}
}
