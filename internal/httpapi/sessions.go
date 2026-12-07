package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/rynvaro/loreframe/internal/agent"
	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/player"
	"github.com/rynvaro/loreframe/internal/storydraft"
	"github.com/rynvaro/loreframe/internal/work"
)

// This file implements the D7 session routes (section 6) and the
// single-service static UI serving (section 10). Handlers validate
// the envelope, delegate to the player Service and the creator
// session manager, and map errors in their call context. They never
// run SQL and never call the model directly.
//
// Wire DTOs are frozen here (section 7): field names and shapes are
// the contract T12/T13 build against; changing them needs a
// reviewed design update. Timestamps are RFC 3339 Nano in UTC.

// maxStaticFileBytes bounds one served UI file (16 MiB). The built
// frontend is a few hundred KiB; anything larger is not a build
// output and fails closed instead of being served.
const maxStaticFileBytes = 16 << 20

// MaxTracePageBytes bounds one encoded traces page. The retained
// set holds up to 8 MiB of request bodies (32 traces at 256 KiB
// each), so an unbounded list would exceed the 2 MiB response cap.
// One request entry is at most 256 KiB of body plus ~200 B of
// metadata, so a 1 MiB page always carries at least one entry and
// stays under the cap together with the bounded turn metadata.
const MaxTracePageBytes = 1 << 20

// DefaultTraceLimit is the page size when the caller does not
// specify one; MaxTraceLimit is the largest page size a caller may
// request.
const (
	DefaultTraceLimit = 20
	MaxTraceLimit     = 100
)

// staticContentTypes pins the content types of the built frontend's
// extensions, so serving does not depend on the host's mime database
// (a missing /etc/mime.types must not turn the UI into downloads).
var staticContentTypes = map[string]string{
	".html":  "text/html; charset=utf-8",
	".js":    "text/javascript; charset=utf-8",
	".mjs":   "text/javascript; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".json":  "application/json",
	".svg":   "image/svg+xml",
	".png":   "image/png",
	".jpg":   "image/jpeg",
	".jpeg":  "image/jpeg",
	".webp":  "image/webp",
	".ico":   "image/x-icon",
	".woff":  "font/woff",
	".woff2": "font/woff2",
	".map":   "application/json",
}

// ServerOptions carries the optional session services and UI wiring
// for a Server. Player, Creators and Traces may be nil: the session
// routes then fail fast with 500 execution_failed instead of
// serving a half-wired session API. WebDir names the built frontend
// directory (web/dist); an empty or absent directory disables the
// UI while the API keeps working. DebugTrace must match the
// Runtime's DebugTrace flag: it reports whether provider request
// bodies were captured for the traces route.
type ServerOptions struct {
	Player          *player.Service
	Creators        *agent.CreatorSessions
	Traces          *agent.TraceStore
	DebugTrace      bool
	WebDir          string
	Library         *assets.Library
	Generator       *assets.Generator
	Drafts          storydraft.Repository
	DraftGeneration *storydraft.GenerationService
}

// NewServerWithOptions builds a Server with the session services
// and UI wiring. WebDir is stored only when it names an existing
// directory; otherwise the UI is disabled.
func NewServerWithOptions(svc *work.WorkService, catalog *assets.Catalog, db *sql.DB, allowedHosts []string, opts ServerOptions) *Server {
	hosts := make(map[string]bool, len(allowedHosts))
	for _, h := range allowedHosts {
		hosts[h] = true
	}
	webDir := ""
	if opts.WebDir != "" {
		if info, err := os.Stat(opts.WebDir); err == nil && info.IsDir() {
			webDir = opts.WebDir
		}
	}
	s := &Server{
		svc:              svc,
		drafts:           opts.Drafts,
		draftGen:         opts.DraftGeneration,
		catalog:          catalog,
		library:          opts.Library,
		generator:        opts.Generator,
		assetUpload:      make(chan struct{}, 2),
		creatorActivity:  make(chan struct{}, 16),
		db:               db,
		allowedHosts:     hosts,
		maxResponseBytes: MaxHTTPResponseBytes,
		mux:              http.NewServeMux(),
		playerSvc:        opts.Player,
		creators:         opts.Creators,
		traces:           opts.Traces,
		debugTrace:       opts.DebugTrace,
		webDir:           webDir,
	}
	s.routes()
	return s
}

// WebEnabled reports whether the built UI is served from this
// server (the configured directory exists). The API works either
// way.
func (s *Server) WebEnabled() bool {
	return s.webDir != ""
}

