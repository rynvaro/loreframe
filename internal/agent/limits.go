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
	// CreatorRunRetainedReservationBytes is the conservative
	// per-Run retention reservation for one creator Run, used by
	// T10's session admission accounting. It is a reservation
	// estimate, NOT a verified hard bound on what Axiom retains
	// for a Run: no code in this service enforces it as a cap on
	// stored bytes, and the store's retained representation also
	// holds failure results, tool-call/message/step metadata and
	// published history copies beyond the enforced caps.
	//
	// Basis: the enforced per-Run caps sum to about 2.02 MiB
	// (admitted input 16 KiB + model output MaxRunOutputBytes
	// 1 MiB + tool results MaxCreatorRunToolResultBytes 1 MiB),
	// and the measured retained representations in
	// TestCreatorRunRetainedRepresentation stay inside the
	// reservation with room to spare: a small successful Run
	// retains a 6,913 byte Run snapshot; a successful Run with a
	// near-cap (~900 KiB) reply retains a 794,241 byte Run
	// snapshot plus a 788,887 byte published history copy
	// (1,583,128 bytes combined); a capacity-failed Run retains
	// a 5,926 byte Run snapshot and a 0 byte session delta,
	// because the engine commits no partial response on a
	// stream error. The remaining headroom covers message,
	// tool-call and step metadata, failure notices and the
	// tool-result-heavy success case the caps already bound.
	//
	// T10 admission policy (T10 owns the gate; this constant is
	// its accounting unit): a conversation retains at most 32
	// model turn attempts (D7 §9 / persistence-api), so one
	// session's quota is 32 reservations (128 MiB). Before
	// admitting a Run, T10 checks reserved + one reservation
	// against the quota and rejects with capacity_exceeded when
	// the quota is exhausted — no Run is started, no model call
	// is made. A reservation is released when its Run record is
	// deleted (session deletion / idle-session deletion); an
	// uncertain outcome keeps its reservation until terminally
	// reconciled. History is never trimmed or compacted to make
	// room, and retention never accumulates without bound: the
	// quota, not compaction, is what stops growth.
	CreatorRunRetainedReservationBytes = 4 * 1024 * 1024
	// MaxCreatorFinalTextEncodedBytes bounds the JSON-encoded size
	// of one creator Run's final text (the answer, or the
	// acknowledgement of a saved proposal) before publication. It
	// is the wire-compatible bound, not the Run output bound: the
	// final text travels inside a 2 MiB JSON envelope, and Go's
	// JSON encoder expands "<", ">" and "&" to six-byte escapes,
	// so a raw reply inside the 1 MiB Run output bound can encode
	// past the cap and be unreturnable on every attempt, with no
	// creator history route to retrieve it from. A 900 KiB reply
	// of ordinary text encodes to ~900 KiB and fits; 400 KiB of
	// "<" encodes to ~2.4 MiB and does not. The bound is the 2 MiB
	// response cap minus a 4 KiB envelope allowance for the Run
	// reference, outcome and proposal identity (the actual
	// overhead is a few hundred bytes); anything over it is a
	// typed capacity_exceeded at finalize time, never a
	// storage_failed on retrieval. It is deliberately separate
	// from the tool budgets: tool arguments and staged candidates
	// have their own 1 MiB cumulative bounds for what the Run may
	// produce while working; this bound is about the final text
	// the host publishes. A saved proposal's acknowledgement over
	// the bound is dropped, not failed: the durable proposal and
	// its reference stay returnable.
	MaxCreatorFinalTextEncodedBytes = 2*1024*1024 - 4*1024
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
	// DefaultDialogueReconcileTimeout bounds the drain after an
	// interrupted dialogue wait: the adapter requests cancellation
	// and waits at most this long for the Run to terminate before
	// reconciling the stored snapshots. It is at least the single
	// invocation timeout, so a cooperative cancellation has time
	// to land; a Run still in flight afterwards is reported
	// uncertain rather than waited on without bound.
	DefaultDialogueReconcileTimeout = 60 * time.Second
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
	// MaxCreatorAttemptsPerSession bounds the model turn attempts
	// of one creator conversation (D7 §9: 32 attempts per logical
	// conversation). An attempt is an admitted Run: durable
	// replays and pre-Run rejections count nothing. Past the cap
	// the manager rejects with capacity_exceeded before any model
	// call.
	MaxCreatorAttemptsPerSession = 32
	// DefaultCreatorIdleTimeout bounds creator session idleness
	// (D7 §9: 30 min idle). An idle session is reclaimed by the
	// sweeper; its retained-byte reservations release with it.
	DefaultCreatorIdleTimeout = 30 * time.Minute
	// DefaultCreatorMaxCreationRecords bounds the retained creator
	// session creation retry records (D7 §4). A live session's
	// record is never evicted; only records whose session is gone
	// are evicted to make room, and a new creation is rejected
	// with capacity_exceeded when every slot belongs to a retained
	// session. Creation idempotency is only guaranteed while the
	// record is retained; once the bound evicts a removed
	// session's record there is no deduplication promise for that
	// request ID.
	DefaultCreatorMaxCreationRecords = 64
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
