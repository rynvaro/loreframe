package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/rynvaro/loreframe/internal/storydraft"
	"github.com/rynvaro/loreframe/internal/work"
)

const storyDraftPath = "/api/story-drafts"

type draftCreateBody struct {
	RequestID string `json:"requestId"`
}

func (b *draftCreateBody) UnmarshalJSON(data []byte) error {
	type plain draftCreateBody
	if _, err := strictFields(data, "requestId"); err != nil {
		return err
	}
	return json.Unmarshal(data, (*plain)(b))
}

type draftTransitionBody struct {
	RequestID       string `json:"requestId"`
	ExpectedVersion int64  `json:"expectedVersion"`
}

func (b *draftTransitionBody) UnmarshalJSON(data []byte) error {
	type plain draftTransitionBody
	if _, err := strictFields(data, "requestId", "expectedVersion"); err != nil {
		return err
	}
	return json.Unmarshal(data, (*plain)(b))
}

type draftSaveBody struct {
	RequestID       string              `json:"requestId"`
	ExpectedVersion int64               `json:"expectedVersion"`
	Content         *storydraft.Content `json:"content"`
}

func (b *draftSaveBody) UnmarshalJSON(data []byte) error {
	type plain draftSaveBody
	fields, err := strictFields(data, "requestId", "expectedVersion", "content")
	if err != nil {
		return err
	}
	if raw, ok := fields["content"]; ok {
		content, err := strictFields(raw, "brief", "title", "characterName", "characterPersona", "opening", "avatarCatalogId", "initialWorldbook")
		if err != nil {
			return err
		}
		if rawRows, ok := content["initialWorldbook"]; ok {
			if err := checkInitialEntryShape(rawRows); err != nil {
				return err
			}
		}
	}
	return json.Unmarshal(data, (*plain)(b))
}

// checkInitialEntryShape applies the same strict wire rules to nested fields.
func checkInitialEntryShape(data json.RawMessage) error {
	var rows []json.RawMessage
	if err := json.Unmarshal(data, &rows); err != nil {
		return err
	}
	for _, row := range rows {
		fields, err := strictFields(row, "keywords", "content")
		if err != nil {
			return err
		}
		var tokens []json.RawMessage
		if _, err := decodeStrictField(fields, "keywords", &tokens); err != nil {
			return err
		}
		for _, token := range tokens {
			if bytes.Equal(bytes.TrimSpace(token), []byte("null")) {
				return fmt.Errorf("keyword must not be null")
			}
		}
	}
	return nil
}

type draftSummary struct {
	ID        string `json:"draftId"`
	Version   int64  `json:"version"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updatedAt"`
}

func (s *Server) registerStoryDraftRoutes() {
	s.mux.HandleFunc(storyDraftPath, s.handleStoryDrafts)
	s.mux.HandleFunc(storyDraftPath+"/{draft}", s.handleStoryDraft)
	s.mux.HandleFunc(storyDraftPath+"/{draft}/discard", s.storyDraftTransition(false))
	s.mux.HandleFunc(storyDraftPath+"/{draft}/confirm", s.storyDraftTransition(true))
	if s.draftGen != nil {
		s.registerStoryDraftGenerationRoutes()
	}
}

func (s *Server) handleStoryDrafts(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	switch r.Method {
	case http.MethodGet:
		drafts, err := s.drafts.ListDrafts(r.Context())
		if s.writeDraftError(w, err) {
			return
		}
		items := make([]draftSummary, 0, len(drafts))
		for _, d := range drafts {
			items = append(items, draftSummary{d.ID, d.Version, d.Content.Title, formatTime(d.UpdatedAt)})
		}
		s.writeJSON(w, http.StatusOK, struct {
			Items []draftSummary `json:"items"`
		}{items})
	case http.MethodPost:
		if !s.guardWrite(w, r) {
			return
		}
		var in draftCreateBody
		if e := s.decodeBody(r, &in); e != nil {
			s.writeError(w, e)
			return
		}
		result, err := s.drafts.CreateDraft(r.Context(), in.RequestID)
		if !s.writeDraftError(w, err) {
			s.writeJSON(w, http.StatusCreated, result)
		}
	default:
		s.methodNotAllowed(w, r, http.MethodGet, http.MethodPost)
	}
}

func (s *Server) handleStoryDraft(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	id := r.PathValue("draft")
	switch r.Method {
	case http.MethodGet:
		result, err := s.drafts.ReadDraft(r.Context(), id)
		if s.writeDraftError(w, err) {
			return
		}
		if s.draftGen == nil {
			s.writeJSON(w, http.StatusOK, result)
			return
		}
		latest, err := s.draftGen.Latest(r.Context(), id)
		if !s.writeDraftError(w, err) {
			var requestID string
			if latest != nil {
				requestID = latest.RequestID
			}
			s.writeJSON(w, http.StatusOK, struct {
				storydraft.Draft
				LatestGenerationRequestID string `json:"latestGenerationRequestId,omitempty"`
			}{result, requestID})
		}
	case http.MethodPut:
		if !s.guardWrite(w, r) {
			return
		}
		var in draftSaveBody
		if e := s.decodeBody(r, &in); e != nil {
			s.writeError(w, e)
			return
		}
		if in.Content == nil {
			s.writeError(w, invalidInput(fieldErr("content", work.CodeInvalidInput, "content is required")))
			return
		}
		result, err := s.drafts.SaveDraft(r.Context(), id, in.RequestID, in.ExpectedVersion, *in.Content)
		if !s.writeDraftError(w, err) {
			s.writeJSON(w, http.StatusOK, result)
		}
	default:
		s.methodNotAllowed(w, r, http.MethodGet, http.MethodPut)
	}
}

func (s *Server) storyDraftTransition(confirm bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		if r.Method != http.MethodPost {
			s.methodNotAllowed(w, r, http.MethodPost)
			return
		}
		if !s.guardWrite(w, r) {
			return
		}
		var in draftTransitionBody
		if e := s.decodeBody(r, &in); e != nil {
			s.writeError(w, e)
			return
		}
		transition := s.drafts.DiscardDraft
		if confirm {
			transition = s.drafts.ConfirmDraft
		}
		result, err := transition(r.Context(), r.PathValue("draft"), in.RequestID, in.ExpectedVersion)
		if !s.writeDraftError(w, err) {
			if s.draftGen != nil {
				s.draftGen.StopAfterTransition(result.ID)
			}
			s.writeJSON(w, http.StatusOK, result)
		}
	}
}

func (s *Server) writeDraftError(w http.ResponseWriter, err error) bool {
	var d *storydraft.Error
	if !errors.As(err, &d) {
		return s.writeErrorOr(w, err)
	}
	status := http.StatusConflict
	switch d.Code {
	case storydraft.CodeNotFound, storydraft.CodeGenerationMissing:
		status = http.StatusNotFound
	case storydraft.CodeCapacity, storydraft.CodeModelUnavailable:
		status = http.StatusServiceUnavailable
	}
	e := newAPIError(status, d.Code, d.Message)
	if d.CurrentVersion > 0 {
		e.withContext("currentVersion", d.CurrentVersion)
	}
	s.writeError(w, e)
	return true
}