// registerSessionRoutes registers the D7 session routes. It is
// called from routes(); the handlers check for nil services.
func (s *Server) registerSessionRoutes() {
	s.mux.HandleFunc("/api/works/{id}/creator-sessions", s.handleCreatorSessions)
	s.mux.HandleFunc("/api/creator-sessions/{id}", s.handleCreatorSession)
	s.mux.HandleFunc("/api/creator-sessions/{id}/messages", s.handleCreatorMessages)
	s.mux.HandleFunc("/api/creator-sessions/{id}/activity", s.handleCreatorActivity)
	s.mux.HandleFunc("/api/play-sessions", s.handlePlaySessions)
	s.mux.HandleFunc("/api/play-sessions/{id}", s.handlePlaySession)
	s.mux.HandleFunc("/api/play-sessions/{id}/actions", s.handlePlayActions)
	s.mux.HandleFunc("/api/play-sessions/{id}/messages", s.handlePlayMessages)
	s.mux.HandleFunc("/api/play-sessions/{id}/feed", s.handlePlayFeed)
	s.mux.HandleFunc("/api/play-sessions/{id}/traces", s.handlePlayTraces)
}

// creatorSessionResponse is one creator session (D7 section 7).
// Pending reports a retained uncertain Run awaiting finalization;
// PendingRunID names it.
type creatorSessionResponse struct {
	SessionID    string `json:"sessionId"`
	WorkID       string `json:"workId"`
	Attempts     int    `json:"attempts"`
	Pending      bool   `json:"pending"`
	PendingRunID string `json:"pendingRunId,omitempty"`
	CreatedAt    string `json:"createdAt"`
	LastActivity string `json:"lastActivityAt"`
}

func summarizeCreatorSession(info *agent.CreatorSessionInfo) creatorSessionResponse {
	return creatorSessionResponse{
		SessionID:    info.SessionID,
		WorkID:       info.WorkID,
		Attempts:     info.Attempts,
		Pending:      info.Pending,
		PendingRunID: info.PendingRunID,
		CreatedAt:    formatTime(info.CreatedAt),
		LastActivity: formatTime(info.LastActivity),
	}
}

// creatorMessageRequest is POST /api/creator-sessions/{id}/messages
// (D7 section 7). Selection is optional and names the authored
// resource the message is about.
type creatorMessageRequest struct {
	RequestID      string                 `json:"requestId"`
	BaseRevisionID string                 `json:"baseRevisionId"`
	Input          string                 `json:"input"`
	Selection      *work.CreatorSelection `json:"selection,omitempty"`
}

// UnmarshalJSON strictly decodes a creator message envelope: keys
// must match exactly (case-sensitive); unknown or null fields are
// rejected. Selection decodes through the work type's strict shape.
func (in *creatorMessageRequest) UnmarshalJSON(data []byte) error {
	fields, err := strictFields(data, "requestId", "baseRevisionId", "input", "selection")
	if err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "requestId", &in.RequestID); err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "baseRevisionId", &in.BaseRevisionID); err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "input", &in.Input); err != nil {
		return err
	}
	if raw, present := fields["selection"]; present {
		if _, err := strictFields(raw, "kind", "id", "parentPageId", "answerRunId"); err != nil {
			return err
		}
		if _, err := decodeStrictField(fields, "selection", &in.Selection); err != nil {
			return err
		}
	}
	return nil
}

// validate checks the envelope fields. Semantic validation (base
// against the current head, selection against the base revision)
// stays with the creator service.
func (in *creatorMessageRequest) validate() *apiError {
	var details []work.FieldError
	if in.RequestID == "" {
		details = append(details, fieldErr("requestId", work.CodeInvalidInput, "requestId is required"))
	} else if len(in.RequestID) > work.MaxRequestIDLength {
		details = append(details, fieldErr("requestId", work.CodeInvalidInput, "requestId is over the length limit"))
	}
	if in.BaseRevisionID == "" {
		details = append(details, fieldErr("baseRevisionId", work.CodeInvalidInput, "baseRevisionId is required"))
	}
	if in.Input == "" {
		details = append(details, fieldErr("input", work.CodeInvalidInput, "input is required"))
	}
	if len(details) > 0 {
		return invalidInput(details...)
	}
	return nil
}

// runRefResponse is the wire form of a Run identity (D7 section 7).
type runRefResponse struct {
	SessionID string `json:"sessionId"`
	RunID     string `json:"runId"`
}

// creatorMessageResponse is one creator message outcome (D7 section
// 7). Reply is the Run's final text; it is omitted on a durable
// replay, where the original text is not retained. ProposalID and
// ProposalStatus are set only for proposal_saved. Diagnostic is the
// safe reason for no_valid_candidate.
type creatorMessageResponse struct {
	RunRef         runRefResponse             `json:"runRef"`
	RunStatus      string                     `json:"runStatus"`
	Outcome        string                     `json:"outcome"`
	Reply          string                     `json:"reply,omitempty"`
	ProposalID     string                     `json:"proposalId,omitempty"`
	ProposalStatus string                     `json:"proposalStatus,omitempty"`
	Diagnostic     string                     `json:"diagnostic,omitempty"`
	AssetChoices   []agent.CreatorAssetChoice `json:"assetChoices,omitempty"`
}

