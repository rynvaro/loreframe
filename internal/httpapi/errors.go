package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/rynvaro/loreframe/internal/agent"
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
	// CodeForbidden covers a request whose Host is not allowed, or
	// a browser write whose Origin is not allowed (D7 section 10
	// same-origin protection).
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
// as the top-level code only when it is an allowlisted candidate
// code (D7 section 8), otherwise invalid_work. Details are
// preserved (sanitized and bounded) so callers see every problem at
// once.
func fromValidationError(ve *work.ValidationError) *apiError {
	details := sanitizeDetails(ve.Details)
	switch ve.Phase {
	case work.PhaseRequest:
		for _, d := range details {
			if d.Code == work.CodeRequestTooLarge {
				return &apiError{
					status:  http.StatusRequestEntityTooLarge,
					code:    work.CodeRequestTooLarge,
					message: "request body exceeds the size limit",
					details: details,
				}
			}
		}
		return &apiError{
			status:  http.StatusBadRequest,
			code:    work.CodeMalformedRequest,
			message: "request body is not well-formed JSON of the expected shape",
			details: details,
		}
	case work.PhaseOperation:
		return &apiError{
			status:  http.StatusBadRequest,
			code:    work.CodeInvalidInput,
			message: "request input is invalid",
			details: details,
		}
	case work.PhaseCandidate:
		code := work.CodeInvalidWork
		if len(details) > 0 && candidateTopCodes[details[0].Code] {
			code = details[0].Code
		}
		return &apiError{
			status:  http.StatusUnprocessableEntity,
			code:    code,
			message: "the candidate is not valid",
			details: details,
		}
	default:
		return &apiError{
			status:  http.StatusBadRequest,
			code:    work.CodeInvalidInput,
			message: "request input is invalid",
			details: details,
		}
	}
}

// candidateTopCodes is the D7 section 8 allowlist of 422 envelope
// codes a candidate-phase ValidationError may carry as its top code.
// A first detail with any other code (for example invalid_input,
// which refines one detail but does not describe the candidate
// rejection) falls back to invalid_work. action_not_allowed has no
// work-package constant; it is named here by its D7 wire code.
var candidateTopCodes = map[string]bool{
	work.CodeInvalidWork:        true,
	work.CodeInvalidReference:   true,
	work.CodeInvalidElement:     true,
	player.CodeActionNotAllowed: true,
	work.CodeCandidateTooLarge:  true,
	work.CodeDiffTooLarge:       true,
}

// maxDetailPathBytes and maxDetailMessageBytes bound one rendered
// field detail. Validation details are fixed safe diagnostics, but
// request-derived checks echo attacker-controlled input: duplicate
// keys and decoder errors. Those messages are replaced with fixed
// text below, and the caps keep any other detail from growing the
// envelope without bound.
const (
	maxDetailPathBytes    = 128
	maxDetailMessageBytes = 256
)

// sanitizeDetails bounds and cleans the field details of a
// ValidationError before they enter an error envelope. A
// duplicate-key detail never echoes the offending key, and a
// malformed-JSON detail never echoes decoder errors: both carry
// fixed text, with the (capped) path locating the problem. All other
// details keep their message, capped in length at a UTF-8 boundary.
func sanitizeDetails(details []work.FieldError) []work.FieldError {
	if len(details) == 0 {
		return details
	}
	out := make([]work.FieldError, len(details))
	for i, d := range details {
		switch d.Code {
		case work.CodeDuplicateKey:
			d.Message = "duplicate JSON object key"
		case work.CodeMalformedRequest:
			if strings.HasPrefix(d.Message, "malformed JSON: ") {
				d.Message = "request body is not well-formed JSON"
			}
		}
		d.Path = capUTF8(d.Path, maxDetailPathBytes)
		d.Message = capUTF8(d.Message, maxDetailMessageBytes)
		out[i] = d
	}
	return out
}

