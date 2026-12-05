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
	// ContextModel hands to the provider, measured over every
	// request field plus framing overhead (see requestBytes). It
	// bounds the host contribution to one provider request; the
	// adapter enforces its own per-invocation response budget, and
	// the transport enforces the separate serialized-request bound
	// on the actual wire bytes.
	MaxDerivedRequestBytes = 256 * 1024
	// MaxRunOutputBytes bounds the cumulative model-generated output
	// (assistant text plus tool-call arguments) of one Run,
	// enforced by the ContextModel stream wrapper while the
	// response is produced, not after an unbounded allocation (D7
	// §9). It bounds what one Run can retain in its transcript:
	// the adapter's own 16 MiB per-invocation response budget
	// remains the backstop for models used without the wrapper.
	// A Run whose output exceeds the bound fails with the typed
	// capacity_exceeded diagnostic.
	MaxRunOutputBytes = 1 * 1024 * 1024
	// MaxCreatorRunToolResultBytes bounds the cumulative tool-result
	// bytes one creator Run can produce, enforced by the staging
	// executors. Each result is already capped individually
	// (MaxCreatorToolResultBytes); this bounds their sum, so a Run
	// cannot retain an unbounded transcript through many small
	// results. A call that would exceed the budget is rejected
	// with a PublicError the model can act on.
	MaxCreatorRunToolResultBytes = 1 * 1024 * 1024
	// MaxCreatorRunRetainedBytes is the documented per-Run retained
	// transcript budget for one creator Run: admitted input (16
	// KiB) plus model output (MaxRunOutputBytes) plus tool results
	// (MaxCreatorRunToolResultBytes) plus message, tool-call and
	// notice framing overhead. It is the concrete cumulative
	// admission/retention contract T10 enforces at the session
	// level: a session retains at most its capped number of Runs
	// times this budget, and admission past the session budget
	// reports capacity_exceeded. No transcript is silently
	// trimmed; over-budget Runs fail with the typed capacity
	// outcome instead.
	MaxCreatorRunRetainedBytes = 4 * 1024 * 1024
	// MaxSerializedRequestBytes bounds the actual serialized provider
	// request body on the wire. It is enforced by the HTTP transport
	// independent of DebugTrace, as a backstop against pathological
	// expansion: the derived-request bound (256 KiB) plus the
	// adapter's failure-notice annotation (64 KiB) plus SDK framing
	// is normally far below it, but JSON escaping can expand the
	// serialized form past it even for a request within the derived
	// bound (for example repeated control characters), so a
	// legitimate request can trip it. A request over this bound is
	// rejected before it is sent, and the wrapper reports the typed
	// context_too_large diagnostic for the invocation.
	MaxSerializedRequestBytes = 1 * 1024 * 1024
	// MaxTraceBytes bounds one captured outgoing provider request in
	// the local debug trace (D7 per-trace bound).
	MaxTraceBytes = 256 * 1024
	// MaxTracesPerSession bounds the retained debug traces of one
	// conversation. Older traces are dropped; traces are process
	// local and removed with the conversation.
	MaxTracesPerSession = 32
	// MaxTraceBytesPerSession bounds the retained trace bytes of one
	// conversation: at most MaxTracesPerSession traces of at most
	// MaxTraceBytes each. The byte bound applies alongside the count
	// bound, so one session's traces cannot grow without limit.
	MaxTraceBytesPerSession = MaxTracesPerSession * MaxTraceBytes
	// MaxMessagesPerRequest, MaxToolCallsPerRequest,
	// MaxToolResultsPerRequest and MaxFailureNoticesPerRequest bound
	// the retained history and tool/result accumulation carried into
	// one derived request, alongside the derived-request byte bound.
	// They are generous guardrails against many tiny items adding up
	// to an unbounded request, not tight product budgets. Session
	// level admission, history retention and cleanup belong to the
	// host (T07/T08/T10); this package bounds what one invocation
	// carries and what the trace store retains.
	MaxMessagesPerRequest       = 512
	MaxToolCallsPerRequest      = 128
	MaxToolResultsPerRequest    = 128
	MaxFailureNoticesPerRequest = 64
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
	// DefaultCreatorReconcileTimeout bounds the drain after an
	// interrupted creator wait: the cancelled Run has this long to
	// reach its terminal snapshot before reconciliation decides
	// from stored state.
	DefaultCreatorReconcileTimeout = 60 * time.Second
)

// DefaultMaxDerivedRequestBytes is the ContextModel request bound
// used when a wrapper is built without an explicit value.
const DefaultMaxDerivedRequestBytes = MaxDerivedRequestBytes

// DefaultMaxRunOutputBytes is the ContextModel output bound used
// when a wrapper is built without an explicit value.
const DefaultMaxRunOutputBytes = MaxRunOutputBytes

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

// ErrRequestTooLarge reports a rejected oversized serialized provider
// request: the transport refused to send it. Callers test for it
// with errors.Is.
var ErrRequestTooLarge = errors.New("agent: serialized provider request exceeds the allowed size")