func summarizeCreatorOutcome(out *agent.CreatorOutcome) creatorMessageResponse {
	res := creatorMessageResponse{
		RunRef:       runRefResponse{SessionID: out.Ref.SessionID, RunID: out.Ref.RunID},
		RunStatus:    string(out.RunStatus),
		Outcome:      string(out.Kind),
		Reply:        out.Reply,
		Diagnostic:   out.Diagnostic,
		AssetChoices: out.AssetChoices,
	}
	if out.Proposal != nil {
		res.ProposalID = out.Proposal.ID
		res.ProposalStatus = string(out.Proposal.Status)
	}
	return res
}

// createPlaySessionRequest is POST /api/play-sessions (D7 section 7).
type createPlaySessionRequest struct {
	RequestID  string `json:"requestId"`
	WorkID     string `json:"workId"`
	RevisionID string `json:"revisionId"`
}

// UnmarshalJSON strictly decodes a play session creation envelope:
// keys must match exactly (case-sensitive); unknown or null fields
// are rejected.
func (in *createPlaySessionRequest) UnmarshalJSON(data []byte) error {
	fields, err := strictFields(data, "requestId", "workId", "revisionId")
	if err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "requestId", &in.RequestID); err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "workId", &in.WorkID); err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "revisionId", &in.RevisionID); err != nil {
		return err
	}
	return nil
}

// validate checks the envelope fields.
func (in *createPlaySessionRequest) validate() *apiError {
	var details []work.FieldError
	if in.RequestID == "" {
		details = append(details, fieldErr("requestId", work.CodeInvalidInput, "requestId is required"))
	} else if len(in.RequestID) > work.MaxRequestIDLength {
		details = append(details, fieldErr("requestId", work.CodeInvalidInput, "requestId is over the length limit"))
	}
	if in.WorkID == "" {
		details = append(details, fieldErr("workId", work.CodeInvalidInput, "workId is required"))
	}
	if in.RevisionID == "" {
		details = append(details, fieldErr("revisionId", work.CodeInvalidInput, "revisionId is required"))
	}
	if len(details) > 0 {
		return invalidInput(details...)
	}
	return nil
}

// playActionRequest is POST /api/play-sessions/{id}/actions (D7
// section 7). The client never chooses the action binding or the
// effects: the server resolves both from the pinned definition.
type playActionRequest struct {
	RequestID             string `json:"requestId"`
	PageID                string `json:"pageId"`
	ElementID             string `json:"elementId"`
	ExpectedStateSequence int64  `json:"expectedStateSequence"`
}

// UnmarshalJSON strictly decodes an action envelope: keys must match
// exactly (case-sensitive); unknown or null fields are rejected.
// expectedStateSequence is required (D7 section 7): an explicit
// zero is a valid optimistic sequence, but an absent field must not
// silently become zero and admit an action at the initial state.
func (in *playActionRequest) UnmarshalJSON(data []byte) error {
	fields, err := strictFields(data, "requestId", "pageId", "elementId", "expectedStateSequence")
	if err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "requestId", &in.RequestID); err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "pageId", &in.PageID); err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "elementId", &in.ElementID); err != nil {
		return err
	}
	present, err := decodeStrictField(fields, "expectedStateSequence", &in.ExpectedStateSequence)
	if err != nil {
		return err
	}
	if !present {
		return fmt.Errorf("field %q is required", "expectedStateSequence")
	}
	return nil
}

// validate checks the envelope fields.
func (in *playActionRequest) validate() *apiError {
	var details []work.FieldError
	if in.RequestID == "" {
		details = append(details, fieldErr("requestId", work.CodeInvalidInput, "requestId is required"))
	} else if len(in.RequestID) > work.MaxRequestIDLength {
		details = append(details, fieldErr("requestId", work.CodeInvalidInput, "requestId is over the length limit"))
	}
	if in.PageID == "" {
		details = append(details, fieldErr("pageId", work.CodeInvalidInput, "pageId is required"))
	}
	if in.ElementID == "" {
		details = append(details, fieldErr("elementId", work.CodeInvalidInput, "elementId is required"))
	}
	if in.ExpectedStateSequence < 0 {
		details = append(details, fieldErr("expectedStateSequence", work.CodeInvalidInput, "expectedStateSequence must not be negative"))
	}
	if len(details) > 0 {
		return invalidInput(details...)
	}
	return nil
}

// playMessageRequest is POST /api/play-sessions/{id}/messages (D7
// section 7).
type playMessageRequest struct {
	RequestID             string `json:"requestId"`
	ExpectedStateSequence int64  `json:"expectedStateSequence"`
	Input                 string `json:"input"`
}

// UnmarshalJSON strictly decodes a player message envelope: keys
// must match exactly (case-sensitive); unknown or null fields are
// rejected. expectedStateSequence is required (D7 section 7): an
// explicit zero is a valid optimistic sequence, but an absent field
// must not silently become zero and admit a turn at the initial
// state.
func (in *playMessageRequest) UnmarshalJSON(data []byte) error {
	fields, err := strictFields(data, "requestId", "expectedStateSequence", "input")
	if err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "requestId", &in.RequestID); err != nil {
		return err
	}
	present, err := decodeStrictField(fields, "expectedStateSequence", &in.ExpectedStateSequence)
	if err != nil {
		return err
	}
	if !present {
		return fmt.Errorf("field %q is required", "expectedStateSequence")
	}
	if _, err := decodeStrictField(fields, "input", &in.Input); err != nil {
		return err
	}
	return nil
}

