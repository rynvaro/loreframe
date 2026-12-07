package httpapi

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/rynvaro/loreframe/internal/agent"
	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/player"
	"github.com/rynvaro/loreframe/internal/storydraft"
	"github.com/rynvaro/loreframe/internal/work"
)

// MaxRequestBodyBytes bounds one JSON request body (D7 section 9:
// 1 MiB). A larger body is rejected with 413 request_too_large
// before any decoding.
const MaxRequestBodyBytes = 1 << 20

// MaxHTTPResponseBytes bounds one encoded HTTP response. Legitimate
// responses stay far below it: the largest single-resource response
// is a proposal detail (candidate 256 KiB + diff 576 KiB +
// validation 64 KiB + operations), and list pages rely on the
// repository's 1 MiB page budget plus its documented single-row
// exception. A response over the bound means stored data violates
// its write-time bounds, so it fails closed with 500 storage_failed
// and no partial body is sent. Nothing is silently truncated.
//
// Actual guarantee: the cap bounds the bytes SENT, not the bytes
// allocated while encoding. json.Encoder materializes the whole
// value before the capped writer sees it, so the encoder's working
// allocation is bounded instead by the write-time stored-resource
// bounds above (candidate at most MaxWorkBytes, diff at most
// MaxDiffBytes, validation at most MaxValidationBytes, operations at
// most MaxOperationBatchBytes, list pages at most MaxListPageBytes
// plus the single-row exception). A legitimate worst-case proposal
// detail stays under this cap — see TestMaxProposalDetailRetrievable
// — and anything over it fails closed with 500 storage_failed.
const MaxHTTPResponseBytes = 2 << 20

// errResponseTooLarge is the internal sentinel for a response that
// exceeds MaxHTTPResponseBytes while encoding.
var errResponseTooLarge = errors.New("httpapi: response exceeds the size limit")

// Server is the HTTP transport. It holds the application services and
// the approved catalog; handlers delegate to them and never run SQL
// or call the model directly. The database handle is used only by the
// health endpoint. The session services (playerSvc, creators,
// traces) are optional: when nil, the session routes fail fast with
// 500 execution_failed. webDir names the built frontend directory;
// empty means the UI is disabled while the API keeps working.
type Server struct {
	svc              *work.WorkService
	drafts           storydraft.Repository
	draftGen         *storydraft.GenerationService
	catalog          *assets.Catalog
	library          *assets.Library
	generator        *assets.Generator
	assetUpload      chan struct{}
	creatorActivity  chan struct{}
	db               *sql.DB
	allowedHosts     map[string]bool
	maxResponseBytes int
	mux              *http.ServeMux
	playerSvc        *player.Service
	creators         *agent.CreatorSessions
	traces           *agent.TraceStore
	debugTrace       bool
	webDir           string
}

// NewServer builds a Server. svc and catalog must be non-nil; db may
// be nil only when the caller never serves /healthz. allowedHosts
// lists the Host values accepted for every route (reads and writes);
// production wiring must pass the list from AllowedHostsFor, which
// fails startup on an unsupported bind instead of yielding no list.
// An empty list disables the Host check and is test-only (the Origin
// check still applies). maxResponseBytes defaults to
// MaxHTTPResponseBytes. Session services and the UI directory are
// not wired: use NewServerWithOptions for the composed service.
func NewServer(svc *work.WorkService, catalog *assets.Catalog, db *sql.DB, allowedHosts []string) *Server {
	return NewServerWithOptions(svc, catalog, db, allowedHosts, ServerOptions{})
}

// Handler returns the HTTP handler for the server. The Host allowlist
// is enforced once here, for every route (reads, writes and future
// session/trace/static routes): a request whose Host is not in the
// configured list is rejected with 403 forbidden before any handler
// runs, so no route can leak data to a DNS-rebinding origin. Absence
// of CORS headers does not stop a same-origin rebinding read, so
// reads are protected exactly like writes. An empty list disables
// the check and is test-only; production wiring always derives the
// list from AllowedHostsFor. Origin validation stays on mutations
// via guardWrite.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(s.allowedHosts) > 0 {
			if r.Host == "" || !s.allowedHosts[r.Host] {
				s.writeError(w, newAPIError(http.StatusForbidden, CodeForbidden, "request host is not allowed"))
				return
			}
		}
		if s.webDir != "" && malformedApplicationPath(r.URL.Path, r.URL.EscapedPath()) {
			s.writeError(w, newAPIError(http.StatusNotFound, CodeNotFound, "route does not exist"))
			return
		}
		s.mux.ServeHTTP(w, r)
	})
}

