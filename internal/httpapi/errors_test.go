package httpapi

import (
	"errors"
	"net/http"
	"testing"

	"github.com/rynvaro/loreframe/internal/player"
	"github.com/rynvaro/loreframe/internal/work"
)

// Error mapping is the shared transport contract T10 will build on:
// domain errors map to their D7 status and code in the call context,
// never to a generic 500, and unknown errors fail closed to 500.

// TestMapValidationError covers the D7 section 8 phase rule.
func TestMapValidationError(t *testing.T) {
	cases := []struct {
		name       string
		err        *work.ValidationError
		wantStatus int
		wantCode   string
	}{
		{
			name:       "request phase too large is 413",
			err:        &work.ValidationError{Phase: work.PhaseRequest, Details: []work.FieldError{{Code: work.CodeRequestTooLarge, Message: "too large"}}},
			wantStatus: http.StatusRequestEntityTooLarge,
			wantCode:   work.CodeRequestTooLarge,
		},
		{
			name:       "request phase malformed is 400 malformed_request",
			err:        &work.ValidationError{Phase: work.PhaseRequest, Details: []work.FieldError{{Code: work.CodeInvalidInput, Message: "bad"}}},
			wantStatus: http.StatusBadRequest,
			wantCode:   work.CodeMalformedRequest,
		},
		{
			name:       "operation phase is 400 invalid_input",
			err:        &work.ValidationError{Phase: work.PhaseOperation, Details: []work.FieldError{{Path: "operations[0]", Code: work.CodeInvalidInput, Message: "bad op"}}},
			wantStatus: http.StatusBadRequest,
			wantCode:   work.CodeInvalidInput,
		},
		{
			name:       "candidate phase first detail wins",
			err:        &work.ValidationError{Phase: work.PhaseCandidate, Details: []work.FieldError{{Path: "pages.shop.elements[0]", Code: work.CodeInvalidReference, Message: "dangling"}}},
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   work.CodeInvalidReference,
		},
		{
			name:       "candidate phase without details is 422 invalid_work",
			err:        &work.ValidationError{Phase: work.PhaseCandidate},
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   work.CodeInvalidWork,
		},
		{
			name:       "unknown phase fails closed to 400 invalid_input",
			err:        &work.ValidationError{Phase: "nope"},
			wantStatus: http.StatusBadRequest,
			wantCode:   work.CodeInvalidInput,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := mapError(tc.err)
			if got.status != tc.wantStatus || got.code != tc.wantCode {
				t.Errorf("mapError = %d/%s, want %d/%s", got.status, got.code, tc.wantStatus, tc.wantCode)
			}
		})
	}
}

// TestMapRepositoryError covers the D7 section 8 repository codes.
func TestMapRepositoryError(t *testing.T) {
	cases := []struct {
		name       string
		code       string
		wantStatus int
	}{
		{"work_not_found", work.CodeWorkNotFound, http.StatusNotFound},
		{"revision_not_found", work.CodeRevisionNotFound, http.StatusNotFound},
		{"proposal_not_found", work.CodeProposalNotFound, http.StatusNotFound},
		{"stale_revision", work.CodeStaleRevision, http.StatusConflict},
		{"proposal_terminal", work.CodeProposalTerminal, http.StatusConflict},
		{"idempotency_conflict", work.CodeIdempotencyConflict, http.StatusConflict},
		{"storage_failed", work.CodeStorageFailed, http.StatusInternalServerError},
		{"invalid_input", work.CodeInvalidInput, http.StatusBadRequest},
		{"unknown code fails closed", "not_a_code", http.StatusInternalServerError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := mapError(work.NewRepositoryError(tc.code, "test"))
			if got.status != tc.wantStatus {
				t.Errorf("mapError(%s) = %d, want %d", tc.code, got.status, tc.wantStatus)
			}
			wantCode := tc.code
			if tc.code == "not_a_code" {
				wantCode = work.CodeStorageFailed
			}
			if got.code != wantCode {
				t.Errorf("mapError(%s) code = %s, want %s", tc.code, got.code, wantCode)
			}
		})
	}
}