// validate checks the envelope fields.
func (in *playMessageRequest) validate() *apiError {
	var details []work.FieldError
	if in.RequestID == "" {
		details = append(details, fieldErr("requestId", work.CodeInvalidInput, "requestId is required"))
	} else if len(in.RequestID) > work.MaxRequestIDLength {
		details = append(details, fieldErr("requestId", work.CodeInvalidInput, "requestId is over the length limit"))
	}
	if in.Input == "" {
		details = append(details, fieldErr("input", work.CodeInvalidInput, "input is required"))
	}
	if in.ExpectedStateSequence < 0 {
		details = append(details, fieldErr("expectedStateSequence", work.CodeInvalidInput, "expectedStateSequence must not be negative"))
	}
	if len(details) > 0 {
		return invalidInput(details...)
	}
	return nil
}

// playMessageResponse is one player message outcome (D7 section 7):
// the committed reply with its Run correlation, the state sequence
// the turn was admitted at, and the trace reference (the Run ID the
// turn trace is keyed by). Replayed reports a recorded outcome
// replayed for an identical retry.
type playMessageResponse struct {
	Reply         playReply `json:"reply"`
	RunID         string    `json:"runId,omitempty"`
	Replayed      bool      `json:"replayed"`
	StateSequence int64     `json:"stateSequence"`
	TraceRef      string    `json:"traceRef,omitempty"`
}

// playReply is the committed dialogue reply: display text only.
type playReply struct {
	Text  string `json:"text"`
	RunID string `json:"runId,omitempty"`
}

// traceResponse is GET /api/play-sessions/{id}/traces. Turns are the
// bounded turn correlation records (IDs and fixed reason strings
// only, always exposed). Requests are the captured provider request
// bodies: they exist only when debug tracing is on, and each body is
// the redacted inspection copy; DebugTraceEnabled reports why the
// list is empty when tracing is off. No transcript, tool secret or
// raw provider text is ever included.
type traceResponse struct {
	SessionID         string         `json:"sessionId"`
	DebugTraceEnabled bool           `json:"debugTraceEnabled"`
	Turns             []turnTrace    `json:"turns"`
	Requests          []requestTrace `json:"requests"`
	// NextCursor is the offset to pass for the next page of
	// requests, or empty when this page is the last. Only the
	// requests list is paged: turns are bounded metadata (at most
	// 32) and are returned whole on every page.
	NextCursor string `json:"nextCursor,omitempty"`
}

// turnTrace is one dialogue turn correlation record.
type turnTrace struct {
	SessionID   string        `json:"sessionId"`
	RunID       string        `json:"runId"`
	RevisionID  string        `json:"revisionId"`
	Sequence    int64         `json:"sequence"`
	MatchedIDs  []string      `json:"matchedIds"`
	Reasons     []matchReason `json:"reasons"`
	ReasonTotal int           `json:"reasonTotal"`
}

// matchReason is one worldbook match reason: the entry ID, whether
// it matched, and the fixed reason string.
type matchReason struct {
	ID      string `json:"id"`
	Matched bool   `json:"matched"`
	Reason  string `json:"reason"`
}

// requestTrace is one captured provider attempt. RequestBody is the
// redacted outgoing request body as JSON, present only when debug
// tracing is on and the body was captured; Unavailable reports that
// the body could not be captured (or could not be carried on the
// wire) without hiding the attempt.
type requestTrace struct {
	RunID       string          `json:"runId"`
	Invocation  int             `json:"invocation"`
	CapturedAt  string          `json:"capturedAt"`
	StatusCode  int             `json:"statusCode"`
	Failed      bool            `json:"failed"`
	Unavailable bool            `json:"unavailable"`
	RequestBody json.RawMessage `json:"requestBody,omitempty"`
}

// createCreatorSessionRequest is POST /api/works/{id}/creator-sessions
// (D7 section 7). The request ID is required: it keys the bounded
// process-local creation retry record (D7 section 4), so an
// identical retry returns the original session instead of creating
// a fresh one.
type createCreatorSessionRequest struct {
	RequestID string `json:"requestId"`
}

// UnmarshalJSON strictly decodes a creator session creation
// envelope: keys must match exactly (case-sensitive); unknown or
// null fields are rejected.
func (in *createCreatorSessionRequest) UnmarshalJSON(data []byte) error {
	fields, err := strictFields(data, "requestId")
	if err != nil {
		return err
	}
	if _, err := decodeStrictField(fields, "requestId", &in.RequestID); err != nil {
		return err
	}
	return nil
}

