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
type RuntimeError struct {
	Code    string `json:"code"`
	Phase   string `json:"phase"`
	Message string `json:"message"`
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
