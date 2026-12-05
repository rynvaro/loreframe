package player

import (
	"errors"
	"fmt"

	"github.com/rynvaro/loreframe/internal/work"
)

// Runtime error codes. They mirror the D7 error envelope; T09 owns
// the HTTP mapping.
const (
	// CodeRevisionNotFound covers an unknown work/revision pair.
	CodeRevisionNotFound = "revision_not_found"
	// CodeSessionNotFound covers an unknown play session. Closed and
	// expired sessions are not resurrected; once reclaimed, their ID
	// is unknown and this code is sufficient.
	CodeSessionNotFound = "session_not_found"
	// CodeSessionExpired covers a session that is still known but
	// past its idle deadline. It is only returned when the service
	// can distinguish expiry from absence; otherwise
	// CodeSessionNotFound is used.
	CodeSessionExpired = "session_expired"
	// CodeSessionClosed covers a session whose admission is fenced
	// after a cleanup failure. New operations return this code;
	// only a close retry is admitted.
	CodeSessionClosed = "session_closed"
	// CodeCleanupFailed covers a session cleanup that did not
	// complete. Admission stays fenced and the cleanup record is
	// retained for retry.
	CodeCleanupFailed = "cleanup_failed"
	// CodeOutcomeUnavailable covers an admitted operation whose
	// terminal outcome cannot be safely reconciled. A dialogue
	// turn recorded with this code fences its session: new
	// operations and Close return it until T10 reconciliation
	// resolves the Run outcome. The same-ID retry returns the
	// recorded uncertain outcome and never re-executes the turn.
	CodeOutcomeUnavailable = "outcome_unavailable"
	// CodeInvalidElement covers an element that cannot be activated
	// as addressed: missing from the current page, on a different
	// page, or of a non-interactive kind.
	CodeInvalidElement = "invalid_element"
	// CodeInvalidAction covers an action reference that cannot be
	// resolved from the pinned definition.
	CodeInvalidAction = "invalid_action"
	// CodeActionNotAllowed covers an element or action that exists
	// but may not run now: a hidden element, a failing action
	// condition, or a player message outside a chat layout.
	CodeActionNotAllowed = "action_not_allowed"
	// CodeStaleState covers a request whose expectedStateSequence
	// does not match the authoritative state sequence.
	CodeStaleState = "stale_state"
	// CodeIdempotencyConflict covers a reused request ID with a
	// different operation kind or normalized payload.
	CodeIdempotencyConflict = "idempotency_conflict"
	// CodeBusy covers a competing operation on the same session.
	// The caller may retry; the session is unchanged.
	CodeBusy = "busy"
	// CodeExecutionFailed covers an admitted operation that could
	// not execute: a corrupt staged state or an unresolvable
	// authored reference that validation should have caught.
	CodeExecutionFailed = "execution_failed"
	// CodeModelFailed covers a dialogue turn that the model
	// provider failed. Previously committed gameplay actions and
	// state are preserved.
	CodeModelFailed = "model_failed"
	// CodeCapacityExceeded covers a bounded resource that is full:
	// sessions, actions, events, request records, turns or retained
	// bytes. Nothing is silently evicted to make room.
	CodeCapacityExceeded = "capacity_exceeded"
	// CodeInvalidInput covers well-formed request fields with
	// invalid values: empty IDs, a negative expected sequence, an
	// empty dialogue input.
	CodeInvalidInput = "invalid_input"
	// CodeRequestTooLarge covers a request field over its byte
	// limit, before any decoding or execution.
	CodeRequestTooLarge = "request_too_large"
	// CodeContextTooLarge covers a dialogue/creator turn whose
	// admitted context exceeds the derived-request bound (D7 §9).
	// T09 maps it to HTTP 422.
	CodeContextTooLarge = "context_too_large"
	// CodeModelTimeout covers a model Run that exceeded its
	// invocation or Run deadline (D7 §9). T09 maps it to HTTP 504.
	CodeModelTimeout = "model_timeout"
	// CodeContextBuildFailed covers a host-side failure building
	// the admitted context (matcher, enricher or snapshot read).
	// T09 maps it to HTTP 500 execution_failed with a safe
	// diagnostic.
	CodeContextBuildFailed = "context_build_failed"
)