// validate checks the envelope fields.
func (in *createCreatorSessionRequest) validate() *apiError {
	var details []work.FieldError
	if in.RequestID == "" {
		details = append(details, fieldErr("requestId", work.CodeInvalidInput, "requestId is required"))
	} else if len(in.RequestID) > work.MaxRequestIDLength {
		details = append(details, fieldErr("requestId", work.CodeInvalidInput, "requestId is over the length limit"))
	}
	if len(details) > 0 {
		return invalidInput(details...)
	}
	return nil
}

// handleCreatorSessions serves POST /api/works/{id}/creator-sessions
// (create a creator session for a work). An identical requestId
// replays the original session; the same ID with a different work
// conflicts; a retry after the session closed reports
// session_closed instead of resurrecting it.
func (s *Server) handleCreatorSessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	if !s.guardWrite(w, r) {
		return
	}
	var in createCreatorSessionRequest
	if aerr := s.decodeBody(r, &in); aerr != nil {
		s.writeError(w, aerr)
		return
	}
	if aerr := in.validate(); aerr != nil {
		s.writeError(w, aerr)
		return
	}
	if s.creators == nil {
		s.writeError(w, newAPIError(http.StatusInternalServerError, player.CodeExecutionFailed, "creator sessions are not configured"))
		return
	}
	workID := r.PathValue("id")
	id, err := s.creators.Create(r.Context(), workID, in.RequestID)
	if s.writeErrorOr(w, err) {
		return
	}
	info, err := s.creators.Get(id)
	if s.writeErrorOr(w, err) {
		return
	}
	s.writeJSON(w, http.StatusCreated, summarizeCreatorSession(info))
}

// handleCreatorSession serves GET /api/creator-sessions/{id} (read
// one creator session) and DELETE (close it, 204 on success).
func (s *Server) handleCreatorSession(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.getCreatorSession(w, r)
	case http.MethodDelete:
		if !s.guardWrite(w, r) {
			return
		}
		s.deleteCreatorSession(w, r)
	default:
		s.methodNotAllowed(w, r, http.MethodGet, http.MethodDelete)
	}
}

func (s *Server) getCreatorSession(w http.ResponseWriter, r *http.Request) {
	if s.creators == nil {
		s.writeError(w, newAPIError(http.StatusInternalServerError, player.CodeExecutionFailed, "creator sessions are not configured"))
		return
	}
	info, err := s.creators.Get(r.PathValue("id"))
	if s.writeErrorOr(w, err) {
		return
	}
	s.writeJSON(w, http.StatusOK, summarizeCreatorSession(info))
}

func (s *Server) deleteCreatorSession(w http.ResponseWriter, r *http.Request) {
	if s.creators == nil {
		s.writeError(w, newAPIError(http.StatusInternalServerError, player.CodeExecutionFailed, "creator sessions are not configured"))
		return
	}
	if err := s.creators.Close(r.Context(), r.PathValue("id")); s.writeErrorOr(w, err) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleCreatorMessages serves POST
// /api/creator-sessions/{id}/messages (one creator message). The
// work ID comes from the session: a message for another work is
// rejected by the manager before any model call.
func (s *Server) handleCreatorMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	if !s.guardWrite(w, r) {
		return
	}
	var in creatorMessageRequest
	if aerr := s.decodeBody(r, &in); aerr != nil {
		s.writeError(w, aerr)
		return
	}
	if aerr := in.validate(); aerr != nil {
		s.writeError(w, aerr)
		return
	}
	if s.creators == nil {
		s.writeError(w, newAPIError(http.StatusInternalServerError, player.CodeExecutionFailed, "creator sessions are not configured"))
		return
	}
	id := r.PathValue("id")
	workID, err := s.creatorWorkID(r.Context(), id, in.BaseRevisionID)
	if s.writeErrorOr(w, err) {
		return
	}
	out, err := s.creators.SendMessage(r.Context(), id, agent.CreatorMessageInput{
		WorkID:         workID,
		BaseRevisionID: in.BaseRevisionID,
		RequestID:      in.RequestID,
		Input:          in.Input,
		Selection:      in.Selection,
	})
	if s.writeErrorOr(w, err) {
		return
	}
	if out.Kind == agent.CreatorOutcomeNoValidCandidate {
		// D7 section 7: a completed Run whose final proposal
		// attempt failed is a 422 error with the known
		// runRef/runStatus, not a 200 outcome. The diagnostic
		// is the safe reason; the reply stays out of the error
		// envelope.
		msg := out.Diagnostic
		if msg == "" {
			msg = "no valid proposal candidate"
		}
		aerr := newAPIError(http.StatusUnprocessableEntity, "no_valid_candidate", msg)
		aerr.withContext("runRef", map[string]any{"sessionId": out.Ref.SessionID, "runId": out.Ref.RunID})
		if out.RunStatus != "" {
			aerr.withContext("runStatus", string(out.RunStatus))
		}
		s.writeError(w, aerr)
		return
	}
	s.writeJSON(w, http.StatusOK, summarizeCreatorOutcome(out))
}

