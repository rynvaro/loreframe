package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/work"
)

const maxAssetMetadata = 16 << 10

func (s *Server) assetError(w http.ResponseWriter, err error) {
	var e *assets.LibraryError
	code := work.CodeStorageFailed
	if errors.As(err, &e) {
		code = e.Code
	}
	status := http.StatusInternalServerError
	switch code {
	case work.CodeInvalidInput, "malformed_request", "asset_cursor_invalid", "generation_thinking_unsupported":
		status = http.StatusBadRequest
	case "asset_not_found", "asset_operation_not_found":
		status = http.StatusNotFound
	case "asset_operation_conflict", "asset_scope_conflict":
		status = http.StatusConflict
	case "request_too_large", "generation_input_too_large":
		status = http.StatusRequestEntityTooLarge
	case "unsupported_media_type":
		status = http.StatusUnsupportedMediaType
	case "generation_unavailable":
		status = http.StatusServiceUnavailable
	case "capacity_exceeded", "generation_attempts_exhausted", "generation_busy", "generation_library_full", "generation_history_full":
		status = http.StatusTooManyRequests
	}
	s.writeError(w, newAPIError(status, code, "asset library request could not be completed"))
}

func (s *Server) handleAssetSearch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	if len(r.URL.RawQuery) > 8192 {
		s.assetError(w, &assets.LibraryError{Code: work.CodeInvalidInput})
		return
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	input := assets.Search{}
	if err != nil {
		s.assetError(w, &assets.LibraryError{Code: work.CodeInvalidInput})
		return
	}
	for key, vals := range values {
		if len(vals) != 1 {
			err = errors.New("repeated parameter")
			break
		}
		v := vals[0]
		switch key {
		case "collection":
			input.Collection = v
		case "q":
			input.Query = strings.TrimSpace(v)
		case "role":
			input.Role = v
		case "category":
			input.Category = v
		case "style":
			input.Style = v
		case "cursor":
			input.Cursor = v
		case "limit":
			input.Limit, err = strconv.Atoi(v)
			if input.Limit < 1 {
				err = errors.New("invalid limit")
			}
		default:
			err = errors.New("unexpected parameter")
		}
		if err != nil {
			break
		}
	}
	if err != nil {
		s.assetError(w, &assets.LibraryError{Code: work.CodeInvalidInput})
		return
	}
	if id := r.PathValue("work"); id != "" {
		story, err := s.svc.Work(r.Context(), id)
		if s.writeErrorOr(w, err) {
			return
		}
		revision, err := s.svc.Revision(r.Context(), story.ID, story.HeadRevisionID)
		if s.writeErrorOr(w, err) {
			return
		}
		input.WorkID, input.RevisionID = story.ID, revision.ID
		input.Referenced = make(map[string]bool, len(revision.Definition.Assets))
		for _, ref := range revision.Definition.Assets {
			input.Referenced[ref.CatalogID] = true
		}
	}
	page, err := s.library.Search(r.Context(), input)
	if err != nil {
		s.assetError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, page)
}

func (s *Server) handleAssetDetail(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	workID, ok := s.assetWork(w, r)
	if !ok {
		return
	}
	detail, err := s.library.Detail(r.Context(), workID, r.PathValue("id"))
	if err != nil {
		s.assetError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, detail)
}

func parseAssetMetadata(data []byte) (assets.Metadata, error) {
	var result assets.Metadata
	if !utf8.Valid(data) {
		return result, errors.New("invalid UTF-8")
	}
	if err := work.CheckDuplicateKeys(data); err != nil {
		return result, err
	}
	fields, err := strictFields(data, "name", "role", "category", "style", "description", "tags", "aliases", "anchors")
	if err != nil {
		return result, err
	}
	for _, key := range []string{"tags", "aliases"} {
		if raw, ok := fields[key]; ok {
			var items []json.RawMessage
			if err := json.Unmarshal(raw, &items); err != nil {
				return result, err
			}
			for _, item := range items {
				if string(item) == "null" {
					return result, errors.New("null list element")
				}
			}
		}
	}
	if raw, ok := fields["anchors"]; ok {
		var anchors map[string]json.RawMessage
		if err := json.Unmarshal(raw, &anchors); err != nil {
			return result, err
		}
		for _, entry := range anchors {
			rect, err := strictFields(entry, "x", "y", "width", "height")
			if err != nil || len(rect) != 4 {
				return result, errors.New("invalid anchor rectangle")
			}
		}
	}
	err = json.Unmarshal(data, &result)
	return result, err
}

