package work

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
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
// initial definition. RequestID may be empty, meaning no idempotency
// record; when present, RequestHash must be the Fingerprint of the
// normalized create input.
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
// (source_session_id, source_run_id).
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
type Repository interface {
	// CreateWork inserts a work and its first revision in one
	// transaction. No incomplete work is visible.
	CreateWork(ctx context.Context, in CreateWorkRequest) (*Work, *Revision, error)
	// Work reads one work by ID.
	Work(ctx context.Context, workID string) (*Work, error)
	// ListWorks lists works in creation order.
	ListWorks(ctx context.Context, limit int, cursor string) ([]Work, string, error)
	// Revision reads one exact immutable snapshot.
	Revision(ctx context.Context, workID, revisionID string) (*Revision, error)
	// ListRevisions lists a work's revisions in creation order.
	ListRevisions(ctx context.Context, workID string, limit int, cursor string) ([]Revision, string, error)
	// CommitRevision inserts a revision and compare-and-sets the work
	// head in one transaction.
	CommitRevision(ctx context.Context, in CommitRevisionRequest) (*Revision, error)
	// SaveProposal persists a validated proposal as pending.
	SaveProposal(ctx context.Context, in SaveProposalRequest) (*Proposal, error)
	// Proposal reads one proposal by ID.
	Proposal(ctx context.Context, proposalID string) (*Proposal, error)
	// ListProposals lists a work's proposals in creation order.
	// status filters by lifecycle status; empty means all.
	ListProposals(ctx context.Context, workID string, status ProposalStatus, limit int, cursor string) ([]Proposal, string, error)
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
// data: object keys sorted, whitespace removed, numbers normalized.
// Two requests fingerprint identically exactly when their validated
// normalized content is the same, so whitespace or JSON key order
// never causes a false conflict or a missed replay.
func Fingerprint(data []byte) (string, error) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&v); err != nil {
		return "", fmt.Errorf("fingerprint: %w", err)
	}
	if dec.More() {
		return "", fmt.Errorf("fingerprint: trailing data after JSON value")
	}
	canonical, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("fingerprint: %w", err)
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}
