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
// (D7 section 7). RequestID is required: every durable write carries
// request identity for replay. AvatarCatalogID is optional.
type CreateWorkInput struct {
	RequestID        string
	Title            string
	CharacterName    string
	CharacterPersona string
	AvatarCatalogID  string
	OpeningText      string
}

// SaveManualInput is the author input for a manual save: the exact
// base revision, the operation batch and the request ID. RequestID is
// required.
type SaveManualInput struct {
	WorkID         string
	BaseRevisionID string
	Operations     []Operation
	RequestID      string
}

// RestoreInput is the author input for restoring a historical
// snapshot as a new head: the exact current head as base and the
// snapshot to restore. RequestID is required.
type RestoreInput struct {
	WorkID           string
	BaseRevisionID   string
	SourceRevisionID string
	RequestID        string
}

// CreatorSelection identifies the editor resource a creator message
// was scoped to (D7 section 7). All fields are empty when the message
// had no selection; ParentPageID applies to element selections.
type CreatorSelection struct {
	Kind         string `json:"kind,omitempty"`
	ID           string `json:"id,omitempty"`
	ParentPageID string `json:"parentPageId,omitempty"`
	AnswerRunID  string `json:"answerRunId,omitempty"`
}

// SaveProposalInput is the creator input for persisting a staged
// candidate: the exact base revision, the operation batch that
// produced Candidate, the candidate itself and the durable origin.
// The candidate must be the result of applying Operations to the
// base; a mismatch is rejected. CreatorInput is the normalized
// creator message text the Run was admitted with: the durable
// request identity fingerprints the creator request, not the
// model-generated operations, so two different prompts never replay
// as one and the same prompt replays the original proposal even if
// the model would produce different operations. RequestID is
// required.
type SaveProposalInput struct {
	WorkID           string
	BaseRevisionID   string
	Operations       []Operation
	Candidate        *WorkDefinition
	CreatorInput     string
	CreatorSelection *CreatorSelection
	SourceSessionID  string
	SourceRunID      string
	RequestID        string
}

// requireRequestID rejects a missing or overlong request ID. Every
// durable write at the service boundary carries request identity;
// there is no anonymous write path.
func requireRequestID(requestID string) error {
	if requestID == "" {
		return NewRepositoryError(CodeInvalidInput, "request ID is required")
	}
	if len(requestID) > MaxRequestIDLength {
		return NewRepositoryError(CodeInvalidInput,
			fmt.Sprintf("request ID is %d bytes, over the %d byte limit", len(requestID), MaxRequestIDLength))
	}
	return nil
}