// RuntimeError is one typed player runtime failure. Code selects the
// D7 envelope; Phase aligns with the work package phase model and
// names the handling stage at which the failure was detected:
// request (addressing and field validation), operation (the
// operation against the pinned definition and authoritative state)
// or candidate (producing or committing the outcome). Session
// addressing failures are request phase; lifecycle failures found
// while resolving a session keep the request phase as well.
//
// RunID, when set, is the Axiom Run the outcome belongs to, within
// the turn's dialogue session. It is correlation metadata, not
// display text: an uncertain outcome (outcome_unavailable) or an
// over-budget committed turn (capacity_exceeded) carries the exact
// Run T10 must reconcile, so the identity is never lost when the
// reply itself is not retained. It is empty when the Run identity
// is unknown: either no Run was admitted for the outcome or the
// reservation released before its identity could be read. An
// uncertain record without a RunID is conservatively foreign (see
// UncertainOwn): T10 must never publish a reply to it, and clears
// the fence after verifying the dialogue session has no active
// Run. RunID never carries untrusted content: Axiom Run IDs are
// 32 hex characters minted by the engine.
type RuntimeError struct {
	Code    string `json:"code"`
	Phase   string `json:"phase"`
	Message string `json:"message"`
	RunID   string `json:"runId,omitempty"`
	// SessionID is the dialogue session the Run in RunID belongs
	// to, when known. It travels with RunID so the HTTP layer can
	// carry the exact Run reference (runRef) in the D7 error
	// envelope: a committed over-budget reply, or a reconciled
	// failure, is retrievable by that reference. It never
	// serializes to the wire on its own: the envelope builds the
	// runRef from it, like UncertainOwn below.
	SessionID string `json:"-"`
	// UncertainOwn, set only on an outcome_unavailable error,
	// says whether the Run in RunID was admitted by this turn
	// (true) or was an active reservation observed before
	// admission, or unknown (false). T10 resolves the two
	// differently: an own Run's reply may be published to this
	// turn once terminal; a foreign Run's reply must never be
	// attached to it, and the busy turn stays unanswered while
	// only the fence clears. False also covers the unknown case
	// (the reservation released before its identity could be
	// read): treat it conservatively as foreign. It never
	// serializes to the wire: it is host-side reconciliation
	// metadata, not a display field.
	UncertainOwn bool `json:"-"`
}

// Error implements the error interface.
func (e *RuntimeError) Error() string {
	if e == nil {
		return "player: <nil error>"
	}
	return fmt.Sprintf("player: %s: %s", e.Code, e.Message)
}

// Is reports whether err is a RuntimeError with the same code, so
// errors.Is(err, &RuntimeError{Code: ...}) works.
func (e *RuntimeError) Is(target error) bool {
	t, ok := target.(*RuntimeError)
	return ok && t.Code == e.Code
}

func errRequest(code, format string, args ...any) *RuntimeError {
	return &RuntimeError{Code: code, Phase: work.PhaseRequest, Message: fmt.Sprintf(format, args...)}
}

func errOperation(code, format string, args ...any) *RuntimeError {
	return &RuntimeError{Code: code, Phase: work.PhaseOperation, Message: fmt.Sprintf(format, args...)}
}

func errCandidate(code, format string, args ...any) *RuntimeError {
	return &RuntimeError{Code: code, Phase: work.PhaseCandidate, Message: fmt.Sprintf(format, args...)}
}

// ErrorCode returns the runtime error code of err, or "" when err
// is not a RuntimeError.
func ErrorCode(err error) string {
	var re *RuntimeError
	if err == nil {
		return ""
	}
	if errors.As(err, &re) {
		return re.Code
	}
	return ""
}

// uncertainFenceError builds the outcome_unavailable error for an
// operation on a session fenced by an unreconciled dialogue
// outcome. runID is the Axiom Run T10 must reconcile, or "" when
// no Run was admitted for the outcome. The Run belongs to the
// dialogue session, not the play session, so the error carries
// the dialogue session identity for the runRef.
func uncertainFenceError(sess *Session, runID string) *RuntimeError {
	return &RuntimeError{Code: CodeOutcomeUnavailable, Phase: work.PhaseRequest, Message: fmt.Sprintf("session %q has an unreconciled dialogue outcome", sess.id), RunID: runID, SessionID: sess.dialogueSessionID}
}