// AllowedHostsFor derives the accepted Host values for a listen
// address and reports whether the address is a supported local
// bind. Only loopback binds are supported: 127.0.0.1, localhost and
// ::1 on the configured port accept all three loopback Host
// spellings (a browser may address the service by any of them). Any
// other bind — wildcard, named host or malformed address — is an
// error: the service is loopback only, and a wildcard or public
// bind must never silently disable Host checks by yielding no
// restriction. The Origin check applies regardless. For an ephemeral
// port (:0) the returned list names port 0 and is only useful for
// validation; the enforced list must be derived from the bound
// listener's actual address instead.
func AllowedHostsFor(addr string) ([]string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("listen address %q is not a valid host:port", addr)
	}
	switch host {
	case "127.0.0.1", "localhost", "::1":
		return []string{"127.0.0.1:" + port, "localhost:" + port, "[::1]:" + port}, nil
	default:
		return nil, fmt.Errorf("listen address %q is not a loopback bind; the service is loopback only", addr)
	}
}

// routes registers every route. Patterns carry no method: each
// handler dispatches on method itself, so wrong methods and unknown
// paths get the D7 error envelope instead of the mux's bare 405/404.
func (s *Server) routes() {
	s.mux.HandleFunc("/healthz", s.handleHealth)
	s.mux.HandleFunc("/api/works", s.handleWorks)
	s.mux.HandleFunc("/api/works/{id}", s.handleWork)
	s.mux.HandleFunc("/api/works/{id}/revisions", s.handleRevisions)
	s.mux.HandleFunc("/api/works/{id}/revisions/{rev}", s.handleRevision)
	s.mux.HandleFunc("/api/works/{id}/restore", s.handleRestore)
	s.mux.HandleFunc("/api/works/{id}/preview", s.handlePreview)
	s.mux.HandleFunc("/api/works/{id}/proposals", s.handleWorkProposals)
	s.mux.HandleFunc("/api/proposals/{id}", s.handleProposal)
	s.mux.HandleFunc("/api/proposals/{id}/apply", s.handleApplyProposal)
	s.mux.HandleFunc("/api/proposals/{id}/reject", s.handleRejectProposal)
	s.mux.HandleFunc("/api/capabilities", s.handleCapabilities)
	s.mux.HandleFunc("/api/assets", s.handleAssets)
	s.mux.HandleFunc("/api/assets/{id}", s.handleAsset)
	if s.library != nil {
		s.mux.HandleFunc("/api/asset-library/search", s.handleAssetSearch)
		s.mux.HandleFunc("/api/asset-library/items/{id}", s.handleAssetDetail)
		s.mux.HandleFunc("/api/asset-library/uploads", s.handleAssetUpload)
		s.mux.HandleFunc("/api/works/{work}/asset-library/search", s.handleAssetSearch)
		s.mux.HandleFunc("/api/works/{work}/asset-library/items/{id}", s.handleAssetDetail)
		s.mux.HandleFunc("/api/works/{work}/asset-library/items/{id}/image", s.handleStoryAssetImage)
		s.mux.HandleFunc("/api/works/{work}/asset-library/items/{id}/share", s.handleAssetShare)
		s.mux.HandleFunc("/api/works/{work}/asset-library/uploads", s.handleAssetUpload)
	}
	if s.generator != nil {
		s.registerGenerationRoutes()
	}
	s.registerSessionRoutes()
	if s.drafts != nil {
		s.registerStoryDraftRoutes()
	}
	s.mux.HandleFunc("/", s.handleUnknown)
}

