package httpapi

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/rynvaro/loreframe/internal/player"
	"github.com/rynvaro/loreframe/internal/work"
)

// Transport error codes. They are not D7 domain codes: they cover
// transport-level rejections the D7 status table does not name
// (unknown routes, wrong methods, a forbidden cross-site origin).
// Domain failures always use the D7 codes from the work and player
// packages.
const (
	// CodeNotFound covers an unknown route.
	CodeNotFound = "not_found"
	// CodeMethodNotAllowed covers a known route called with a
	// method it does not support.
	CodeMethodNotAllowed = "method_not_allowed"
	// CodeForbidden covers a browser write whose Host or Origin is
	// not allowed (D7 section 10 same-origin protection).
	CodeForbidden = "forbidden"
)

// apiError is one transport-level failure: an HTTP status and the D7
// error envelope. Message is a fixed safe diagnostic; it never
// includes definition content, raw request bodies or internal errors.
// Details refine the cause with JSON paths. Context carries typed
// operation-specific fields where known (proposalId, proposalStatus,
// currentHeadRevisionId); it never includes fabricated status.
type apiError struct {
	status  int
	code    string
	message string
	details []work.FieldError
	context map[string]any
}

// Error implements error.
func (e *apiError) Error() string {
	if e == nil {
		return "httpapi: <nil error>"
	}
	return fmt.Sprintf("%s: %s", e.code, e.message)
}

// withContext adds one typed context field and returns the error,
// so callers can enrich an error (for example with the current head
// on a proposal conflict) after mapping.
func (e *apiError) withContext(key string, value any) *apiError {
	if e.context == nil {
		e.context = make(map[string]any)
	}
	e.context[key] = value
	return e
}

// newAPIError builds an apiError with a fixed message.
func newAPIError(status int, code, message string) *apiError {
	return &apiError{status: status, code: code, message: message}
}

// invalidInput builds a 400 invalid_input error with field details.
func invalidInput(details ...work.FieldError) *apiError {
	return &apiError{
		status:  http.StatusBadRequest,
		code:    work.CodeInvalidInput,
		message: "request input is invalid",
		details: details,
	}
}

// malformed builds a 400 malformed_request error with field details.
func malformed(details ...work.FieldError) *apiError {
	return &apiError{
		status:  http.StatusBadRequest,
		code:    work.CodeMalformedRequest,
		message: "request body is not well-formed JSON of the expected shape",
		details: details,
	}
}

// fieldErr builds one field detail.
func fieldErr(path, code, message string) work.FieldError {
	return work.FieldError{Path: path, Code: code, Message: message}
}

// errorEnvelope is the D7 common error envelope (section 8).
type errorEnvelope struct {
	Error errorBody `json:"error"`
}

// errorBody is the envelope payload. Details and Context are omitted
// when empty.
type errorBody struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Details []work.FieldError `json:"details,omitempty"`
	Context map[string]any    `json:"context,omitempty"`
}

// envelope renders e as the D7 error envelope.
func (e *apiError) envelope() errorEnvelope {
	return errorEnvelope{Error: errorBody{
		Code:    e.code,
		Message: e.message,
		Details: e.details,
		Context: e.context,
	}}
}

// fromValidationError maps a work.ValidationError to its D7 envelope.
// The phase, not a detail code alone, selects the envelope (D7
// section 8): request phase is 413 when a detail is request_too_large
// and 400 malformed_request otherwise; operation phase is 400
// invalid_input; candidate phase is 422 with the first detail code
// as the top-level code (for example invalid_reference,
// candidate_too_large or diff_too_large). Details are preserved
// verbatim so callers see every problem at once.
func fromValidationError(ve *work.ValidationError) *apiError {
	switch ve.Phase {
	case work.PhaseRequest:
		for _, d := range ve.Details {
			if d.Code == work.CodeRequestTooLarge {
				return &apiError{
					status:  http.StatusRequestEntityTooLarge,
					code:    work.CodeRequestTooLarge,
					message: "request body exceeds the size limit",
					details: ve.Details,
				}
			}
		}
		return &apiError{
			status:  http.StatusBadRequest,
			code:    work.CodeMalformedRequest,
			message: "request body is not well-formed JSON of the expected shape",
			details: ve.Details,
		}
	case work.PhaseOperation:
		return &apiError{
			status:  http.StatusBadRequest,
			code:    work.CodeInvalidInput,
			message: "request input is invalid",
			details: ve.Details,
		}
	case work.PhaseCandidate:
		code := work.CodeInvalidWork
		if len(ve.Details) > 0 && ve.Details[0].Code != "" {
			code = ve.Details[0].Code
		}
		return &apiError{
			status:  http.StatusUnprocessableEntity,
			code:    code,
			message: "the candidate is not valid",
			details: ve.Details,
		}
	default:
		return &apiError{
			status:  http.StatusBadRequest,
			code:    work.CodeInvalidInput,
			message: "request input is invalid",
			details: ve.Details,
		}
	}
}

