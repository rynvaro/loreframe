package httpapi

import (
	"net/http"

	"github.com/rynvaro/loreframe/internal/assets"
)

type generationRequest struct {
	ID        string
	SessionID *string
	Intent    assets.GenerationIntent
}

func (in *generationRequest) UnmarshalJSON(data []byte) error {
	fields, err := strictFields(data, "generationOperationId", "brief", "constraints", "creatorSessionId", "disableThinking")
	if err != nil {
		return err
	}
	for key, next := range map[string]any{"generationOperationId": &in.ID, "brief": &in.Intent.Brief, "creatorSessionId": &in.SessionID, "disableThinking": &in.Intent.DisableThinking} {
		if _, err := decodeStrictField(fields, key, next); err != nil {
			return err
		}
	}
	constraints, err := strictFields(fields["constraints"], "metadata", "width", "height", "anchorNames")
	if err != nil {
		return err
	}
	if _, err := strictFields(constraints["metadata"], "name", "role", "category", "style", "description", "tags", "aliases"); err != nil {
		return err
	}
	spec := &in.Intent.Constraints
	spec.Metadata, err = parseAssetMetadata(constraints["metadata"])
	if err != nil {
		return err
	}
	for key, next := range map[string]any{"width": &spec.Width, "height": &spec.Height, "anchorNames": &spec.AnchorNames} {
		if _, err := decodeStrictField(constraints, key, next); err != nil {
			return err
		}
	}
	return nil
}

type cancelGenerationRequest struct{}

func (*cancelGenerationRequest) UnmarshalJSON(data []byte) error {
	_, err := strictFields(data)
	return err
}

func (s *Server) generateAsset(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	if !s.guardWrite(w, r) {
		return
	}
	workID, ok := s.assetWork(w, r)
	if !ok {
		return
	}
	var in generationRequest
	if err := s.decodeBody(r, &in); err != nil {
		s.writeError(w, err)
		return
	}
	session := ""
	if in.SessionID != nil {
		if workID == "" || *in.SessionID == "" {
			s.assetError(w, &assets.LibraryError{Code: "invalid_input"})
			return
		}
		session = *in.SessionID
	}
	result, err := s.generator.Generate(r.Context(), workID, session, in.ID, in.Intent)
	if err != nil {
		s.assetError(w, err)
		return
	}
	status := http.StatusOK
	if result.Outcome.State == "pending" && result.Outcome.Attempt == "active" {
		status = http.StatusAccepted
	}
	s.writeJSON(w, status, result)
}

func (s *Server) generationStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	workID, ok := s.assetWork(w, r)
	if !ok {
		return
	}
	result, err := s.generator.Status(r.Context(), workID, r.PathValue("op"))
	if err != nil {
		s.assetError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, result)
}

func (s *Server) cancelGeneration(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	if !s.guardWrite(w, r) {
		return
	}
	workID, ok := s.assetWork(w, r)
	if !ok {
		return
	}
	if err := s.decodeBody(r, &cancelGenerationRequest{}); err != nil {
		s.writeError(w, err)
		return
	}
	result, err := s.generator.Cancel(r.Context(), workID, r.PathValue("op"))
	if err != nil {
		s.assetError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, result)
}

func (s *Server) registerGenerationRoutes() {
	for _, base := range []string{"/api/asset-library", "/api/works/{work}/asset-library"} {
		s.mux.HandleFunc(base+"/generations", s.generateAsset)
		s.mux.HandleFunc(base+"/generations/{op}", s.generationStatus)
		s.mux.HandleFunc(base+"/generations/{op}/cancel", s.cancelGeneration)
	}
}
