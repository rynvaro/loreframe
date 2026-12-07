package work

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// ChangeSource records why a revision was created (D7 section 2).
type ChangeSource string

// Revision change sources.
const (
	ChangeSourceCreate  ChangeSource = "create"
	ChangeSourceManual  ChangeSource = "manual"
	ChangeSourceAI      ChangeSource = "ai"
	ChangeSourceRestore ChangeSource = "restore"
)

// ProposalStatus is the durable lifecycle of a change proposal
// (D5 section 6). All three outcomes are terminal.
type ProposalStatus string

// Proposal statuses.
const (
	ProposalPending    ProposalStatus = "pending"
	ProposalApplied    ProposalStatus = "applied"
	ProposalRejected   ProposalStatus = "rejected"
	ProposalConflicted ProposalStatus = "conflicted"
)

// MaxRequestIDLength bounds opaque request IDs. Request IDs are
// host-opaque strings; an overlong ID is rejected as invalid input.
const MaxRequestIDLength = 128

// MaxCreatorInputBytes bounds one normalized creator message text.
// It matches the 16 KiB agent input bound in D7 section 9.
const MaxCreatorInputBytes = 16 * 1024

// MaxValidationBytes bounds a stored proposal validation report. D7
// section 9 sets no explicit diagnostics bound; 64 KiB is generous
// for a valid report with details.
const MaxValidationBytes = 64 * 1024

// MaxListPageBytes bounds the JSON body bytes materialized in one
// list page of revisions or proposals. A page stops before the row
// that would exceed the budget and returns the cursor at the last
// returned row; a single row is always returned even if it alone
// exceeds the budget, since write-time bounds cap individual rows.
// T09 must also enforce HTTP response bounds.
const MaxListPageBytes = 1 << 20

// DefaultListLimit is the page size when a list caller passes no
// usable limit. MaxListLimit is the largest page a caller may ask for.
const (
	DefaultListLimit = 20
	MaxListLimit     = 100
)