// creatorWorkID resolves the work a creator message belongs to. A
// live session names it; a missing session resolves it from the
// base revision, so the manager's durable proposal replay can verify
// its fingerprint (D7 section 4: the replay is checked before a
// missing session is rejected). Only a genuinely missing revision
// reports session_not_found: a storage failure reports
// storage_failed, and a cancelled context returns the caller's
// cancellation, so neither is mistaken for a missing session.
func (s *Server) creatorWorkID(ctx context.Context, sessionID, baseRevisionID string) (string, error) {
	info, err := s.creators.Get(sessionID)
	if err == nil {
		return info.WorkID, nil
	}
	if !isCreatorCode(err, "session_not_found") {
		return "", err
	}
	rev, rerr := s.svc.RevisionByID(ctx, baseRevisionID)
	if rerr != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var re *work.RepositoryError
		if errors.As(rerr, &re) {
			switch re.Code {
			case work.CodeRevisionNotFound, work.CodeWorkNotFound:
				return "", &agent.CreatorError{Code: "session_not_found", Message: "creator session does not exist"}
			case work.CodeStorageFailed:
				return "", &agent.CreatorError{Code: work.CodeStorageFailed, Message: "creator session cannot be resolved"}
			}
		}
		// Any other durable failure is a storage failure, not a
		// missing revision: fail closed rather than invent a
		// missing session.
		return "", &agent.CreatorError{Code: work.CodeStorageFailed, Message: "creator session cannot be resolved"}
	}
	return rev.WorkID, nil
}

// handlePlaySessions serves POST /api/play-sessions (create a play
// session). An identical requestId replays the original session;
// the same ID with a different work or revision conflicts.
func (s *Server) handlePlaySessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	if !s.guardWrite(w, r) {
		return
	}
	var in createPlaySessionRequest
	if aerr := s.decodeBody(r, &in); aerr != nil {
		s.writeError(w, aerr)
		return
	}
	if aerr := in.validate(); aerr != nil {
		s.writeError(w, aerr)
		return
	}
	if s.playerSvc == nil {
		s.writeError(w, newAPIError(http.StatusInternalServerError, player.CodeExecutionFailed, "play sessions are not configured"))
		return
	}
	res, err := s.playerSvc.Start(r.Context(), player.StartRequest{
		WorkID:     in.WorkID,
		RevisionID: in.RevisionID,
		RequestID:  in.RequestID,
	})
	if s.writeErrorOr(w, err) {
		return
	}
	s.writeJSON(w, http.StatusCreated, res)
}

// handlePlaySession serves GET /api/play-sessions/{id} (the
// committed snapshot) and DELETE (close it, 204 on success).
func (s *Server) handlePlaySession(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.getPlaySession(w, r)
	case http.MethodDelete:
		if !s.guardWrite(w, r) {
			return
		}
		s.deletePlaySession(w, r)
	default:
		s.methodNotAllowed(w, r, http.MethodGet, http.MethodDelete)
	}
}

func (s *Server) getPlaySession(w http.ResponseWriter, r *http.Request) {
	if s.playerSvc == nil {
		s.writeError(w, newAPIError(http.StatusInternalServerError, player.CodeExecutionFailed, "play sessions are not configured"))
		return
	}
	snap, err := s.playerSvc.Inspect(r.Context(), r.PathValue("id"))
	if s.writeErrorOr(w, err) {
		return
	}
	s.writeJSON(w, http.StatusOK, snap)
}

func (s *Server) deletePlaySession(w http.ResponseWriter, r *http.Request) {
	if s.playerSvc == nil {
		s.writeError(w, newAPIError(http.StatusInternalServerError, player.CodeExecutionFailed, "play sessions are not configured"))
		return
	}
	if err := s.playerSvc.Close(r.Context(), r.PathValue("id")); s.writeErrorOr(w, err) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handlePlayActions serves POST /api/play-sessions/{id}/actions
// (one element activation).
func (s *Server) handlePlayActions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	if !s.guardWrite(w, r) {
		return
	}
	var in playActionRequest
	if aerr := s.decodeBody(r, &in); aerr != nil {
		s.writeError(w, aerr)
		return
	}
	if aerr := in.validate(); aerr != nil {
		s.writeError(w, aerr)
		return
	}
	if s.playerSvc == nil {
		s.writeError(w, newAPIError(http.StatusInternalServerError, player.CodeExecutionFailed, "play sessions are not configured"))
		return
	}
	res, err := s.playerSvc.Activate(r.Context(), r.PathValue("id"), player.ActivateRequest{
		PageID:                in.PageID,
		ElementID:             in.ElementID,
		ExpectedStateSequence: in.ExpectedStateSequence,
		RequestID:             in.RequestID,
	})
	if s.writeErrorOr(w, err) {
		return
	}
	s.writeJSON(w, http.StatusOK, res)
}