// methodNotAllowed writes a 405 envelope with the allowed methods.
func (s *Server) methodNotAllowed(w http.ResponseWriter, r *http.Request, allowed ...string) {
	w.Header().Set("Allow", strings.Join(allowed, ", "))
	s.writeError(w, newAPIError(http.StatusMethodNotAllowed, CodeMethodNotAllowed, "method is not allowed for this route"))
}

// handleUnknown is the catch-all for paths no route matches. API
// paths are always typed 404s: a static file is never served for
// one, so no API fallback leakage is possible. Any other path is a
// built-UI file when the web directory is configured, and a typed
// 404 when it is not (backend-only verification).
func (s *Server) handleUnknown(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") || s.webDir == "" {
		s.writeError(w, newAPIError(http.StatusNotFound, CodeNotFound, "route does not exist"))
		return
	}
	s.serveStatic(w, r)
}

// guardWrite enforces same-origin protection on browser writes
// (D7 section 10). GET and HEAD are reads and are not guarded: the
// service sends no CORS headers, so a cross-site read cannot leak a
// response. Host enforcement happens once at the Handler boundary
// for every route, so guardWrite only validates the Origin of a
// mutation: a present Origin must equal the expected serialized
// origin (scheme + "://" + the validated request Host). A missing
// Origin means a non-browser client and is allowed; a
// present-but-empty Origin is rejected, as are the opaque "null"
// origin and multiple Origin values. A violation returns 403
// forbidden and the handler must stop.
func (s *Server) guardWrite(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	origins, present := r.Header["Origin"]
	if !present {
		return true
	}
	if len(origins) != 1 || !sameOrigin(origins[0], r) {
		s.writeError(w, newAPIError(http.StatusForbidden, CodeForbidden, "request origin is not allowed"))
		return false
	}
	return true
}

// sameOrigin reports whether origin is exactly the serialized
// origin of r: the request scheme (http, or https with TLS) plus
// "://" plus the validated request Host. Exact comparison rejects
// every other shape — userinfo, path, query or fragment (even an
// empty "?" or "#" delimiter), the opaque "null" origin and
// malformed values — without parsing. The Host was already
// validated against the allowlist at the Handler boundary, so the
// expected origin is built from a trusted Host; an empty Host
// never matches.
func sameOrigin(origin string, r *http.Request) bool {
	if r.Host == "" {
		return false
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return origin == scheme+"://"+r.Host
}

// readBody reads one request body bounded by MaxRequestBodyBytes. A
// larger body is rejected with 413 request_too_large before any
// decoding. A missing body reads as empty.
func (s *Server) readBody(r *http.Request) ([]byte, *apiError) {
	if r.Body == nil {
		return nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, MaxRequestBodyBytes+1))
	if err != nil {
		return nil, newAPIError(http.StatusInternalServerError, player.CodeExecutionFailed, "request body cannot be read")
	}
	if len(data) > MaxRequestBodyBytes {
		return nil, newAPIError(http.StatusRequestEntityTooLarge, work.CodeRequestTooLarge,
			fmt.Sprintf("request body is %d bytes, over the %d byte limit", len(data), MaxRequestBodyBytes))
	}
	return data, nil
}

// requireEmptyBody rejects a non-empty request body. Apply and reject
// carry no editable candidate: the exact durable proposal is
// authoritative, so any body other than absent, blank or {} is a
// client error.
func (s *Server) requireEmptyBody(r *http.Request) *apiError {
	data, aerr := s.readBody(r)
	if aerr != nil {
		return aerr
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("{}")) {
		return nil
	}
	return malformed(fieldErr("$", work.CodeMalformedRequest, "this route takes no request body"))
}

// decodeEnvelope strictly decodes one JSON request body into v: it
// requires one JSON object (null, array and scalar envelopes are
// rejected), rejects duplicate object keys at any depth, unknown
// fields and trailing data. Exact key matching is enforced by the
// request DTOs' UnmarshalJSON methods (strictFields): encoding/json
// alone matches struct fields case-insensitively, so a decoder with
// only DisallowUnknownFields would accept case variants such as
// "RequestId". A nil body is a malformed request.
func decodeEnvelope(data []byte, v any) *apiError {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return malformed(fieldErr("$", work.CodeMalformedRequest, "request body is required"))
	}
	if trimmed[0] != '{' {
		return malformed(fieldErr("$", work.CodeMalformedRequest, "request body must be a JSON object"))
	}
	if err := work.CheckDuplicateKeys(data); err != nil {
		return mapError(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return malformed(fieldErr("$", work.CodeMalformedRequest, "request body is not valid JSON of the expected shape"))
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return malformed(fieldErr("$", work.CodeMalformedRequest, "request body must contain exactly one JSON value"))
	}
	return nil
}

