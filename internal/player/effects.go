package player

import (
	"fmt"

	"github.com/rynvaro/loreframe/internal/work"
)

// stagedState is the temporary state an action stages its effects
// on. It is a copy of the committed state, never the committed
// state itself: any failure discards the staged state with no
// sequence increment and no event.
type stagedState struct {
	currentPageID string
	values        map[string]any
	notifications []string
}

// applyEffects applies effects in authored order to the staged
// state. Conditions are evaluated on admission, not re-evaluated
// midway through a single authored action, and effects run
// sequentially against the staged state.
func applyEffects(def *work.WorkDefinition, staged *stagedState, effects []work.Effect) error {
	for i, eff := range effects {
		if err := applyEffect(def, staged, &eff); err != nil {
			return fmt.Errorf("effect %d: %w", i, err)
		}
	}
	return nil
}

// applyEffect applies one effect to the staged state. The
// definition was validated at session start, so a reference or
// typed value that fails here means the pinned definition or the
// authoritative state is corrupt, and the failure is an execution
// failure rather than an action error.
func applyEffect(def *work.WorkDefinition, staged *stagedState, eff *work.Effect) error {
	switch eff.Kind {
	case work.EffectSet:
		vv, ok := def.Variables[eff.Variable]
		if !ok {
			return errCandidate(CodeExecutionFailed, "effect sets undeclared variable %q", eff.Variable)
		}
		value, err := work.TypedValue(eff.Value, vv.Type)
		if err != nil {
			return errCandidate(CodeExecutionFailed, "effect value for variable %q: %v", eff.Variable, err)
		}
		staged.values[eff.Variable] = value
		return nil
	case work.EffectNavigate:
		if _, ok := def.Pages[eff.PageID]; !ok {
			return errCandidate(CodeExecutionFailed, "effect navigates to missing page %q", eff.PageID)
		}
		staged.currentPageID = eff.PageID
		return nil
	case work.EffectNotify:
		staged.notifications = append(staged.notifications, eff.Text)
		return nil
	default:
		return errCandidate(CodeExecutionFailed, "unknown effect kind %q", string(eff.Kind))
	}
}
