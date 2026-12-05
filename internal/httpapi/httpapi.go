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
	"net/url"
	"strconv"
	"strings"

	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/player"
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
const MaxHTTPResponseBytes = 2 << 20

// errResponseTooLarge is the internal sentinel for a response that
// exceeds MaxHTTPResponseBytes while encoding.
var errResponseTooLarge = errors.New("httpapi: response exceeds the size limit")

// Server is the HTTP transport. It holds the application services and
// the approved catalog; handlers delegate to them and never run SQL
// or call the model directly. The database handle is used only by the
// health endpoint.
type Server struct {
	svc              *work.WorkService
	catalog          *assets.Catalog
	db               *sql.DB
	allowedHosts     map[string]bool
	maxResponseBytes int
	mux              *http.ServeMux
}

// NewServer builds a Server. svc and catalog must be non-nil; db may
// be nil only when the caller never serves /healthz. allowedHosts
// lists the Host values browser writes are accepted from; an empty
// list disables the Host check (the Origin check still applies).
// maxResponseBytes defaults to MaxHTTPResponseBytes.
func NewServer(svc *work.WorkService, catalog *assets.Catalog, db *sql.DB, allowedHosts []string) *Server {
	hosts := make(map[string]bool, len(allowedHosts))
	for _, h := range allowedHosts {
		hosts[h] = true
	}
	s := &Server{
		svc:              svc,
		catalog:          catalog,
		db:               db,
		allowedHosts:     hosts,
		maxResponseBytes: MaxHTTPResponseBytes,
		mux:              http.NewServeMux(),
	}
	s.routes()
	return s
}

// Handler returns the HTTP handler for the server.
func (s *Server) Handler() http.Handler {
	return s.mux
}

// AllowedHostsFor derives the accepted Host values for a listen
// address. Loopback binds accept both 127.0.0.1 and localhost on the
// configured port; any other bind returns no restriction, because a
// wildcard or named bind cannot enumerate the Host values clients
// legitimately use. The Origin check applies regardless.
func AllowedHostsFor(addr string) []string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil
	}
	switch host {
	case "127.0.0.1", "localhost":
		return []string{"127.0.0.1:" + port, "localhost:" + port}
	default:
		return nil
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
	s.mux.HandleFunc("/", s.handleUnknown)
}

// methodNotAllowed writes a 405 envelope with the allowed methods.
func (s *Server) methodNotAllowed(w http.ResponseWriter, r *http.Request, allowed ...string) {
	w.Header().Set("Allow", strings.Join(allowed, ", "))
	s.writeError(w, newAPIError(http.StatusMethodNotAllowed, CodeMethodNotAllowed, "method is not allowed for this route"))
}

// handleUnknown is the catch-all for paths no route matches.
func (s *Server) handleUnknown(w http.ResponseWriter, r *http.Request) {
	s.writeError(w, newAPIError(http.StatusNotFound, CodeNotFound, "route does not exist"))
}

// guardWrite enforces same-origin/Host protection on browser writes
// (D7 section 10). GET and HEAD are reads and are not guarded: the
// service sends no CORS headers, so a cross-site read cannot leak a
// response. For a write, the Host must be allowed (when a Host list
// is configured) and a present Origin must be a same-origin
// http(s) URL whose host equals the request Host. A missing Origin
// means a non-browser client and is allowed. A violation returns
// 403 forbidden and the handler must stop.
func (s *Server) guardWrite(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	if len(s.allowedHosts) > 0 {
		if r.Host == "" || !s.allowedHosts[r.Host] {
			s.writeError(w, newAPIError(http.StatusForbidden, CodeForbidden, "request host is not allowed"))
			return false
		}
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host != r.Host {
			s.writeError(w, newAPIError(http.StatusForbidden, CodeForbidden, "request origin is not allowed"))
			return false
		}
	}
	return true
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
// rejects duplicate object keys at any depth, unknown fields
// (including case variants of known fields) and trailing data, and
// requires exactly one JSON value. A nil body is a malformed request.
func decodeEnvelope(data []byte, v any) *apiError {
	if len(bytes.TrimSpace(data)) == 0 {
		return malformed(fieldErr("$", work.CodeMalformedRequest, "request body is required"))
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
// server's response limit.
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