// handlePlayMessages serves POST /api/play-sessions/{id}/messages
// (one player message on a chat page).
func (s *Server) handlePlayMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	if !s.guardWrite(w, r) {
		return
	}
	var in playMessageRequest
	if aerr := s.decodeBody(r, &in); aerr != nil {
		s.writeError(w, aerr)
		return
	}
	if aerr := in.validate(); aerr != nil {
		s.writeError(w, aerr)
		return
	}
	if s.playerSvc == nil {
		s.writeError(w, newAPIError(http.StatusInternalServerError, player.CodeExecutionFailed, "play sessions are not configured"))
		return
	}
	res, err := s.playerSvc.SendMessage(r.Context(), r.PathValue("id"), player.SendMessageRequest{
		RequestID:             in.RequestID,
		ExpectedStateSequence: in.ExpectedStateSequence,
		Input:                 in.Input,
	})
	if s.writeErrorOr(w, err) {
		return
	}
	out := playMessageResponse{
		RunID:    res.RunID,
		Replayed: res.Replayed,
		TraceRef: res.RunID,
	}
	if res.Reply != nil {
		out.Reply = playReply{Text: res.Reply.Text, RunID: res.Reply.RunID}
	}
	if res.Snapshot != nil {
		out.StateSequence = res.Snapshot.StateSequence
	}
	s.writeJSON(w, http.StatusOK, out)
}

// handlePlayFeed serves GET /api/play-sessions/{id}/feed (one
// bounded page of committed feed entries, in committed order).
func (s *Server) handlePlayFeed(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	if s.playerSvc == nil {
		s.writeError(w, newAPIError(http.StatusInternalServerError, player.CodeExecutionFailed, "play sessions are not configured"))
		return
	}
	limit, cursor, aerr := parseListQuery(r)
	if aerr != nil {
		s.writeError(w, aerr)
		return
	}
	page, err := s.playerSvc.Feed(r.Context(), r.PathValue("id"), limit, cursor)
	if s.writeErrorOr(w, err) {
		return
	}
	s.writeJSON(w, http.StatusOK, page)
}

// handlePlayTraces serves GET /api/play-sessions/{id}/traces (the
// retained dialogue turn traces and, when debug tracing is on, the
// captured provider request bodies). Traces are keyed by the
// dialogue session identity, so the play session is resolved to it
// first; a missing play session reports session_not_found, and a
// fenced uncertain session reports outcome_unavailable like any
// other read.
func (s *Server) handlePlayTraces(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	if s.playerSvc == nil || s.traces == nil {
		s.writeError(w, newAPIError(http.StatusInternalServerError, player.CodeExecutionFailed, "traces are not configured"))
		return
	}
	limit, cursor, aerr := parseListQuery(r)
	if aerr != nil {
		s.writeError(w, aerr)
		return
	}
	if limit <= 0 {
		limit = DefaultTraceLimit
	}
	if limit > MaxTraceLimit {
		limit = MaxTraceLimit
	}
	offset := 0
	if cursor != "" {
		n, err := strconv.Atoi(cursor)
		if err != nil || n < 0 {
			s.writeError(w, invalidInput(fieldErr("cursor", work.CodeInvalidInput, "cursor must be a non-negative offset")))
			return
		}
		offset = n
	}
	snap, err := s.playerSvc.Inspect(r.Context(), r.PathValue("id"))
	if s.writeErrorOr(w, err) {
		return
	}
	dialogueID := snap.DialogueSessionID
	res := traceResponse{
		SessionID:         r.PathValue("id"),
		DebugTraceEnabled: s.debugTrace,
		Turns:             []turnTrace{},
		Requests:          []requestTrace{},
	}
	for _, turn := range s.traces.ListTurns(dialogueID) {
		tt := turnTrace{
			SessionID:   turn.SessionID,
			RunID:       turn.RunID,
			RevisionID:  turn.RevisionID,
			Sequence:    turn.Sequence,
			MatchedIDs:  turn.MatchedIDs,
			ReasonTotal: turn.ReasonTotal,
		}
		for _, reason := range turn.Reasons {
			tt.Reasons = append(tt.Reasons, matchReason{ID: reason.ID, Matched: reason.Matched, Reason: reason.Reason})
		}
		if tt.Reasons == nil {
			tt.Reasons = []matchReason{}
		}
		if tt.MatchedIDs == nil {
			tt.MatchedIDs = []string{}
		}
		res.Turns = append(res.Turns, tt)
	}
	for _, trace := range s.traces.List(dialogueID) {
		rt := requestTrace{
			RunID:       trace.RunID,
			Invocation:  trace.Invocation,
			CapturedAt:  formatTime(trace.CapturedAt),
			StatusCode:  trace.StatusCode,
			Failed:      trace.Failed,
			Unavailable: trace.Unavailable,
		}
		// Provider request bodies are exposed only when debug
		// tracing is on. A body that is not valid JSON cannot be
		// carried on the wire: it is reported unavailable rather
		// than emitted raw.
		if s.debugTrace && !trace.Unavailable && trace.RequestBody != nil && json.Valid(trace.RequestBody) {
			rt.RequestBody = json.RawMessage(trace.RequestBody)
		} else if trace.RequestBody != nil {
			rt.Unavailable = true
		}
		res.Requests = append(res.Requests, rt)
	}
	// Page the requests list by offset and by encoded byte
	// budget: the retained set holds up to 8 MiB, so an unbounded
	// list would exceed the response cap. Turns are bounded
	// metadata (at most 32) and are returned whole on every page.
	// A page always carries at least one request even when that
	// request alone exceeds the budget (a single retained request
	// is never dropped); one request is at most 256 KiB of body
	// plus metadata, so the page stays under the cap.
	all := res.Requests
	res.Requests = []requestTrace{}
	bytes := 0
	end := offset
	for end < len(all) && end-offset < limit {
		raw, err := json.Marshal(all[end])
		if err != nil {
			s.writeError(w, newAPIError(http.StatusInternalServerError, work.CodeStorageFailed, "trace cannot be serialized"))
			return
		}
		if end > offset && bytes+len(raw)+1 > MaxTracePageBytes {
			break
		}
		bytes += len(raw) + 1
		res.Requests = append(res.Requests, all[end])
		end++
	}
	if end < len(all) {
		res.NextCursor = strconv.Itoa(end)
	}
	s.writeJSON(w, http.StatusOK, res)
}

