package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/rynvaro/loreframe/internal/work"
)

// This file implements the D7 work, revision and proposal routes
// (section 6). Handlers validate the envelope, delegate to the
// WorkService and map errors in their call context. They never run
// SQL: all durable operations go through the service.

// summarizeWork builds the work summary for one work. The title is
// read from the head definition, never stored as a second authority.
// A corrupt head fails the read loudly with storage_failed rather
// than silently dropping the title.
func (s *Server) summarizeWork(ctx context.Context, w work.Work) (workSummary, error) {
	head, err := s.svc.Revision(ctx, w.ID, w.HeadRevisionID)
	if err != nil {
		return workSummary{}, err
	}
	return workSummary{
		WorkID:         w.ID,
		HeadRevisionID: w.HeadRevisionID,
		Title:          head.Definition.Title,
		CreatedAt:      formatTime(w.CreatedAt),
		UpdatedAt:      formatTime(w.UpdatedAt),
	}, nil
}

// handleWorks serves GET /api/works (paginated work summaries) and
// POST /api/works (create a valid chat-only work).
func (s *Server) handleWorks(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.listWorks(w, r)
	case http.MethodPost:
		if !s.guardWrite(w, r) {
			return
		}
		s.createWork(w, r)
	default:
		s.methodNotAllowed(w, r, http.MethodGet, http.MethodPost)
	}
}

// listWorks returns one bounded page of work summaries in creation
// order. The repository bounds the page; the title load per work is
// bounded by the page size.
func (s *Server) listWorks(w http.ResponseWriter, r *http.Request) {
	limit, cursor, aerr := parseListQuery(r)
	if aerr != nil {
		s.writeError(w, aerr)
		return
	}
	works, next, err := s.svc.ListWorks(r.Context(), limit, cursor)
	if s.writeErrorOr(w, err) {
		return
	}
	items := make([]workSummary, 0, len(works))
	for _, wk := range works {
		sum, err := s.summarizeWork(r.Context(), wk)
		if s.writeErrorOr(w, err) {
			return
		}
		items = append(items, sum)
	}
	s.writeJSON(w, http.StatusOK, listResponse[workSummary]{Items: items, NextCursor: next})
}

// createWork creates a valid chat-only work. An identical requestId
// replays the original work; a differing payload under the same
// requestId conflicts (409 idempotency_conflict).
func (s *Server) createWork(w http.ResponseWriter, r *http.Request) {
	var in createWorkRequest
	if aerr := s.decodeBody(r, &in); aerr != nil {
		s.writeError(w, aerr)
		return
	}
	if aerr := in.validate(); aerr != nil {
		s.writeError(w, aerr)
		return
	}
	wk, rev, err := s.svc.CreateWork(r.Context(), work.CreateWorkInput{
		RequestID:        in.RequestID,
		Title:            in.Title,
		CharacterName:    in.Character.Name,
		CharacterPersona: in.Character.Persona,
		AvatarCatalogID:  in.Character.AvatarCatalogID,
		OpeningText:      in.Opening,
	})
	if s.writeErrorOr(w, err) {
		return
	}
	s.writeJSON(w, http.StatusCreated, workResponse{WorkID: wk.ID, RevisionID: rev.ID})
}

// handleWork serves GET /api/works/{id} (work/head metadata).
func (s *Server) handleWork(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	wk, err := s.svc.Work(r.Context(), r.PathValue("id"))
	if s.writeErrorOr(w, err) {
		return
	}
	sum, err := s.summarizeWork(r.Context(), *wk)
	if s.writeErrorOr(w, err) {
		return
	}
	s.writeJSON(w, http.StatusOK, sum)
}

// handleRevisions serves GET /api/works/{id}/revisions (paginated
// revision summaries) and POST /api/works/{id}/revisions (manual
// save).
func (s *Server) handleRevisions(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.listRevisions(w, r)
	case http.MethodPost:
		if !s.guardWrite(w, r) {
			return
		}
		s.saveManual(w, r)
	default:
		s.methodNotAllowed(w, r, http.MethodGet, http.MethodPost)
	}
}