// TestMapRepositoryErrorContext checks the identity context a
// conflict carries, which callers need to decide their next step.
func TestMapRepositoryErrorContext(t *testing.T) {
	err := &work.RepositoryError{
		Code:                work.CodeStaleRevision,
		Message:             "stale",
		WorkID:              "w1",
		RevisionID:          "r2",
		ProposalID:          "p1",
		ProposalStatus:      string(work.ProposalConflicted),
		CurrentHeadRevision: "r3",
	}
	got := mapError(err)
	if got.context["proposalId"] != "p1" || got.context["proposalStatus"] != "conflicted" ||
		got.context["currentHeadRevisionId"] != "r3" {
		t.Errorf("context = %v, want proposalId/status/currentHeadRevisionId", got.context)
	}
}

// TestMapPlayerError covers the D7 section 8 player codes, including
// the two T09 judgment calls: invalid_action maps to 422
// invalid_reference (a dangling action reference in authored
// content), and unknown codes fail closed to 500 execution_failed.
func TestMapPlayerError(t *testing.T) {
	cases := []struct {
		code       string
		wantStatus int
		wantCode   string
	}{
		{player.CodeSessionNotFound, http.StatusNotFound, player.CodeSessionNotFound},
		{player.CodeRevisionNotFound, http.StatusNotFound, player.CodeRevisionNotFound},
		{player.CodeSessionClosed, http.StatusConflict, player.CodeSessionClosed},
		{player.CodeStaleState, http.StatusConflict, player.CodeStaleState},
		{player.CodeBusy, http.StatusConflict, player.CodeBusy},
		{player.CodeIdempotencyConflict, http.StatusConflict, player.CodeIdempotencyConflict},
		{player.CodeInvalidElement, http.StatusUnprocessableEntity, player.CodeInvalidElement},
		{player.CodeActionNotAllowed, http.StatusUnprocessableEntity, player.CodeActionNotAllowed},
		{player.CodeExecutionFailed, http.StatusInternalServerError, player.CodeExecutionFailed},
		{player.CodeOutcomeUnavailable, http.StatusInternalServerError, player.CodeOutcomeUnavailable},
		{player.CodeCleanupFailed, http.StatusInternalServerError, player.CodeCleanupFailed},
		{player.CodeModelFailed, http.StatusBadGateway, player.CodeModelFailed},
		{player.CodeCapacityExceeded, http.StatusTooManyRequests, player.CodeCapacityExceeded},
		{player.CodeInvalidInput, http.StatusBadRequest, player.CodeInvalidInput},
		{player.CodeRequestTooLarge, http.StatusRequestEntityTooLarge, player.CodeRequestTooLarge},
		{player.CodeInvalidAction, http.StatusUnprocessableEntity, work.CodeInvalidReference},
		{"not_a_player_code", http.StatusInternalServerError, player.CodeExecutionFailed},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			got := mapError(&player.RuntimeError{Code: tc.code, Message: "test"})
			if got.status != tc.wantStatus || got.code != tc.wantCode {
				t.Errorf("mapError(%s) = %d/%s, want %d/%s", tc.code, got.status, got.code, tc.wantStatus, tc.wantCode)
			}
		})
	}
}

// TestMapErrorFallbacks checks the nil and untyped error paths.
func TestMapErrorFallbacks(t *testing.T) {
	if got := mapError(nil); got != nil {
		t.Errorf("mapError(nil) = %v, want nil", got)
	}
	got := mapError(errors.New("boom"))
	if got.status != http.StatusInternalServerError || got.code != player.CodeExecutionFailed {
		t.Errorf("mapError(untyped) = %d/%s, want 500/execution_failed", got.status, got.code)
	}
}