// decodeBody reads and strictly decodes one JSON request body into v.
func (s *Server) decodeBody(r *http.Request, v any) *apiError {
	data, aerr := s.readBody(r)
	if aerr != nil {
		return aerr
	}
	return decodeEnvelope(data, v)
}

// cappedBuffer is a bytes.Buffer that refuses to grow past a limit,
// so response encoding fails closed instead of materializing an
// unbounded body.
type cappedBuffer struct {
	buf     bytes.Buffer
	limit   int
	exceeds bool
}

// Write implements io.Writer.
func (w *cappedBuffer) Write(p []byte) (int, error) {
	if w.exceeds {
		return 0, errResponseTooLarge
	}
	if w.buf.Len()+len(p) > w.limit {
		w.exceeds = true
		return 0, errResponseTooLarge
	}
	return w.buf.Write(p)
}

// encodeCapped encodes v as JSON into a buffer bounded by the
// server's response limit. The encoder materializes the whole value
// before the capped writer applies the bound, so an over-bound value
// still allocates its full encoding; see MaxHTTPResponseBytes for
// why that allocation stays bounded by write-time resource limits.
func (s *Server) encodeCapped(v any) ([]byte, error) {
	cb := &cappedBuffer{limit: s.maxResponseBytes}
	if err := json.NewEncoder(cb).Encode(v); err != nil {
		return nil, err
	}
	return cb.buf.Bytes(), nil
}

// writeJSON writes one JSON response with the bounded-response
// policy: the body is fully encoded under the response cap before
// anything is sent, so a response over the bound fails closed with
// 500 storage_failed and no partial body. The encoded form always
// ends with a newline from the encoder; the Content-Length accounts
// for it.
func (s *Server) writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := s.encodeCapped(v)
	if err != nil {
		s.writeError(w, newAPIError(http.StatusInternalServerError, work.CodeStorageFailed, "response exceeds the size limit"))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// writeError writes one D7 error envelope. The envelope itself is
// encoded under the response cap; if even that fails, a minimal
// static body is written so the client still gets a well-formed
// error instead of a partial one.
func (s *Server) writeError(w http.ResponseWriter, e *apiError) {
	if e == nil {
		e = newAPIError(http.StatusInternalServerError, "execution_failed", "operation failed")
	}
	body, err := s.encodeCapped(e.envelope())
	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("{\"error\":{\"code\":\"storage_failed\",\"message\":\"response exceeds the size limit\"}}\n"))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(e.status)
	_, _ = w.Write(body)
}

// writeErrorOr writes e when err is non-nil and reports whether an
// error was written. Handlers use it to map service errors in one
// line and return immediately afterwards.
func (s *Server) writeErrorOr(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	s.writeError(w, mapError(err))
	return true
}

// parseListQuery parses the bounded pagination query of a list
// route: limit (default 20, clamped to 100 by the repository) and
// an opaque cursor passed through to the repository. A non-numeric
// limit is a 400 invalid_input; a malformed cursor is rejected by
// the repository as invalid_input.
func parseListQuery(r *http.Request) (limit int, cursor string, aerr *apiError) {
	raw := r.URL.Query().Get("limit")
	if raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return 0, "", invalidInput(fieldErr("limit", work.CodeInvalidInput, "limit must be an integer"))
		}
		limit = n
	}
	return limit, r.URL.Query().Get("cursor"), nil
}

// handleHealth is the T01 health endpoint, unchanged: it pings the
// database, so it reports healthy only while startup connectivity
// still holds. The pre-existing {"status":...} shape is kept.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	if s.db == nil || s.db.PingContext(r.Context()) != nil {
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