// applicationShellPath accepts only canonical literal application paths.
func applicationShellPath(p string) bool {
	if p == "/" || p == "/studio" || p == "/studio/new" || p == "/studio/new/manual" || p == "/assets" {
		return true
	}
	for _, prefix := range []string{"/play/", "/studio/works/", "/studio/drafts/", "/studio/new/resume/"} {
		if id, ok := strings.CutPrefix(p, prefix); ok {
			return work.ValidID(id)
		}
	}
	return false
}

// malformedApplicationPath prevents ServeMux's canonical redirect from
// turning a malformed app path into a newly valid deep link.
func malformedApplicationPath(decoded, escaped string) bool {
	if applicationShellPath(escaped) {
		return false
	}
	relative := strings.TrimLeft(decoded, "/")
	return relative == "studio" || strings.HasPrefix(relative, "studio/") ||
		strings.TrimRight(relative, "/") == "assets" ||
		strings.HasPrefix(relative, "play/") ||
		(path.Clean(decoded) != "/" && applicationShellPath(path.Clean(decoded)))
}

// serveStatic serves one file from the built frontend directory.
// Only GET and HEAD are served; the path is confined to webDir; a
// directory and a missing file are typed 404s. Recognized UI routes
// serve index.html. API paths never reach here. Access
// is confined with os.Root: a symlink inside webDir pointing
// outside it is rejected, and the file is stat'ed on the open
// descriptor and read through a bounded reader, so there is no
// stat/read size race.
func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		s.methodNotAllowed(w, r, http.MethodGet, http.MethodHead)
		return
	}
	rel := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if applicationShellPath(r.URL.EscapedPath()) {
		rel = "index.html"
	}
	full := filepath.Join(s.webDir, rel)
	if outside, err := filepath.Rel(s.webDir, full); err != nil || outside == ".." || strings.HasPrefix(outside, ".."+string(filepath.Separator)) {
		s.writeError(w, newAPIError(http.StatusNotFound, CodeNotFound, "route does not exist"))
		return
	}
	root, err := os.OpenRoot(s.webDir)
	if err != nil {
		s.writeError(w, newAPIError(http.StatusNotFound, CodeNotFound, "route does not exist"))
		return
	}
	defer root.Close()
	// A pre-open regular-file check avoids blocking on a FIFO
	// open; the post-open stat on the descriptor re-checks, so
	// the file cannot be swapped between the two.
	info, err := root.Stat(rel)
	if err != nil || !info.Mode().IsRegular() {
		s.writeError(w, newAPIError(http.StatusNotFound, CodeNotFound, "route does not exist"))
		return
	}
	f, err := root.Open(rel)
	if err != nil {
		s.writeError(w, newAPIError(http.StatusNotFound, CodeNotFound, "route does not exist"))
		return
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() {
		s.writeError(w, newAPIError(http.StatusNotFound, CodeNotFound, "route does not exist"))
		return
	}
	// A bounded read: a file that grew past the limit after the
	// stat is caught here instead of being served.
	data, err := io.ReadAll(io.LimitReader(f, maxStaticFileBytes+1))
	if err != nil {
		s.writeError(w, newAPIError(http.StatusNotFound, CodeNotFound, "route does not exist"))
		return
	}
	if len(data) > maxStaticFileBytes {
		s.writeError(w, newAPIError(http.StatusInternalServerError, work.CodeStorageFailed, "static file exceeds the size limit"))
		return
	}
	contentType := staticContentTypes[strings.ToLower(filepath.Ext(rel))]
	if contentType == "" {
		contentType = mime.TypeByExtension(filepath.Ext(rel))
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}
