package work

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// WorkService is the application service for works, manual saves,
// restoration and proposals (D5 sections 3, 5, 6 and 9). It owns
// domain computation and candidate validation, which happen before the
// short repository transaction; the repository rechecks the exact
// validated candidate and all mutable preconditions inside the
// transaction. The service never calls a model and never runs SQL.
//
// A non-nil catalog is required: durable work acceptance always
// validates against the real approved catalog.
type WorkService struct {
	repo    Repository
	catalog Catalog
}

// NewWorkService builds a WorkService over repo with catalog. It fails
// fast on a nil repository or a nil catalog.
func NewWorkService(repo Repository, catalog Catalog) (*WorkService, error) {
	if repo == nil {
		return nil, errors.New("work service: repository is required")
	}
	if catalog == nil {
		return nil, errors.New("work service: catalog is required")
	}
	return &WorkService{repo: repo, catalog: catalog}, nil
}

// CreateWorkInput is the validated author input for creating a work
// (D7 section 7). RequestID may be empty, meaning no idempotency
// record; AvatarCatalogID is optional.
type CreateWorkInput struct {
	RequestID        string
	Title            string
	CharacterName    string
	CharacterPersona string
	AvatarCatalogID  string
	OpeningText      string
}

// SaveManualInput is the author input for a manual save: the exact
// base revision, the operation batch and the request ID.
type SaveManualInput struct {
	WorkID         string
	BaseRevisionID string
	Operations     []Operation
	RequestID      string
}

// RestoreInput is the author input for restoring a historical
// snapshot as a new head: the exact current head as base and the
// snapshot to restore.
type RestoreInput struct {
	WorkID           string
	BaseRevisionID   string
	SourceRevisionID string
	RequestID        string
}

// SaveProposalInput is the creator input for persisting a staged
// candidate: the exact base revision, the operation batch that
// produced Candidate, the candidate itself and the durable origin.
// The candidate must be the result of applying Operations to the
// base; a mismatch is rejected.
type SaveProposalInput struct {
	WorkID          string
	BaseRevisionID  string
	Operations      []Operation
	Candidate       *WorkDefinition
	SourceSessionID string
	SourceRunID     string
	RequestID       string
}

// validateRequestID rejects an overlong request ID. An empty ID is
// allowed where the repository permits it (no idempotency record).
func validateRequestID(requestID string) error {
	if len(requestID) > MaxRequestIDLength {
		return NewRepositoryError(CodeInvalidInput,
			fmt.Sprintf("request ID is %d bytes, over the %d byte limit", len(requestID), MaxRequestIDLength))
	}
	return nil
}

// fingerprintJSON marshals v and returns the Fingerprint of the
// canonical form.
func fingerprintJSON(v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("fingerprint input cannot be serialized: %w", err)
	}
	return Fingerprint(data)
}

// CreateWork builds a valid chat-only work from the author input and
// atomically creates it with its first revision (D5 section 3). The
// result is playable immediately: one character, one chat page bound
// to that character, entryPageId set, and empty actions, variables,
// worldbook and assets.
func (s *WorkService) CreateWork(ctx context.Context, in CreateWorkInput) (*Work, *Revision, error) {
	if err := validateRequestID(in.RequestID); err != nil {
		return nil, nil, err
	}
	if in.Title == "" {
		return nil, nil, NewRepositoryError(CodeInvalidInput, "title is required")
	}
	if in.CharacterName == "" {
		return nil, nil, NewRepositoryError(CodeInvalidInput, "character name is required")
	}
	if in.CharacterPersona == "" {
		return nil, nil, NewRepositoryError(CodeInvalidInput, "character persona is required")
	}
	if in.OpeningText == "" {
		return nil, nil, NewRepositoryError(CodeInvalidInput, "opening text is required")
	}
	// AvatarAssetID is a work-local asset key, not a catalog ID: an
	// approved avatar adds an Assets entry that the character points
	// to. Validation resolves the entry against the catalog.
	assets := map[string]AssetRef{}
	avatarKey := ""
	if in.AvatarCatalogID != "" {
		avatarKey = "avatar"
		assets["avatar"] = AssetRef{Kind: "image", CatalogID: in.AvatarCatalogID}
	}
	def := &WorkDefinition{
		SchemaVersion: CurrentSchemaVersion,
		Title:         in.Title,
		Characters: map[string]Character{
			"character_1": {Name: in.CharacterName, Persona: in.CharacterPersona, AvatarAssetID: avatarKey},
		},
		Opening:     Opening{CharacterID: "character_1", Text: in.OpeningText},
		EntryPageID: "chat",
		Variables:   map[string]Variable{},
		Pages: map[string]Page{
			"chat": {
				Title:    "Messages",
				Layout:   Layout{Kind: LayoutChat, CharacterID: "character_1"},
				Elements: []Element{},
			},
		},
		Actions:   map[string]Action{},
		Worldbook: map[string]WorldbookEntry{},
		Assets:    assets,
	}
	if err := Validate(def, s.catalog); err != nil {
		return nil, nil, err
	}
	hash := ""
	if in.RequestID != "" {
		h, err := fingerprintJSON(struct {
			Kind             string `json:"kind"`
			Title            string `json:"title"`
			CharacterName    string `json:"characterName"`
			CharacterPersona string `json:"characterPersona"`
			AvatarCatalogID  string `json:"avatarCatalogId,omitempty"`
			OpeningText      string `json:"openingText"`
		}{"create", in.Title, in.CharacterName, in.CharacterPersona, in.AvatarCatalogID, in.OpeningText})
		if err != nil {
			return nil, nil, NewRepositoryError(CodeStorageFailed, "create request cannot be fingerprinted")
		}
		hash = h
	}
	return s.repo.CreateWork(ctx, CreateWorkRequest{Definition: def, RequestID: in.RequestID, RequestHash: hash})
}