func (s *Server) handleAssetUpload(w http.ResponseWriter, r *http.Request) {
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
	select {
	case s.assetUpload <- struct{}{}:
		defer func() { <-s.assetUpload }()
	default:
		s.assetError(w, &assets.LibraryError{Code: "capacity_exceeded"})
		return
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "multipart/form-data" {
		s.assetError(w, &assets.LibraryError{Code: "unsupported_media_type"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, assets.MaxUploadBytes+maxAssetMetadata+(32<<10))
	reader, err := r.MultipartReader()
	fail := func(err error) {
		var size *http.MaxBytesError
		code := "malformed_request"
		if errors.As(err, &size) {
			code = "request_too_large"
		}
		s.assetError(w, &assets.LibraryError{Code: code})
	}
	if err != nil {
		fail(err)
		return
	}
	parts := map[string][]byte{}
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			fail(err)
			return
		}
		name := part.FormName()
		var limit int64
		switch name {
		case "requestId":
			limit = work.MaxIDLength
		case "metadata":
			limit = maxAssetMetadata
		case "image":
			limit = assets.MaxUploadBytes
		}
		if limit == 0 || parts[name] != nil {
			fail(nil)
			return
		}
		data, err := io.ReadAll(io.LimitReader(part, limit+1))
		if err != nil {
			fail(err)
			return
		}
		if len(data) == 0 {
			fail(nil)
			return
		}
		if int64(len(data)) > limit {
			fail(&http.MaxBytesError{Limit: limit})
			return
		}
		parts[name] = data
	}
	if len(parts) != 3 {
		fail(nil)
		return
	}
	meta, err := parseAssetMetadata(parts["metadata"])
	if err != nil {
		fail(err)
		return
	}
	id := string(parts["requestId"])
	detail, err := s.library.RegisterUpload(r.Context(), workID, id, meta, parts["image"])
	if err != nil {
		s.assetError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, assetReceipt{id, detail})
}

type assetReceipt struct {
	RequestID string        `json:"requestId"`
	Asset     assets.Detail `json:"asset"`
}

func (s *Server) assetWork(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("work")
	if id == "" {
		return "", true
	}
	item, err := s.svc.Work(r.Context(), id)
	if s.writeErrorOr(w, err) {
		return "", false
	}
	return item.ID, true
}

func (s *Server) handleStoryAssetImage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	workID, ok := s.assetWork(w, r)
	if !ok {
		return
	}
	detail, data, err := s.library.Read(r.Context(), workID, r.PathValue("id"))
	if err != nil {
		s.assetError(w, err)
		return
	}
	serveCatalogImage(w, detail.MediaType, detail.Digest, data, true)
}

type shareAssetRequest struct {
	RequestID string
}

func (in *shareAssetRequest) UnmarshalJSON(data []byte) error {
	fields, err := strictFields(data, "requestId")
	if err != nil {
		return err
	}
	_, err = decodeStrictField(fields, "requestId", &in.RequestID)
	return err
}

func (s *Server) handleAssetShare(w http.ResponseWriter, r *http.Request) {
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
	var input shareAssetRequest
	if err := s.decodeBody(r, &input); err != nil {
		s.writeError(w, err)
		return
	}
	detail, err := s.library.Share(r.Context(), workID, r.PathValue("id"), input.RequestID)
	if err != nil {
		s.assetError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, assetReceipt{input.RequestID, detail})
}
