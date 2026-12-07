package httpapi

import (
	"encoding/json"
	"time"

	"github.com/rynvaro/loreframe/internal/player"
	"github.com/rynvaro/loreframe/internal/work"
)

// This file freezes the D7 work/preview wire DTOs (section 7). Field
// names and shapes are the contract T12/T13 build against; changing
// them needs a reviewed design update. Timestamps are RFC 3339 Nano
// in UTC so millisecond ordering survives the wire.

// formatTime renders a stored timestamp for the wire.
func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

// createWorkRequest is POST /api/works (D7 section 7). Opening is
// the authored opening text; the character's avatarCatalogId is
// optional.
type createWorkRequest struct {
	RequestID string `json:"requestId"`
	Title     string `json:"title"`
	Character struct {
		Name            string `json:"name"`
		Persona         string `json:"persona"`
		AvatarCatalogID string `json:"avatarCatalogId,omitempty"`
	} `json:"character"`
	Opening string `json:"opening"`
}

// UnmarshalJSON strictly decodes a create-work envelope: keys must
// match exactly (case-sensitive) at the top level and inside
// character; unknown or null fields are rejected. Required-field
// checks stay in validate().
func (in *createWorkRequest) UnmarshalJSON(data []byte) error {
	fields, err := strictFields(data, "requestId", "title", "character", "opening")
	if err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "requestId", &in.RequestID); err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "title", &in.Title); err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "opening", &in.Opening); err != nil {
		return err
	}
	if raw, ok := fields["character"]; ok {
		charFields, err := strictFields(raw, "name", "persona", "avatarCatalogId")
		if err != nil {
			return err
		}
		if _, err := decodeStrictField(charFields, "name", &in.Character.Name); err != nil {
			return err
		}
		if _, err := decodeStrictField(charFields, "persona", &in.Character.Persona); err != nil {
			return err
		}
		if _, err := decodeStrictField(charFields, "avatarCatalogId", &in.Character.AvatarCatalogID); err != nil {
			return err
		}
	}
	return nil
}

// validate collects missing/empty required fields and overlong
// request IDs as 400 invalid_input details. It returns nil when the
// envelope is well-formed; semantic validation stays with the
// service.
func (in *createWorkRequest) validate() *apiError {
	var details []work.FieldError
	if in.RequestID == "" {
		details = append(details, fieldErr("requestId", work.CodeInvalidInput, "requestId is required"))
	} else if len(in.RequestID) > work.MaxRequestIDLength {
		details = append(details, fieldErr("requestId", work.CodeInvalidInput, "requestId is over the length limit"))
	}
	if in.Title == "" {
		details = append(details, fieldErr("title", work.CodeInvalidInput, "title is required"))
	}
	if in.Character.Name == "" {
		details = append(details, fieldErr("character.name", work.CodeInvalidInput, "character.name is required"))
	}
	if in.Character.Persona == "" {
		details = append(details, fieldErr("character.persona", work.CodeInvalidInput, "character.persona is required"))
	}
	if in.Opening == "" {
		details = append(details, fieldErr("opening", work.CodeInvalidInput, "opening is required"))
	}
	if len(details) > 0 {
		return invalidInput(details...)
	}
	return nil
}

// workResponse is the created-work identity (D7 section 7).
type workResponse struct {
	WorkID     string `json:"workId"`
	RevisionID string `json:"revisionId"`
}

// manualSaveRequest is POST /api/works/{id}/revisions (D7 section 7).
// Operations is raw JSON: it is decoded by work.DecodeOperations so
// numeric literals keep their exact form and the service fingerprint
// sees the same bytes the client sent. Never re-marshal and re-decode
// the batch: that would normalize 1e2 to 100 and break request
// identity.
type manualSaveRequest struct {
	RequestID      string          `json:"requestId"`
	BaseRevisionID string          `json:"baseRevisionId"`
	Operations     json.RawMessage `json:"operations"`
}