// SaveManual stages and validates the operation batch from the exact
// base, computes the server-side diff and atomically commits a new
// revision (D5 section 5). A stale base is rejected without a silent
// rebase; the saved head and the local buffer are preserved.
func (s *WorkService) SaveManual(ctx context.Context, in SaveManualInput) (*Revision, error) {
	if err := validateRequestID(in.RequestID); err != nil {
		return nil, err
	}
	base, err := s.repo.Revision(ctx, in.WorkID, in.BaseRevisionID)
	if err != nil {
		return nil, err
	}
	cand, err := ApplyBatch(base.Definition, in.Operations, s.catalog)
	if err != nil {
		return nil, err
	}
	if _, err := ComputeDiff(base.Definition, cand); err != nil {
		return nil, err
	}
	hash := ""
	if in.RequestID != "" {
		h, err := fingerprintJSON(struct {
			Kind           string      `json:"kind"`
			BaseRevisionID string      `json:"baseRevisionId"`
			Operations     []Operation `json:"operations"`
		}{"manual", in.BaseRevisionID, in.Operations})
		if err != nil {
			return nil, NewRepositoryError(CodeStorageFailed, "save request cannot be fingerprinted")
		}
		hash = h
	}
	return s.repo.CommitRevision(ctx, CommitRevisionRequest{
		WorkID: in.WorkID, BaseRevisionID: in.BaseRevisionID, Definition: cand,
		Source: ChangeSourceManual, RequestID: in.RequestID, RequestHash: hash,
	})
}

// Restore creates a new revision from an immutable historical
// snapshot, with the current head as parent (D5 section 9). The head
// never moves backwards and the snapshot itself is never mutated.
func (s *WorkService) Restore(ctx context.Context, in RestoreInput) (*Revision, error) {
	if err := validateRequestID(in.RequestID); err != nil {
		return nil, err
	}
	if _, err := s.repo.Revision(ctx, in.WorkID, in.BaseRevisionID); err != nil {
		return nil, err
	}
	source, err := s.repo.Revision(ctx, in.WorkID, in.SourceRevisionID)
	if err != nil {
		return nil, err
	}
	if err := Validate(source.Definition, s.catalog); err != nil {
		return nil, err
	}
	hash := ""
	if in.RequestID != "" {
		h, err := fingerprintJSON(struct {
			Kind             string `json:"kind"`
			BaseRevisionID   string `json:"baseRevisionId"`
			SourceRevisionID string `json:"sourceRevisionId"`
		}{"restore", in.BaseRevisionID, in.SourceRevisionID})
		if err != nil {
			return nil, NewRepositoryError(CodeStorageFailed, "restore request cannot be fingerprinted")
		}
		hash = h
	}
	return s.repo.CommitRevision(ctx, CommitRevisionRequest{
		WorkID: in.WorkID, BaseRevisionID: in.BaseRevisionID, Definition: source.Definition,
		Source: ChangeSourceRestore, RequestID: in.RequestID, RequestHash: hash,
	})
}