// Work is the identity plus head pointer of one authored work. The
// displayed title comes from the selected definition, not a second
// editable authority.
type Work struct {
	ID             string
	HeadRevisionID string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Revision is one immutable snapshot of a work definition. Definition
// is the decoded snapshot; ParentRevisionID is empty only for the
// initial revision. RequestID and RequestHash are empty when the
// revision carries no request metadata (an AI-applied revision, whose
// proposal is the retry authority).
type Revision struct {
	ID               string
	WorkID           string
	ParentRevisionID string
	Definition       *WorkDefinition
	Source           ChangeSource
	RequestID        string
	RequestHash      string
	CreatedAt        time.Time
}

// ValidationReport is the stored validation outcome of a proposal
// candidate. Only valid candidates are persisted, so Valid is always
// true in storage; the shape is kept so review tooling can show the
// exact report that was stored.
type ValidationReport struct {
	Valid   bool         `json:"valid"`
	Details []FieldError `json:"details,omitempty"`
}

// Proposal is one durable validated AI candidate with its lifecycle
// status. Candidate, Operations, Diff and Validation are the exact
// staged content; they are never regenerated at approval time.
// AppliedRevisionID is set only when Status is applied; ResolvedAt is
// set only for terminal statuses.
type Proposal struct {
	ID                string
	WorkID            string
	BaseRevisionID    string
	Candidate         *WorkDefinition
	Operations        []Operation
	Diff              *Diff
	Validation        *ValidationReport
	Status            ProposalStatus
	AppliedRevisionID string
	SourceSessionID   string
	SourceRunID       string
	RequestID         string
	RequestHash       string
	CreatedAt         time.Time
	ResolvedAt        time.Time
}

// IsTerminal reports whether the proposal reached an outcome that no
// further apply or reject may change.
func (p *Proposal) IsTerminal() bool {
	return p.Status == ProposalApplied || p.Status == ProposalRejected || p.Status == ProposalConflicted
}

// CreateWorkRequest is the repository input for atomically creating a
// work and its first revision. Definition is the already validated
// initial definition. RequestID is required at the service boundary;
// the low-level repository still permits an empty ID with no
// idempotency record, but service callers must always carry identity.
// When present, RequestHash must be the Fingerprint of the normalized
// create input.
type CreateWorkRequest struct {
	Definition  *WorkDefinition
	RequestID   string
	RequestHash string
}

// CommitRevisionRequest is the repository input for atomically
// inserting a revision and compare-and-setting the work head.
// BaseRevisionID is the expected head; a moved head rejects the commit
// as stale_revision. Source is manual or restore (AI revisions are
// created only by ApplyProposal).
type CommitRevisionRequest struct {
	WorkID         string
	BaseRevisionID string
	Definition     *WorkDefinition
	Source         ChangeSource
	RequestID      string
	RequestHash    string
}

// SaveProposalRequest is the repository input for persisting a
// validated proposal. Candidate, Operations, Diff and Validation are
// the exact staged content. RequestID is required: proposals are
// keyed by (source_session_id, request_id) and
// (source_session_id, source_run_id). RequestHash is the fingerprint
// of the admitted creator request (kind, work, base revision,
// normalized input and selection), not of the model-generated
// operations.
type SaveProposalRequest struct {
	WorkID          string
	BaseRevisionID  string
	Candidate       *WorkDefinition
	Operations      []Operation
	Diff            *Diff
	Validation      *ValidationReport
	SourceSessionID string
	SourceRunID     string
	RequestID       string
	RequestHash     string
}

// Repository is the narrow durable port for works, revisions and
// proposals (D7 section 3). Every method is one atomic use case; there
// are no independently callable insert/update pieces. Methods that
// commit check a successful retry before mutable preconditions:
// an identical request returns the original committed identity, a
// differing payload in the same scope returns idempotency_conflict.
// List methods return a next-page cursor (empty when there is no
// further page); callers pass the cursor from a previous call.
// Revision and proposal lists also stop a page at MaxListPageBytes
// of JSON body bytes.
type Repository interface {
	// CreateWork inserts a work and its first revision in one
	// transaction. No incomplete work is visible.
	CreateWork(ctx context.Context, in CreateWorkRequest) (*Work, *Revision, error)
	// FindCreateReplay returns the original work and revision for a
	// repeated global creation request, or nil when no prior create
	// used the request ID. A differing fingerprint returns
	// idempotency_conflict. It is the service-level replay pre-check;
	// the in-transaction check still guards concurrent requests.
	FindCreateReplay(ctx context.Context, requestID, requestHash string) (*Work, *Revision, error)
	// Work reads one work by ID.
	Work(ctx context.Context, workID string) (*Work, error)
	// ListWorks lists works in creation order.
	ListWorks(ctx context.Context, limit int, cursor string) ([]Work, string, error)
	// Revision reads one exact immutable snapshot.
	Revision(ctx context.Context, workID, revisionID string) (*Revision, error)
	// RevisionByID reads one exact immutable snapshot by its global
	// revision ID, without scoping to a work. Revision IDs are
	// globally unique, so the result is unambiguous. It exists for
	// callers that hold only a revision ID (a creator message
	// naming a base revision for a session that no longer exists)
	// and need the owning work to verify a durable replay.
	RevisionByID(ctx context.Context, revisionID string) (*Revision, error)
	// ListRevisions lists a work's revisions in creation order.
	ListRevisions(ctx context.Context, workID string, limit int, cursor string) ([]Revision, string, error)
	// CommitRevision inserts a revision and compare-and-sets the work
	// head in one transaction.
	CommitRevision(ctx context.Context, in CommitRevisionRequest) (*Revision, error)
	// FindCommitReplay returns the original revision for a repeated
	// manual save or restore in one work, or nil when no prior
	// commit used the request ID. A differing fingerprint returns
	// idempotency_conflict. It is the service-level replay pre-check;
	// the in-transaction check still guards concurrent requests.
	FindCommitReplay(ctx context.Context, workID, requestID, requestHash string) (*Revision, error)
	// SaveProposal persists a validated proposal as pending.
	SaveProposal(ctx context.Context, in SaveProposalRequest) (*Proposal, error)
	// Proposal reads one proposal by ID.
	Proposal(ctx context.Context, proposalID string) (*Proposal, error)
	// ProposalByRequest looks up a proposal by its original creator
	// session and request ID, verifying the stored fingerprint.
	// Absent returns proposal_not_found; a differing fingerprint
	// returns idempotency_conflict. T08 uses it for creator retries
	// after response loss or restart, before rejecting a missing
	// session.
	ProposalByRequest(ctx context.Context, sourceSessionID, requestID, requestHash string) (*Proposal, error)
	// ProposalByOrigin is the authoritative replay lookup for a
	// proposal save: it resolves both the request scope and the run
	// scope in the creator session and returns the stored proposal
	// only when both keys agree on the same proposal with a
	// matching fingerprint. Absent returns proposal_not_found; any
	// partial match conflicts — the same request ID with a different
	// run, or a new request ID with an already used run, is never a
	// replay, because the returned proposal would carry the old
	// request ID and a later lookup of the new request after restart
	// would fail. The service pre-check uses it; Store.SaveProposal
	// repeats the same decision inside its transaction as the race
	// guard.
	ProposalByOrigin(ctx context.Context, sourceSessionID, requestID, sourceRunID, requestHash string) (*Proposal, error)
	// ListProposals lists a work's proposals in creation order.
	// status filters by lifecycle status; empty means all.
	ListProposals(ctx context.Context, workID string, status ProposalStatus, limit int, cursor string, newestFirst ...bool) ([]Proposal, string, error)
	// ApplyProposal applies a pending proposal: it revalidates the
	// immutable candidate, inserts a revision, compare-and-sets the
	// head and marks the proposal applied in one transaction. A stale
	// head commits only pending -> conflicted with no new revision.
	// Replaying an applied proposal returns its existing revision.
	ApplyProposal(ctx context.Context, proposalID string) (*Proposal, *Revision, error)
	// RejectProposal marks a pending proposal rejected. Repeated
	// rejection is idempotent; other terminal statuses conflict.
	RejectProposal(ctx context.Context, proposalID string) (*Proposal, error)
}

// Fingerprint returns the SHA-256 hex digest of the canonical form of
// data: object keys sorted, whitespace removed, numbers exact.
// Two requests fingerprint identically exactly when their validated
// normalized content is the same, so whitespace or JSON key order
// never causes a false conflict or a missed replay. Duplicate object
// keys are rejected, exactly one JSON value must be present, and
// numbers keep their literal form (decoded with UseNumber) so
// 9007199254740993 never collides with 9007199254740992.
//
// Numeric literal identity is intentional, not an oversight: 1e2 and
// 100 are different request identities, because the fingerprint is
// computed over the exact JSON literal form — a variable default, for
// example, is stored as a raw JSON literal. Identical retries send
// identical bytes and therefore replay; a client that re-serializes
// a number to a different literal form gets idempotency_conflict
// instead of a replay. There is no numeric canonicalization beyond
// UseNumber exactness, and D7's "normalized request data" means the
// validated typed request with its literal numbers preserved.
func Fingerprint(data []byte) (string, error) {
	if err := CheckDuplicateKeys(data); err != nil {
		return "", fmt.Errorf("fingerprint: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return "", fmt.Errorf("fingerprint: %w", err)
	}
	// A second Decode must reach EOF: Decoder.More() accepts a
	// trailing closing delimiter, so it cannot prove the input held
	// exactly one JSON value.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return "", fmt.Errorf("fingerprint: trailing data after JSON value")
		}
		return "", fmt.Errorf("fingerprint: %w", err)
	}
	canonical, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("fingerprint: %w", err)
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}
