package httpapi

import (
	"encoding/json"
	"github.com/rynvaro/loreframe/internal/storydraft"
	"net/http"
)

type draftGenerateBody struct {
	RequestID string `json:"requestId"`
	storydraft.Intent
	ResumeInterrupted bool `json:"resumeInterrupted,omitempty"`
}

func (b *draftGenerateBody) UnmarshalJSON(data []byte) error {
	type plain draftGenerateBody
	if _, err := strictFields(data, "requestId", "expectedVersion", "brief", "includeInitialWorldbook", "resumeInterrupted"); err != nil {
		return err
	}
	return json.Unmarshal(data, (*plain)(b))
}
func (s *Server) registerStoryDraftGenerationRoutes() {
	path := storyDraftPath + "/{draft}/generations"
	s.mux.HandleFunc(path, s.startStoryDraftGeneration)
	s.mux.HandleFunc(path+"/{run}", s.getStoryDraftGeneration)
	s.mux.HandleFunc(path+"/{run}/cancel", s.cancelStoryDraftGeneration)
}
func (s *Server) startStoryDraftGeneration(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	if !s.guardWrite(w, r) {
		return
	}
	var in draftGenerateBody
	if e := s.decodeBody(r, &in); e != nil {
		s.writeError(w, e)
		return
	}
	out, err := s.draftGen.Start(r.Context(), r.PathValue("draft"), in.RequestID, in.Intent, in.ResumeInterrupted)
	if s.writeDraftError(w, err) {
		return
	}
	status := http.StatusOK
	if out.Status == storydraft.Pending {
		status = http.StatusAccepted
	}
	s.writeJSON(w, status, out)
}
func (s *Server) getStoryDraftGeneration(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	out, err := s.draftGen.Read(r.Context(), r.PathValue("draft"), r.PathValue("run"))
	if !s.writeDraftError(w, err) {
		s.writeJSON(w, http.StatusOK, out)
	}
}
func (s *Server) cancelStoryDraftGeneration(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	if !s.guardWrite(w, r) {
		return
	}
	// Cancel has no request DTO: the path already names the exact durable identity.
	if len(r.TransferEncoding) != 0 || r.ContentLength != 0 {
		s.writeError(w, malformed())
		return
	}
	out, err := s.draftGen.Cancel(r.Context(), r.PathValue("draft"), r.PathValue("run"))
	if !s.writeDraftError(w, err) {
		s.writeJSON(w, http.StatusOK, out)
	}
}