// repositoryContext builds the typed error context from a
// RepositoryError's identity fields. Only set fields are included.
func repositoryContext(re *work.RepositoryError) map[string]any {
	ctx := make(map[string]any)
	if re.ProposalID != "" {
		ctx["proposalId"] = re.ProposalID
	}
	if re.ProposalStatus != "" {
		ctx["proposalStatus"] = re.ProposalStatus
	}
	if re.CurrentHeadRevision != "" {
		ctx["currentHeadRevisionId"] = re.CurrentHeadRevision
	}
	if len(ctx) == 0 {
		return nil
	}
	return ctx
}

// fromRepositoryError maps a work.RepositoryError to its D7 envelope
// (section 8 status table). The error message is used verbatim: the
// repository messages are fixed safe diagnostics that never include
// definition content or raw request bodies.
func fromRepositoryError(re *work.RepositoryError) *apiError {
	msg := re.Message
	if msg == "" {
		msg = "durable operation failed"
	}
	switch re.Code {
	case work.CodeWorkNotFound, work.CodeRevisionNotFound, work.CodeProposalNotFound:
		return &apiError{status: http.StatusNotFound, code: re.Code, message: msg}
	case work.CodeStaleRevision:
		return &apiError{status: http.StatusConflict, code: re.Code, message: msg, context: repositoryContext(re)}
	case work.CodeProposalTerminal:
		return &apiError{status: http.StatusConflict, code: re.Code, message: msg, context: repositoryContext(re)}
	case work.CodeIdempotencyConflict:
		return &apiError{status: http.StatusConflict, code: re.Code, message: msg}
	case work.CodeStorageFailed:
		return &apiError{status: http.StatusInternalServerError, code: re.Code, message: msg}
	case work.CodeInvalidInput:
		return &apiError{status: http.StatusBadRequest, code: re.Code, message: msg}
	default:
		// An unknown repository code is not part of the wire
		// contract: fail closed as a storage failure rather than
		// echoing an unrecognized code.
		return &apiError{status: http.StatusInternalServerError, code: work.CodeStorageFailed, message: "storage operation failed"}
	}
}

// fromPlayerError maps a player.RuntimeError to its D7 envelope. The
// status table (D7 section 8) names the wire codes; the player
// internal code invalid_action is not one of them, so a dangling
// action reference in authored content maps to invalid_reference —
// the authored reference does not exist — with the player's message
// kept verbatim.
func fromPlayerError(re *player.RuntimeError) *apiError {
	msg := re.Message
	if msg == "" {
		msg = "player operation failed"
	}
	switch re.Code {
	case player.CodeRevisionNotFound:
		return &apiError{status: http.StatusNotFound, code: re.Code, message: msg}
	case player.CodeSessionNotFound, player.CodeSessionExpired:
		return &apiError{status: http.StatusNotFound, code: re.Code, message: msg}
	case player.CodeSessionClosed:
		return &apiError{status: http.StatusConflict, code: re.Code, message: msg}
	case player.CodeCleanupFailed:
		return &apiError{status: http.StatusInternalServerError, code: re.Code, message: msg}
	case player.CodeOutcomeUnavailable:
		return &apiError{status: http.StatusInternalServerError, code: re.Code, message: msg}
	case player.CodeInvalidElement:
		return &apiError{status: http.StatusUnprocessableEntity, code: re.Code, message: msg}
	case player.CodeInvalidAction:
		return &apiError{status: http.StatusUnprocessableEntity, code: work.CodeInvalidReference, message: msg}
	case player.CodeActionNotAllowed:
		return &apiError{status: http.StatusUnprocessableEntity, code: re.Code, message: msg}
	case player.CodeStaleState:
		return &apiError{status: http.StatusConflict, code: re.Code, message: msg}
	case player.CodeIdempotencyConflict:
		return &apiError{status: http.StatusConflict, code: re.Code, message: msg}
	case player.CodeBusy:
		return &apiError{status: http.StatusConflict, code: re.Code, message: msg}
	case player.CodeExecutionFailed:
		return &apiError{status: http.StatusInternalServerError, code: re.Code, message: msg}
	case player.CodeModelFailed:
		return &apiError{status: http.StatusBadGateway, code: re.Code, message: msg}
	case player.CodeCapacityExceeded:
		return &apiError{status: http.StatusTooManyRequests, code: re.Code, message: msg}
	case player.CodeInvalidInput:
		return &apiError{status: http.StatusBadRequest, code: re.Code, message: msg}
	case player.CodeRequestTooLarge:
		return &apiError{status: http.StatusRequestEntityTooLarge, code: re.Code, message: msg}
	default:
		return &apiError{status: http.StatusInternalServerError, code: player.CodeExecutionFailed, message: "player operation failed"}
	}
}

// mapError maps any service error to its D7 envelope. Typed domain
// errors keep their code and context; anything unrecognized fails
// closed as execution_failed without echoing the raw error, so no
// internal detail leaks into a response.
func mapError(err error) *apiError {
	if err == nil {
		return nil
	}
	var ve *work.ValidationError
	if errors.As(err, &ve) {
		return fromValidationError(ve)
	}
	var re *work.RepositoryError
	if errors.As(err, &re) {
		return fromRepositoryError(re)
	}
	var pe *player.RuntimeError
	if errors.As(err, &pe) {
		return fromPlayerError(pe)
	}
	return &apiError{status: http.StatusInternalServerError, code: player.CodeExecutionFailed, message: "operation failed"}
}