// SaveProposal persists a staged creator candidate as a pending
// proposal (D5 section 6). The candidate must be the result of
// applying Operations to the exact base; a mismatch is rejected. A
// stale base may stay pending for review, but apply rejects it.
func (s *WorkService) SaveProposal(ctx context.Context, in SaveProposalInput) (*Proposal, error) {
	if in.RequestID == "" {
		return nil, NewRepositoryError(CodeInvalidInput, "request ID is required for a proposal")
	}
	if err := validateRequestID(in.RequestID); err != nil {
		return nil, err
	}
	if in.SourceSessionID == "" || in.SourceRunID == "" {
		return nil, NewRepositoryError(CodeInvalidInput, "proposal source session and run IDs are required")
	}
	if in.Candidate == nil {
		return nil, NewRepositoryError(CodeInvalidInput, "proposal candidate is required")
	}
	base, err := s.repo.Revision(ctx, in.WorkID, in.BaseRevisionID)
	if err != nil {
		return nil, err
	}
	applied, err := ApplyBatch(base.Definition, in.Operations, s.catalog)
	if err != nil {
		return nil, err
	}
	if err := Validate(in.Candidate, s.catalog); err != nil {
		return nil, err
	}
	if !sameDefinition(applied, in.Candidate) {
		return nil, NewRepositoryError(CodeInvalidInput, "proposal candidate does not match its operations")
	}
	diff, err := ComputeDiff(base.Definition, in.Candidate)
	if err != nil {
		return nil, err
	}
	hash, err := fingerprintJSON(struct {
		Kind           string      `json:"kind"`
		BaseRevisionID string      `json:"baseRevisionId"`
		Operations     []Operation `json:"operations"`
	}{"proposal", in.BaseRevisionID, in.Operations})
	if err != nil {
		return nil, NewRepositoryError(CodeStorageFailed, "proposal request cannot be fingerprinted")
	}
	return s.repo.SaveProposal(ctx, SaveProposalRequest{
		WorkID: in.WorkID, BaseRevisionID: in.BaseRevisionID, Candidate: in.Candidate,
		Operations: in.Operations, Diff: diff, Validation: &ValidationReport{Valid: true},
		SourceSessionID: in.SourceSessionID, SourceRunID: in.SourceRunID,
		RequestID: in.RequestID, RequestHash: hash,
	})
}

// sameDefinition reports whether two definitions have identical
// canonical JSON.
func sameDefinition(a, b *WorkDefinition) bool {
	da, err := json.Marshal(a)
	if err != nil {
		return false
	}
	db, err := json.Marshal(b)
	if err != nil {
		return false
	}
	return string(da) == string(db)
}

// ApplyProposal applies a pending proposal. A replay of an applied
// proposal returns its existing revision; other terminal statuses
// conflict.
func (s *WorkService) ApplyProposal(ctx context.Context, proposalID string) (*Proposal, *Revision, error) {
	return s.repo.ApplyProposal(ctx, proposalID)
}

// RejectProposal rejects a pending proposal. Repeated rejection is
// idempotent; other terminal statuses conflict.
func (s *WorkService) RejectProposal(ctx context.Context, proposalID string) (*Proposal, error) {
	return s.repo.RejectProposal(ctx, proposalID)
}

// Work reads one work by ID.
func (s *WorkService) Work(ctx context.Context, workID string) (*Work, error) {
	return s.repo.Work(ctx, workID)
}

// ListWorks lists works in creation order.
func (s *WorkService) ListWorks(ctx context.Context, limit int, cursor string) ([]Work, string, error) {
	return s.repo.ListWorks(ctx, limit, cursor)
}

// Revision reads one exact immutable snapshot.
func (s *WorkService) Revision(ctx context.Context, workID, revisionID string) (*Revision, error) {
	return s.repo.Revision(ctx, workID, revisionID)
}

// ListRevisions lists a work's revisions in creation order.
func (s *WorkService) ListRevisions(ctx context.Context, workID string, limit int, cursor string) ([]Revision, string, error) {
	return s.repo.ListRevisions(ctx, workID, limit, cursor)
}

// Proposal reads one proposal by ID.
func (s *WorkService) Proposal(ctx context.Context, proposalID string) (*Proposal, error) {
	return s.repo.Proposal(ctx, proposalID)
}

// ListProposals lists a work's proposals in creation order, optionally
// filtered by lifecycle status.
func (s *WorkService) ListProposals(ctx context.Context, workID string, status ProposalStatus, limit int, cursor string) ([]Proposal, string, error) {
	return s.repo.ListProposals(ctx, workID, status, limit, cursor)
}