// UnmarshalJSON strictly decodes a manual-save envelope: keys must
// match exactly (case-sensitive); unknown or null fields are
// rejected. Operations keeps its exact raw bytes: it is decoded by
// work.DecodeOperations so numeric literals keep their exact form.
func (in *manualSaveRequest) UnmarshalJSON(data []byte) error {
	fields, err := strictFields(data, "requestId", "baseRevisionId", "operations")
	if err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "requestId", &in.RequestID); err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "baseRevisionId", &in.BaseRevisionID); err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "operations", &in.Operations); err != nil {
		return err
	}
	return nil
}

// validate checks the envelope fields. The operation batch itself is
// decoded by work.DecodeOperations, which reports phase-selected
// errors.
func (in *manualSaveRequest) validate() *apiError {
	var details []work.FieldError
	if in.RequestID == "" {
		details = append(details, fieldErr("requestId", work.CodeInvalidInput, "requestId is required"))
	} else if len(in.RequestID) > work.MaxRequestIDLength {
		details = append(details, fieldErr("requestId", work.CodeInvalidInput, "requestId is over the length limit"))
	}
	if in.BaseRevisionID == "" {
		details = append(details, fieldErr("baseRevisionId", work.CodeInvalidInput, "baseRevisionId is required"))
	}
	if len(in.Operations) == 0 {
		details = append(details, fieldErr("operations", work.CodeInvalidInput, "operations are required"))
	}
	if len(details) > 0 {
		return invalidInput(details...)
	}
	return nil
}

// restoreRequest is POST /api/works/{id}/restore (D7 section 7).
type restoreRequest struct {
	RequestID        string `json:"requestId"`
	BaseRevisionID   string `json:"baseRevisionId"`
	SourceRevisionID string `json:"sourceRevisionId"`
}

// UnmarshalJSON strictly decodes a restore envelope: keys must
// match exactly (case-sensitive); unknown or null fields are
// rejected.
func (in *restoreRequest) UnmarshalJSON(data []byte) error {
	fields, err := strictFields(data, "requestId", "baseRevisionId", "sourceRevisionId")
	if err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "requestId", &in.RequestID); err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "baseRevisionId", &in.BaseRevisionID); err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "sourceRevisionId", &in.SourceRevisionID); err != nil {
		return err
	}
	return nil
}

// validate checks the envelope fields.
func (in *restoreRequest) validate() *apiError {
	var details []work.FieldError
	if in.RequestID == "" {
		details = append(details, fieldErr("requestId", work.CodeInvalidInput, "requestId is required"))
	} else if len(in.RequestID) > work.MaxRequestIDLength {
		details = append(details, fieldErr("requestId", work.CodeInvalidInput, "requestId is over the length limit"))
	}
	if in.BaseRevisionID == "" {
		details = append(details, fieldErr("baseRevisionId", work.CodeInvalidInput, "baseRevisionId is required"))
	}
	if in.SourceRevisionID == "" {
		details = append(details, fieldErr("sourceRevisionId", work.CodeInvalidInput, "sourceRevisionId is required"))
	}
	if len(details) > 0 {
		return invalidInput(details...)
	}
	return nil
}

// revisionResponse is the committed-revision identity returned by a
// manual save or restore (D7 section 7).
type revisionResponse struct {
	WorkID           string `json:"workId"`
	RevisionID       string `json:"revisionId"`
	ParentRevisionID string `json:"parentRevisionId"`
}

// workSummary is one work in a list and the work detail (D7 section
// 6). The title is read from the head definition, never stored as a
// second authority.
type workSummary struct {
	WorkID         string `json:"workId"`
	HeadRevisionID string `json:"headRevisionId"`
	Title          string `json:"title"`
	CreatedAt      string `json:"createdAt"`
	UpdatedAt      string `json:"updatedAt"`
}

// revisionSummary is one revision in a list.
type revisionSummary struct {
	WorkID           string `json:"workId"`
	RevisionID       string `json:"revisionId"`
	ParentRevisionID string `json:"parentRevisionId,omitempty"`
	Source           string `json:"source"`
	Title            string `json:"title"`
	CreatedAt        string `json:"createdAt"`
}

// revisionDetail is one exact authored snapshot (D7 section 6): the
// summary plus the full definition.
type revisionDetail struct {
	revisionSummary
	Definition *work.WorkDefinition `json:"definition"`
}

