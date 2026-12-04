package agent

import (
	"errors"
	"fmt"
	"time"
)

// Enforceable Loreframe-side limits (docs/design/persistence-api.md
// §9). Axiom enforces Run steps, timeouts and tool schema/argument
// bounds itself; these are the additional host bounds T06 verifies.
// Exact byte budgets are implementation choices, not performance
// claims; they are enforced, never silently trimmed around.
const (
	// MaxInputBytes bounds one user input (creator instruction or
	// player message) admitted to a Run.
	MaxInputBytes = 16 * 1024
	// MaxDerivedRequestBytes bounds the derived model request the
	// ContextModel hands to the provider: the sum of message text
	// bytes and tool definition schema bytes. It bounds the host
	// contribution to one provider request; the adapter enforces its
	// own per-invocation response budget.
	MaxDerivedRequestBytes = 256 * 1024
	// MaxTraceBytes bounds one captured outgoing provider request in
	// the local debug trace (D7 per-trace bound).
	MaxTraceBytes = 256 * 1024
	// MaxTracesPerSession bounds the retained debug traces of one
	// conversation. Older traces are dropped; traces are process
	// local and removed with the conversation.
	MaxTracesPerSession = 32
	// CharacterMaxSteps bounds one character dialogue Run: a text
	// only agent normally needs one model invocation.
	CharacterMaxSteps = 1
	// CreatorMaxSteps bounds one creator Run, which may iterate over
	// scoped tools.
	CreatorMaxSteps = 16
	// RunTimeout bounds one Run; InvocationTimeout bounds a single
	// model or tool invocation inside it.
	RunTimeout        = 120 * time.Second
	InvocationTimeout = 60 * time.Second
)

// DefaultMaxDerivedRequestBytes is the ContextModel request bound
// used when a wrapper is built without an explicit value.
const DefaultMaxDerivedRequestBytes = MaxDerivedRequestBytes

// ValidateInput rejects a user input that exceeds the admitted byte
// bound. It runs before any model call is admitted, so an oversized
// input never reaches the provider. The error names the bound and
// never echoes the input.
func ValidateInput(input string) error {
	if len(input) > MaxInputBytes {
		return fmt.Errorf("%w: limit is %d bytes", ErrInputTooLarge, MaxInputBytes)
	}
	return nil
}

// ErrInputTooLarge reports a rejected oversized input. Callers test
// for it with errors.Is.
var ErrInputTooLarge = errors.New("agent: input exceeds the allowed size")