// listRevisions returns one bounded page of revision summaries in
// creation order. The repository stops the page at its 1 MiB
// aggregate budget (with the documented single-row exception); the
// HTTP response cap applies on top.
func (s *Server) listRevisions(w http.ResponseWriter, r *http.Request) {
	workID := r.PathValue("id")
	limit, cursor, aerr := parseListQuery(r)
	if aerr != nil {
		s.writeError(w, aerr)
		return
	}
	revs, next, err := s.svc.ListRevisions(r.Context(), workID, limit, cursor)
	if s.writeErrorOr(w, err) {
		return
	}
	items := make([]revisionSummary, 0, len(revs))
	for _, rev := range revs {
		items = append(items, revisionSummary{
			WorkID:           rev.WorkID,
			RevisionID:       rev.ID,
			ParentRevisionID: rev.ParentRevisionID,
			Source:           string(rev.Source),
			Title:            rev.Definition.Title,
			CreatedAt:        formatTime(rev.CreatedAt),
		})
	}
	s.writeJSON(w, http.StatusOK, listResponse[revisionSummary]{Items: items, NextCursor: next})
}

// saveManual commits a manual save. The operation batch is decoded
// strictly (duplicate keys, unknown operations and bad targets are
// phase-selected errors); the raw batch is passed to the service
// without re-marshaling so numeric literals keep their exact form.
// A stale base is rejected with 409 stale_revision and the current
// head in the error context; no silent rebase is performed.
func (s *Server) saveManual(w http.ResponseWriter, r *http.Request) {
	workID := r.PathValue("id")
	var in manualSaveRequest
	if aerr := s.decodeBody(r, &in); aerr != nil {
		s.writeError(w, aerr)
		return
	}
	if aerr := in.validate(); aerr != nil {
		s.writeError(w, aerr)
		return
	}
	ops, err := work.DecodeOperations(in.Operations)
	if s.writeErrorOr(w, err) {
		return
	}
	rev, err := s.svc.SaveManual(r.Context(), work.SaveManualInput{
		WorkID:         workID,
		BaseRevisionID: in.BaseRevisionID,
		Operations:     ops,
		RequestID:      in.RequestID,
	})
	if s.writeErrorOr(w, err) {
		return
	}
	s.writeJSON(w, http.StatusCreated, revisionResponse{WorkID: workID, RevisionID: rev.ID, ParentRevisionID: rev.ParentRevisionID})
}

// handleRevision serves GET /api/works/{id}/revisions/{rev} (the
// exact authored snapshot).
func (s *Server) handleRevision(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	rev, err := s.svc.Revision(r.Context(), r.PathValue("id"), r.PathValue("rev"))
	if s.writeErrorOr(w, err) {
		return
	}
	s.writeJSON(w, http.StatusOK, revisionDetail{
		revisionSummary: revisionSummary{
			WorkID:           rev.WorkID,
			RevisionID:       rev.ID,
			ParentRevisionID: rev.ParentRevisionID,
			Source:           string(rev.Source),
			Title:            rev.Definition.Title,
			CreatedAt:        formatTime(rev.CreatedAt),
		},
		Definition: rev.Definition,
	})
}

// handleRestore serves POST /api/works/{id}/restore (restore a
// historical snapshot as a new head). The head never moves backwards.
func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	if !s.guardWrite(w, r) {
		return
	}
	workID := r.PathValue("id")
	var in restoreRequest
	if aerr := s.decodeBody(r, &in); aerr != nil {
		s.writeError(w, aerr)
		return
	}
	if aerr := in.validate(); aerr != nil {
		s.writeError(w, aerr)
		return
	}
	rev, err := s.svc.Restore(r.Context(), work.RestoreInput{
		WorkID:           workID,
		BaseRevisionID:   in.BaseRevisionID,
		SourceRevisionID: in.SourceRevisionID,
		RequestID:        in.RequestID,
	})
	if s.writeErrorOr(w, err) {
		return
	}
	s.writeJSON(w, http.StatusCreated, revisionResponse{WorkID: workID, RevisionID: rev.ID, ParentRevisionID: rev.ParentRevisionID})
}