// isProposalNotFound reports whether err is a proposal_not_found
// RepositoryError.
func isProposalNotFound(err error) bool {
	var re *RepositoryError
	return errors.As(err, &re) && re.Code == CodeProposalNotFound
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

// CreatorProposalFingerprint returns the durable fingerprint of one
// admitted creator request: the proposal kind, work, base revision,
// normalized creator input and selection. It is the single typed
// definition of the creator request identity — the service, the
// store tests and the future T08/T10 lookup all use it instead of
// rebuilding the same JSON shape. The fingerprint covers the creator
// request, not the model-generated operations, so two different
// prompts never replay as one and the same prompt replays the
// original proposal even if the model would produce different
// operations.
func CreatorProposalFingerprint(workID, baseRevisionID, creatorInput string, selection *CreatorSelection) (string, error) {
	return fingerprintJSON(struct {
		Kind           string            `json:"kind"`
		WorkID         string            `json:"workId"`
		BaseRevisionID string            `json:"baseRevisionId"`
		Input          string            `json:"input"`
		Selection      *CreatorSelection `json:"selection,omitempty"`
	}{"proposal", workID, baseRevisionID, creatorInput, selection})
}

// CreateWork builds a valid chat-only work from the author input and
// atomically creates it with its first revision (D5 section 3). The
// result is playable immediately: one character, one chat page bound
// to that character, entryPageId set, and empty actions, variables,
// worldbook and assets.
func (s *WorkService) CreateWork(ctx context.Context, in CreateWorkInput) (*Work, *Revision, error) {
	if err := requireRequestID(in.RequestID); err != nil {
		return nil, nil, err
	}
	def, err := BuildInitialDefinition(in)
	if err != nil {
		return nil, nil, err
	}
	// The fingerprint covers the normalized create input; computing
	// it needs no validation or database access, so the replay
	// pre-check runs before any mutable precondition.
	hash, err := fingerprintJSON(struct {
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
	if w, rev, err := s.repo.FindCreateReplay(ctx, in.RequestID, hash); err != nil {
		return nil, nil, err
	} else if w != nil {
		return w, rev, nil
	}
	if err := Validate(def, s.catalog); err != nil {
		return nil, nil, err
	}
	return s.repo.CreateWork(ctx, CreateWorkRequest{Definition: def, RequestID: in.RequestID, RequestHash: hash})
}

// BuildInitialDefinition assembles the same chat-only definition for direct
// creation and draft confirmation. The storage transaction validates catalog references.
func BuildInitialDefinition(in CreateWorkInput) (*WorkDefinition, error) {
	if in.Title == "" {
		return nil, NewRepositoryError(CodeInvalidInput, "title is required")
	}
	if in.CharacterName == "" {
		return nil, NewRepositoryError(CodeInvalidInput, "character name is required")
	}
	if in.CharacterPersona == "" {
		return nil, NewRepositoryError(CodeInvalidInput, "character persona is required")
	}
	if in.OpeningText == "" {
		return nil, NewRepositoryError(CodeInvalidInput, "opening text is required")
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
	return &WorkDefinition{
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
	}, nil
}

// SaveManual stages and validates the operation batch from the exact
// base and atomically commits a new revision (D5 section 5). A stale
// base is rejected without a silent rebase; the saved head and the
// local buffer are preserved. No diff is stored for a manual save,
// so none is computed: the candidate itself is bounded by
// MaxWorkBytes through validation.
func (s *WorkService) SaveManual(ctx context.Context, in SaveManualInput) (*Revision, error) {
	if err := requireRequestID(in.RequestID); err != nil {
		return nil, err
	}
	// The fingerprint covers the normalized save input; computing it
	// needs no database access, so the replay pre-check runs before
	// the base load and batch application.
	hash, err := fingerprintJSON(struct {
		Kind           string      `json:"kind"`
		BaseRevisionID string      `json:"baseRevisionId"`
		Operations     []Operation `json:"operations"`
	}{"manual", in.BaseRevisionID, in.Operations})
	if err != nil {
		return nil, NewRepositoryError(CodeStorageFailed, "save request cannot be fingerprinted")
	}
	if rev, err := s.repo.FindCommitReplay(ctx, in.WorkID, in.RequestID, hash); err != nil {
		return nil, err
	} else if rev != nil {
		return rev, nil
	}
	base, err := s.repo.Revision(ctx, in.WorkID, in.BaseRevisionID)
	if err != nil {
		return nil, err
	}
	cand, err := ApplyBatch(base.Definition, in.Operations, CatalogForWork(s.catalog, in.WorkID))
	if err != nil {
		return nil, err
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
	if err := requireRequestID(in.RequestID); err != nil {
		return nil, err
	}
	// The fingerprint covers the normalized restore input; computing
	// it needs no database access, so the replay pre-check runs
	// before the base and source loads.
	hash, err := fingerprintJSON(struct {
		Kind             string `json:"kind"`
		BaseRevisionID   string `json:"baseRevisionId"`
		SourceRevisionID string `json:"sourceRevisionId"`
	}{"restore", in.BaseRevisionID, in.SourceRevisionID})
	if err != nil {
		return nil, NewRepositoryError(CodeStorageFailed, "restore request cannot be fingerprinted")
	}
	if rev, err := s.repo.FindCommitReplay(ctx, in.WorkID, in.RequestID, hash); err != nil {
		return nil, err
	} else if rev != nil {
		return rev, nil
	}
	if _, err := s.repo.Revision(ctx, in.WorkID, in.BaseRevisionID); err != nil {
		return nil, err
	}
	source, err := s.repo.Revision(ctx, in.WorkID, in.SourceRevisionID)
	if err != nil {
		return nil, err
	}
	if err := Validate(source.Definition, CatalogForWork(s.catalog, in.WorkID)); err != nil {
		return nil, err
	}
	return s.repo.CommitRevision(ctx, CommitRevisionRequest{
		WorkID: in.WorkID, BaseRevisionID: in.BaseRevisionID, Definition: source.Definition,
		Source: ChangeSourceRestore, RequestID: in.RequestID, RequestHash: hash,
	})
}

// SaveProposal persists a staged creator candidate as a pending
// proposal (D5 section 6). The candidate must be the result of
// applying Operations to the exact base; a mismatch is rejected. A
// stale base may stay pending for review, but apply rejects it. The
// durable request identity is the admitted creator request, not the
// model-generated operations: the fingerprint covers kind, work,
// base revision, normalized creator input and selection.
func (s *WorkService) SaveProposal(ctx context.Context, in SaveProposalInput) (*Proposal, error) {
	if err := requireRequestID(in.RequestID); err != nil {
		return nil, err
	}
	if in.CreatorInput == "" {
		return nil, NewRepositoryError(CodeInvalidInput, "creator input is required")
	}
	if len(in.CreatorInput) > MaxCreatorInputBytes {
		return nil, NewRepositoryError(CodeInvalidInput,
			fmt.Sprintf("creator input is %d bytes, over the %d byte limit", len(in.CreatorInput), MaxCreatorInputBytes))
	}
	if in.CreatorSelection != nil && (in.CreatorSelection.Kind == "" || in.CreatorSelection.ID == "") {
		return nil, NewRepositoryError(CodeInvalidInput, "creator selection requires kind and id")
	}
	if in.SourceSessionID == "" || in.SourceRunID == "" {
		return nil, NewRepositoryError(CodeInvalidInput, "proposal source session and run IDs are required")
	}
	if in.Candidate == nil {
		return nil, NewRepositoryError(CodeInvalidInput, "proposal candidate is required")
	}
	// The fingerprint covers the normalized creator request;
	// computing it needs no database access, so the replay pre-check
	// runs before the base load and candidate computation. A reused
	// request ID with different content conflicts even when the base
	// is missing or the candidate is invalid.
	hash, err := CreatorProposalFingerprint(in.WorkID, in.BaseRevisionID, in.CreatorInput, in.CreatorSelection)
	if err != nil {
		return nil, NewRepositoryError(CodeStorageFailed, "proposal request cannot be fingerprinted")
	}
	// The authoritative origin lookup: a replay requires the exact
	// origin (session, request ID, run ID) to match the stored
	// proposal. A partial match — the same request with a different
	// run, or a new request with an already used run — conflicts
	// instead of returning the old proposal under a new request ID.
	if prop, err := s.repo.ProposalByOrigin(ctx, in.SourceSessionID, in.RequestID, in.SourceRunID, hash); err != nil {
		if !isProposalNotFound(err) {
			return nil, err
		}
	} else if prop.WorkID != in.WorkID {
		return nil, NewRepositoryError(CodeIdempotencyConflict,
			"request ID was already used for a different work")
	} else {
		return prop, nil
	}
	base, err := s.repo.Revision(ctx, in.WorkID, in.BaseRevisionID)
	if err != nil {
		return nil, err
	}
	applied, err := ApplyBatch(base.Definition, in.Operations, CatalogForWork(s.catalog, in.WorkID))
	if err != nil {
		return nil, err
	}
	if err := Validate(in.Candidate, CatalogForWork(s.catalog, in.WorkID)); err != nil {
		return nil, err
	}
	if !sameDefinition(applied, in.Candidate) {
		return nil, NewRepositoryError(CodeInvalidInput, "proposal candidate does not match its operations")
	}
	diff, err := ComputeDiff(base.Definition, in.Candidate)
	if err != nil {
		return nil, err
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

// RevisionByID reads one exact immutable snapshot by its global
// revision ID.
func (s *WorkService) RevisionByID(ctx context.Context, revisionID string) (*Revision, error) {
	return s.repo.RevisionByID(ctx, revisionID)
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
func (s *WorkService) ListProposals(ctx context.Context, workID string, status ProposalStatus, limit int, cursor string, newestFirst ...bool) ([]Proposal, string, error) {
	return s.repo.ListProposals(ctx, workID, status, limit, cursor, newestFirst...)
}
