package work

import "fmt"

// Repository error codes. They mirror the D7 error envelope for
// durable work/proposal operations; T09 owns the HTTP mapping.
const (
	// CodeWorkNotFound covers a missing work.
	CodeWorkNotFound = "work_not_found"
	// CodeRevisionNotFound covers a missing revision within a work.
	CodeRevisionNotFound = "revision_not_found"
	// CodeProposalNotFound covers a missing proposal.
	CodeProposalNotFound = "proposal_not_found"
	// CodeStaleRevision covers a commit or apply against a head that
	// has moved on. No silent rebase is ever performed.
	CodeStaleRevision = "stale_revision"
	// CodeProposalTerminal covers an apply or reject against a
	// proposal that already reached a terminal status.
	CodeProposalTerminal = "proposal_terminal"
	// CodeIdempotencyConflict covers a reused request ID whose
	// fingerprint differs from the originally committed request.
	CodeIdempotencyConflict = "idempotency_conflict"
	// CodeStorageFailed covers durable write/read failures that are
	// neither a validation problem nor a semantic conflict, including
	// SQLite lock contention and constraint violations.
	CodeStorageFailed = "storage_failed"
)

// RepositoryError is a typed durable-operation error. Code selects the
// D7 envelope; the optional identity fields give T09 the exact context
// for the error envelope (for example the current head on a stale
// revision). Messages never include definition content or raw request
// bodies.
type RepositoryError struct {
	Code                string `json:"code"`
	Message             string `json:"message"`
	WorkID              string `json:"workId,omitempty"`
	RevisionID          string `json:"revisionId,omitempty"`
	ProposalID          string `json:"proposalId,omitempty"`
	ProposalStatus      string `json:"proposalStatus,omitempty"`
	CurrentHeadRevision string `json:"currentHeadRevisionId,omitempty"`
}

// Error implements error.
func (e *RepositoryError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Message)
	}
	return e.Code
}

// NewRepositoryError builds a RepositoryError with a fixed message.
// Storage implementations use it for semantic failures; the message
// must stay short and must not include definition content or raw
// request bodies.
func NewRepositoryError(code, message string) *RepositoryError {
	return &RepositoryError{Code: code, Message: message}
}