// handleWorkProposals serves GET /api/works/{id}/proposals
// (paginated durable proposal summaries, optionally filtered by
// ?status=pending|applied|rejected|conflicted).
func (s *Server) handleWorkProposals(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	workID := r.PathValue("id")
	limit, cursor, aerr := parseListQuery(r)
	if aerr != nil {
		s.writeError(w, aerr)
		return
	}
	status, aerr := parseProposalStatus(r.URL.Query().Get("status"))
	if aerr != nil {
		s.writeError(w, aerr)
		return
	}
	order := r.URL.Query().Get("order")
	if order != "" && order != "newest" {
		s.writeError(w, invalidInput(fieldErr("order", work.CodeInvalidInput, "order must be newest when provided")))
		return
	}
	props, next, err := s.svc.ListProposals(r.Context(), workID, status, limit, cursor, order == "newest")
	if s.writeErrorOr(w, err) {
		return
	}
	items := make([]proposalSummary, 0, len(props))
	for _, p := range props {
		items = append(items, summarizeProposal(p))
	}
	s.writeJSON(w, http.StatusOK, listResponse[proposalSummary]{Items: items, NextCursor: next})
}

// parseProposalStatus validates the ?status filter of the proposal
// list. Empty means all statuses.
func parseProposalStatus(raw string) (work.ProposalStatus, *apiError) {
	switch work.ProposalStatus(raw) {
	case "", work.ProposalPending, work.ProposalApplied, work.ProposalRejected, work.ProposalConflicted:
		return work.ProposalStatus(raw), nil
	default:
		return "", invalidInput(fieldErr("status", work.CodeInvalidInput, "status must be pending, applied, rejected or conflicted"))
	}
}

// summarizeProposal builds the list summary of one proposal.
func summarizeProposal(p work.Proposal) proposalSummary {
	sum := proposalSummary{
		ProposalID:     p.ID,
		WorkID:         p.WorkID,
		BaseRevisionID: p.BaseRevisionID,
		Status:         string(p.Status),
		CreatedAt:      formatTime(p.CreatedAt),
	}
	if p.Diff != nil {
		sum.ChangeCount = len(p.Diff.Changes)
		if sum.ChangeCount == 0 {
			sum.ChangeCount = len(p.Diff.ElementOrder)
		}
		sum.Headline = summarizeProposalHeadline(p.Diff.Changes)
	}
	if p.AppliedRevisionID != "" {
		sum.AppliedRevisionID = p.AppliedRevisionID
	}
	if !p.ResolvedAt.IsZero() {
		sum.ResolvedAt = formatTime(p.ResolvedAt)
	}
	return sum
}

// Prefer a newly added page; otherwise name the first resource in the
// deterministic diff. Only short display labels leave the detail view.
func summarizeProposalHeadline(changes []work.ResourceChange) *proposalHeadline {
	if len(changes) == 0 {
		return nil
	}
	lead := changes[0]
	for _, change := range changes {
		if change.Kind == work.KindPage && change.Status == work.ChangeAdded {
			lead = change
			break
		}
	}
	value := lead.After
	if len(value) == 0 {
		value = lead.Before
	}
	var labels struct{ Title, Name, Label, Alt string }
	var label string
	if json.Unmarshal(value, &labels) == nil {
		for _, text := range []string{labels.Title, labels.Name, labels.Label, labels.Alt} {
			if label = strings.TrimSpace(text); label != "" {
				break
			}
		}
	}
	if utf8.RuneCountInString(label) > 80 {
		label = string([]rune(label)[:80]) + "…"
	}
	return &proposalHeadline{Kind: lead.Kind, Status: string(lead.Status), Label: label}
}

