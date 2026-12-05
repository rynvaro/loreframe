package player

import (
	"reflect"
)

// variableChanges computes the variable changes between the
// committed values before an action and the staged values after
// it. Only variables whose canonical value actually changed are
// reported. A set to the same value is not a change.
func variableChanges(before, after map[string]any) map[string]VariableChange {
	changes := make(map[string]VariableChange)
	for id, afterValue := range after {
		beforeValue, ok := before[id]
		if !ok {
			// Every declared variable has a value in committed
			// state; a missing before value means corrupt state,
			// so report the assignment rather than dropping it.
			changes[id] = VariableChange{Before: nil, After: afterValue}
			continue
		}
		if !reflect.DeepEqual(beforeValue, afterValue) {
			changes[id] = VariableChange{Before: beforeValue, After: afterValue}
		}
	}
	if len(changes) == 0 {
		return nil
	}
	return changes
}

// buildEvent builds the committed ActionEvent for a successful
// action from the staged outcome. Sequence is the committed
// StateSequence after the action.
func buildEvent(sessionID string, sequence int64, sourcePageID, elementID, actionID, requestID string, beforePageID string, staged *stagedState, beforeValues map[string]any) *ActionEvent {
	return &ActionEvent{
		PlaySessionID:   sessionID,
		Sequence:        sequence,
		SourcePageID:    sourcePageID,
		ElementID:       elementID,
		ActionID:        actionID,
		RequestID:       requestID,
		BeforePageID:    beforePageID,
		AfterPageID:     staged.currentPageID,
		VariableChanges: variableChanges(beforeValues, staged.values),
		Notifications:   append([]string(nil), staged.notifications...),
	}
}
