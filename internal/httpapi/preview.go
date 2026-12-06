package httpapi

import (
	"net/http"

	"github.com/rynvaro/loreframe/internal/player"
	"github.com/rynvaro/loreframe/internal/work"
)

// This file implements POST /api/works/{id}/preview (D7 section 7,
// D5 section 8). Preview projects the exact saved revision, manual
// candidate or durable proposal candidate through the shared
// player.BuildPageView at default state. It is read-only: it writes
// no revision and creates no play session. Chat input is always
// disabled in preview; selection is an editor-owned interaction and
// no action executes.
//
// The PageView is display-safe by construction: hidden elements are
// omitted, actionId is never exposed, and persona prompts and
// worldbook content are not part of the projection.

// handlePreview serves POST /api/works/{id}/preview.
func (s *Server) handlePreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	if !s.guardWrite(w, r) {
		return
	}
	workID := r.PathValue("id")
	var in previewRequest
	if aerr := s.decodeBody(r, &in); aerr != nil {
		s.writeError(w, aerr)
		return
	}
	if aerr := in.validate(); aerr != nil {
		s.writeError(w, aerr)
		return
	}
	def, identity, err := s.previewDefinition(r, workID, &in)
	if s.writeErrorOr(w, err) {
		return
	}
	pageID := in.PageID
	if pageID == "" {
		pageID = def.EntryPageID
	}
	values, err := def.DefaultValues()
	if s.writeErrorOr(w, err) {
		return
	}
	view, err := player.BuildPageView(def, identity.RevisionID, pageID, player.GameState{
		CurrentPageID: pageID,
		Values:        values,
		StateSequence: 0,
	}, work.CatalogForWork(s.catalog, workID))
	if s.writeErrorOr(w, err) {
		return
	}
	s.writeJSON(w, http.StatusOK, previewResponse{
		Source:            identity,
		PageView:          view,
		ChatInputDisabled: true,
	})
}

// previewDefinition resolves the preview source to its exact
// definition and source identity. The revision source loads the
// immutable snapshot; the manual source applies the strictly
// decoded operation batch to the exact base (ApplyBatch validates
// the resulting candidate); the proposal source loads the exact
// durable candidate, which must belong to the addressed work. No
// fake revision ID is assigned to unsaved content: manual and
// proposal identities omit revisionId.
func (s *Server) previewDefinition(r *http.Request, workID string, in *previewRequest) (*work.WorkDefinition, previewSourceIdentity, error) {
	ctx := r.Context()
	switch in.Source.Kind {
	case "revision":
		rev, err := s.svc.Revision(ctx, workID, in.Source.RevisionID)
		if err != nil {
			return nil, previewSourceIdentity{}, err
		}
		return rev.Definition, previewSourceIdentity{Kind: "revision", RevisionID: rev.ID}, nil
	case "manual":
		ops, err := work.DecodeOperations(in.Source.Operations)
		if err != nil {
			return nil, previewSourceIdentity{}, err
		}
		base, err := s.svc.Revision(ctx, workID, in.Source.BaseRevisionID)
		if err != nil {
			return nil, previewSourceIdentity{}, err
		}
		cand, err := work.ApplyBatch(base.Definition, ops, work.CatalogForWork(s.catalog, workID))
		if err != nil {
			return nil, previewSourceIdentity{}, err
		}
		return cand, previewSourceIdentity{Kind: "manual", BaseRevisionID: base.ID}, nil
	case "proposal":
		prop, err := s.svc.Proposal(ctx, in.Source.ProposalID)
		if err != nil {
			return nil, previewSourceIdentity{}, err
		}
		if prop.WorkID != workID {
			return nil, previewSourceIdentity{}, work.NewRepositoryError(work.CodeProposalNotFound, "proposal does not belong to this work")
		}
		return prop.Candidate, previewSourceIdentity{
			Kind:           "proposal",
			BaseRevisionID: prop.BaseRevisionID,
			ProposalID:     prop.ID,
			ProposalStatus: string(prop.Status),
		}, nil
	default:
		// validate() rejects unknown kinds before this point.
		return nil, previewSourceIdentity{}, work.NewRepositoryError(work.CodeInvalidInput, "unknown preview source kind")
	}
}