// handleProposal serves GET /api/proposals/{id} (the exact durable
// candidate and diff, in any status).
func (s *Server) handleProposal(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	prop, err := s.svc.Proposal(r.Context(), r.PathValue("id"))
	if s.writeErrorOr(w, err) {
		return
	}
	s.writeJSON(w, http.StatusOK, proposalDetail{
		proposalSummary: summarizeProposal(*prop),
		SourceSessionID: prop.SourceSessionID,
		SourceRunID:     prop.SourceRunID,
		RequestID:       prop.RequestID,
		Candidate:       prop.Candidate,
		Operations:      prop.Operations,
		Diff:            prop.Diff,
		Validation:      prop.Validation,
	})
}

// currentHead loads the current head revision ID of a work for error
// context. It returns "" when the head is not known; callers omit
// the context field in that case.
func (s *Server) currentHead(ctx context.Context, workID string) string {
	wk, err := s.svc.Work(ctx, workID)
	if err != nil {
		return ""
	}
	return wk.HeadRevisionID
}

// handleApplyProposal serves POST /api/proposals/{id}/apply
// (explicit approval). The stored candidate is authoritative: the
// body must be empty and no candidate may be supplied. A first
// apply against a stale head commits pending -> conflicted with no
// new revision and returns 409 stale_revision. Replaying an applied
// approval returns its original appliedRevisionId; applying a
// rejected or conflicted proposal returns 409 proposal_terminal.
func (s *Server) handleApplyProposal(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	if !s.guardWrite(w, r) {
		return
	}
	if aerr := s.requireEmptyBody(r); aerr != nil {
		s.writeError(w, aerr)
		return
	}
	proposalID := r.PathValue("id")
	prop, rev, err := s.svc.ApplyProposal(r.Context(), proposalID)
	if err != nil {
		aerr := mapError(err)
		// D7 section 7: a terminal apply includes the proposal
		// identity/status and the current head when known.
		if aerr.code == work.CodeProposalTerminal || aerr.code == work.CodeStaleRevision {
			if aerr.context == nil || aerr.context["currentHeadRevisionId"] == nil {
				var re *work.RepositoryError
				if errors.As(err, &re) && re.WorkID != "" {
					if head := s.currentHead(r.Context(), re.WorkID); head != "" {
						aerr.withContext("currentHeadRevisionId", head)
					}
				}
			}
		}
		s.writeError(w, aerr)
		return
	}
	out := proposalOutcome{ProposalID: prop.ID, Status: string(prop.Status)}
	if rev != nil {
		out.AppliedRevisionID = rev.ID
	} else if prop.AppliedRevisionID != "" {
		out.AppliedRevisionID = prop.AppliedRevisionID
	}
	s.writeJSON(w, http.StatusOK, out)
}

// handleRejectProposal serves POST /api/proposals/{id}/reject
// (explicit rejection). Repeated rejection is idempotent; other
// terminal statuses conflict with 409 proposal_terminal.
func (s *Server) handleRejectProposal(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	if !s.guardWrite(w, r) {
		return
	}
	if aerr := s.requireEmptyBody(r); aerr != nil {
		s.writeError(w, aerr)
		return
	}
	proposalID := r.PathValue("id")
	prop, err := s.svc.RejectProposal(r.Context(), proposalID)
	if err != nil {
		aerr := mapError(err)
		if aerr.code == work.CodeProposalTerminal {
			var re *work.RepositoryError
			if errors.As(err, &re) && re.WorkID != "" {
				if head := s.currentHead(r.Context(), re.WorkID); head != "" {
					aerr.withContext("currentHeadRevisionId", head)
				}
			}
		}
		s.writeError(w, aerr)
		return
	}
	s.writeJSON(w, http.StatusOK, proposalOutcome{ProposalID: prop.ID, Status: string(prop.Status)})
}