// capUTF8 truncates s to at most max bytes, backing off to a UTF-8
// boundary so the result stays valid.
func capUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.ValidString(s[:max]) {
		max--
	}
	return s[:max]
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
// kept verbatim. The T07/T08 context codes map here too:
// context_too_large is 422 and model_timeout is 504, while
// context_build_failed maps to 500 execution_failed with a fixed
// safe diagnostic (a build diagnostic may carry host-side internals).
// A storage failure keeps its code (storage_failed, 500), and a
// Run identity, when known, is carried in the error context as
// runRef (D7 section 8): a committed over-budget reply, or a
// reconciled failure, is retrievable by that exact reference.
func fromPlayerError(re *player.RuntimeError) *apiError {
	msg := re.Message
	if msg == "" {
		msg = "player operation failed"
	}
	var status int
	code := re.Code
	switch re.Code {
	case player.CodeRevisionNotFound:
		status = http.StatusNotFound
	case player.CodeSessionNotFound, player.CodeSessionExpired:
		status = http.StatusNotFound
	case player.CodeSessionClosed:
		status = http.StatusConflict
	case player.CodeCleanupFailed:
		status = http.StatusInternalServerError
	case player.CodeOutcomeUnavailable:
		status = http.StatusInternalServerError
	case player.CodeInvalidElement:
		status = http.StatusUnprocessableEntity
	case player.CodeInvalidAction:
		status = http.StatusUnprocessableEntity
		code = work.CodeInvalidReference
	case player.CodeActionNotAllowed:
		status = http.StatusUnprocessableEntity
	case player.CodeStaleState:
		status = http.StatusConflict
	case player.CodeIdempotencyConflict:
		status = http.StatusConflict
	case player.CodeBusy:
		status = http.StatusConflict
	case player.CodeExecutionFailed:
		status = http.StatusInternalServerError
	case player.CodeModelFailed:
		status = http.StatusBadGateway
	case player.CodeCapacityExceeded:
		status = http.StatusTooManyRequests
	case player.CodeInvalidInput:
		status = http.StatusBadRequest
	case player.CodeRequestTooLarge:
		status = http.StatusRequestEntityTooLarge
	case player.CodeContextTooLarge:
		status = http.StatusUnprocessableEntity
	case player.CodeModelTimeout:
		status = http.StatusGatewayTimeout
	case player.CodeContextBuildFailed:
		status = http.StatusInternalServerError
		code = player.CodeExecutionFailed
		msg = "context could not be built"
	case work.CodeStorageFailed:
		status = http.StatusInternalServerError
	default:
		status = http.StatusInternalServerError
		code = player.CodeExecutionFailed
		msg = "player operation failed"
	}
	e := &apiError{status: status, code: code, message: msg}
	if re.RunID != "" {
		e.withContext("runRef", map[string]any{"sessionId": re.SessionID, "runId": re.RunID})
	}
	return e
}

// isCreatorCode reports whether err is an agent.CreatorError with
// the given code.
func isCreatorCode(err error, code string) bool {
	var ce *agent.CreatorError
	return errors.As(err, &ce) && ce.Code == code
}

// fromCreatorError maps an agent.CreatorError to its D7 envelope.
// The D7 wire codes are: session_not_found, work_not_found and
// revision_not_found are 404; session_closed, busy, stale_revision
// and idempotency_conflict are 409; context_too_large is 422;
// capacity_exceeded is 429; model_timeout is 504; model_failed is
// 502; outcome_unavailable, storage_failed, execution_failed and
// cleanup_failed are 500; invalid_input is 400. The internal
// session_busy code (the Axiom store's busy outcome, D6 section
// 73) is not a D7 wire code: it maps to busy here, the same
// pattern fromPlayerError uses when it maps CodeInvalidAction to
// work.CodeInvalidReference. context_build_failed maps to 500
// execution_failed with a fixed safe diagnostic (a build
// diagnostic may carry host-side internals). A Run identity, when
// known, is carried in the error context as runRef/runStatus (D7
// section 8). An unknown code fails closed as execution_failed
// without echoing it.
func fromCreatorError(ce *agent.CreatorError) *apiError {
	msg := ce.Message
	if msg == "" {
		msg = "creator operation failed"
	}
	var status int
	code := ce.Code
	switch ce.Code {
	case "session_not_found", work.CodeWorkNotFound, work.CodeRevisionNotFound:
		status = http.StatusNotFound
	case "session_closed", "stale_revision", "idempotency_conflict":
		status = http.StatusConflict
	case "session_busy":
		status = http.StatusConflict
		code = player.CodeBusy
	case "context_too_large":
		status = http.StatusUnprocessableEntity
	case "context_build_failed":
		status = http.StatusInternalServerError
		code = player.CodeExecutionFailed
		msg = "context could not be built"
	case "capacity_exceeded":
		status = http.StatusTooManyRequests
	case "model_timeout":
		status = http.StatusGatewayTimeout
	case "model_failed":
		status = http.StatusBadGateway
	case "outcome_unavailable", "storage_failed", "execution_failed", "cleanup_failed":
		status = http.StatusInternalServerError
	case "invalid_input":
		status = http.StatusBadRequest
	default:
		return &apiError{status: http.StatusInternalServerError, code: player.CodeExecutionFailed, message: "creator operation failed"}
	}
	e := &apiError{status: status, code: code, message: msg}
	if ce.RunRef.RunID != "" {
		e.withContext("runRef", map[string]any{"sessionId": ce.RunRef.SessionID, "runId": ce.RunRef.RunID})
		if ce.RunStatus != "" {
			e.withContext("runStatus", string(ce.RunStatus))
		}
	}
	return e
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
	var ce *agent.CreatorError
	if errors.As(err, &ce) {
		return fromCreatorError(ce)
	}
	return &apiError{status: http.StatusInternalServerError, code: player.CodeExecutionFailed, message: "operation failed"}
}