// proposalHeadline identifies one changed resource without exposing the candidate.
type proposalHeadline struct {
	Kind   string `json:"kind"`
	Status string `json:"status"`
	Label  string `json:"label,omitempty"`
}

// proposalSummary is one durable proposal in a list. The candidate
// itself is only in the detail endpoint.
type proposalSummary struct {
	Headline          *proposalHeadline `json:"headline,omitempty"`
	ChangeCount       int               `json:"changeCount"`
	ProposalID        string            `json:"proposalId"`
	WorkID            string            `json:"workId"`
	BaseRevisionID    string            `json:"baseRevisionId"`
	Status            string            `json:"status"`
	AppliedRevisionID string            `json:"appliedRevisionId,omitempty"`
	CreatedAt         string            `json:"createdAt"`
	ResolvedAt        string            `json:"resolvedAt,omitempty"`
}

// proposalDetail is one exact durable proposal (D7 section 7): the
// summary plus the exact staged candidate, operations, diff and
// validation, and the durable origin. This is an author-facing route:
// the candidate is authored content the author reviews, so it is
// shown in full. Player-facing projections never carry it (see
// preview: the PageView omits actionId, persona and worldbook).
type proposalDetail struct {
	proposalSummary
	SourceSessionID string                 `json:"sourceSessionId"`
	SourceRunID     string                 `json:"sourceRunId"`
	RequestID       string                 `json:"requestId"`
	Candidate       *work.WorkDefinition   `json:"candidate"`
	Operations      []work.Operation       `json:"operations"`
	Diff            *work.Diff             `json:"diff"`
	Validation      *work.ValidationReport `json:"validation"`
}

// proposalOutcome is the apply/reject response: the authoritative
// proposal status and the applied revision when one exists.
type proposalOutcome struct {
	ProposalID        string `json:"proposalId"`
	Status            string `json:"status"`
	AppliedRevisionID string `json:"appliedRevisionId,omitempty"`
}

// listResponse is one bounded list page. NextCursor is empty when
// there is no further page. Items is never null.
type listResponse[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"nextCursor,omitempty"`
}

// previewSource is the preview request source (D7 section 7). Kind
// selects the required fields: revision needs revisionId, manual
// needs baseRevisionId and operations, proposal needs proposalId.
// present records the keys present in the decoded source object, so
// validate can reject present-but-empty cross-kind fields rather
// than treating them as absent.
type previewSource struct {
	Kind           string          `json:"kind"`
	RevisionID     string          `json:"revisionId,omitempty"`
	BaseRevisionID string          `json:"baseRevisionId,omitempty"`
	ProposalID     string          `json:"proposalId,omitempty"`
	Operations     json.RawMessage `json:"operations,omitempty"`

	present map[string]bool
}

// UnmarshalJSON strictly decodes a preview source: keys must match
// exactly (case-sensitive); unknown or null fields are rejected.
// Operations keeps its exact raw bytes.
func (in *previewSource) UnmarshalJSON(data []byte) error {
	fields, err := strictFields(data, "kind", "revisionId", "baseRevisionId", "proposalId", "operations")
	if err != nil {
		return err
	}
	in.present = make(map[string]bool, len(fields))
	for name := range fields {
		in.present[name] = true
	}
	if _, err := decodeStrictField(fields, "kind", &in.Kind); err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "revisionId", &in.RevisionID); err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "baseRevisionId", &in.BaseRevisionID); err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "proposalId", &in.ProposalID); err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "operations", &in.Operations); err != nil {
		return err
	}
	return nil
}

// previewRequest is POST /api/works/{id}/preview. PageID is optional:
// an absent page previews the definition's entry page.
type previewRequest struct {
	PageID string        `json:"pageId,omitempty"`
	Source previewSource `json:"source"`
}

// UnmarshalJSON strictly decodes a preview request: keys must match
// exactly (case-sensitive); unknown or null fields are rejected.
func (in *previewRequest) UnmarshalJSON(data []byte) error {
	fields, err := strictFields(data, "pageId", "source")
	if err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "pageId", &in.PageID); err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "source", &in.Source); err != nil {
		return err
	}
	return nil
}

// validate checks the source kind and its required fields, and
// rejects fields that belong to another kind. Presence alone
// rejects a cross-kind field, even when its value is empty: a
// present-but-empty field is not the same as an absent one. The
// operation batch itself is decoded by work.DecodeOperations.
func (in *previewRequest) validate() *apiError {
	var details []work.FieldError
	switch in.Source.Kind {
	case "revision":
		if in.Source.RevisionID == "" {
			details = append(details, fieldErr("source.revisionId", work.CodeInvalidInput, "source.revisionId is required for a revision preview"))
		}
		if in.Source.present["baseRevisionId"] {
			details = append(details, fieldErr("source.baseRevisionId", work.CodeInvalidInput, "source.baseRevisionId does not apply to a revision preview"))
		}
		if in.Source.present["proposalId"] {
			details = append(details, fieldErr("source.proposalId", work.CodeInvalidInput, "source.proposalId does not apply to a revision preview"))
		}
		if in.Source.present["operations"] {
			details = append(details, fieldErr("source.operations", work.CodeInvalidInput, "source.operations do not apply to a revision preview"))
		}
	case "manual":
		if in.Source.BaseRevisionID == "" {
			details = append(details, fieldErr("source.baseRevisionId", work.CodeInvalidInput, "source.baseRevisionId is required for a manual preview"))
		}
		if len(in.Source.Operations) == 0 {
			details = append(details, fieldErr("source.operations", work.CodeInvalidInput, "source.operations are required for a manual preview"))
		}
		if in.Source.present["revisionId"] {
			details = append(details, fieldErr("source.revisionId", work.CodeInvalidInput, "source.revisionId does not apply to a manual preview"))
		}
		if in.Source.present["proposalId"] {
			details = append(details, fieldErr("source.proposalId", work.CodeInvalidInput, "source.proposalId does not apply to a manual preview"))
		}
	case "proposal":
		if in.Source.ProposalID == "" {
			details = append(details, fieldErr("source.proposalId", work.CodeInvalidInput, "source.proposalId is required for a proposal preview"))
		}
		if in.Source.present["revisionId"] {
			details = append(details, fieldErr("source.revisionId", work.CodeInvalidInput, "source.revisionId does not apply to a proposal preview"))
		}
		if in.Source.present["baseRevisionId"] {
			details = append(details, fieldErr("source.baseRevisionId", work.CodeInvalidInput, "source.baseRevisionId does not apply to a proposal preview"))
		}
		if in.Source.present["operations"] {
			details = append(details, fieldErr("source.operations", work.CodeInvalidInput, "source.operations do not apply to a proposal preview"))
		}
	default:
		details = append(details, fieldErr("source.kind", work.CodeInvalidInput, "source.kind must be revision, manual or proposal"))
	}
	if len(details) > 0 {
		return invalidInput(details...)
	}
	return nil
}

// previewSourceIdentity is the preview response source label (D7
// section 7). No fake revision ID is ever assigned to unsaved
// content: manual and proposal previews omit revisionId.
type previewSourceIdentity struct {
	Kind           string `json:"kind"`
	RevisionID     string `json:"revisionId,omitempty"`
	BaseRevisionID string `json:"baseRevisionId,omitempty"`
	ProposalID     string `json:"proposalId,omitempty"`
	ProposalStatus string `json:"proposalStatus,omitempty"`
}

// previewResponse is the preview result: the source identity, the
// shared PageView at default state and the chat-input flag. Preview
// is read-only: it writes no revision and creates no play session.
// Chat input is always disabled in preview (D5 section 8).
type previewResponse struct {
	Source            previewSourceIdentity `json:"source"`
	PageView          *player.PageView      `json:"pageView"`
	ChatInputDisabled bool                  `json:"chatInputDisabled"`
}

// capabilityResponse is GET /api/capabilities: the frozen descriptor
// set from the work package.
type capabilityResponse = work.CapabilitySet

// assetSummary is one approved catalog asset in GET /api/assets.
type assetSummary struct {
	CatalogID   string               `json:"catalogId"`
	Kind        string               `json:"kind"`
	Width       int                  `json:"width"`
	Height      int                  `json:"height"`
	AspectRatio float64              `json:"aspectRatio"`
	Description string               `json:"description,omitempty"`
	Anchors     map[string]work.Rect `json:"anchors,omitempty"`
}
