package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/loreframe/internal/work"
)

// ContextTrace is one captured provider attempt for local debug
// inspection (docs/design/ai-integration.md §6). It records the
// serialized outgoing Chat Completions request body only: never the
// SSE response body, never Authorization headers or credentials, and
// never an unrestricted body. Traces are process-local, bounded and
// removed with the conversation.
type ContextTrace struct {
	// SessionID and RunID identify the conversation and Run.
	SessionID string
	RunID     string
	// Invocation is the one-based ordinal of the model invocation
	// within its Run.
	Invocation int
	// CapturedAt is when the provider attempt was made.
	CapturedAt time.Time
	// RequestBody is the sanitized outgoing request body: configured
	// secrets are redacted from this inspection-only copy. Nil when
	// the trace is unavailable.
	RequestBody []byte
	// Unavailable reports that the request body could not be captured
	// (for example it exceeded the trace bound, or reading it
	// failed). The provider request itself was still sent unchanged,
	// unless the attempt failed before sending.
	Unavailable bool
	// StatusCode is the provider HTTP status, or 0 when the attempt
	// never reached the provider.
	StatusCode int
	// Failed reports that the transport attempt itself failed. The
	// value is a fixed string, never a raw transport error (which may
	// carry URL details).
	Failed bool
}

// DialogueTurnTrace is one admitted dialogue turn's bounded
// correlation record for trace correlation (D6 §5): which
// worldbook entries matched and why, on which pinned revision and
// admission sequence, under which Run. It carries stable IDs and
// fixed reason strings only — never author content, player input
// or provider text — and it is bounded: matched IDs are the
// matched set, reasons are capped with their total count. T10 owns
// HTTP exposure of these records; this package only retains them
// per session, bounded like the debug traces, and drops them with
// the conversation.
type DialogueTurnTrace struct {
	// SessionID and RunID identify the dialogue conversation and
	// the Run the turn was admitted as.
	SessionID string
	RunID     string
	// RevisionID is the exact pinned revision the turn ran
	// against; Sequence is the admission state sequence.
	RevisionID string
	Sequence   int64
	// MatchedIDs are the worldbook entry IDs matched for the turn,
	// in stable ID order.
	MatchedIDs []string
	// Reasons are the per-entry match reasons, in stable ID
	// order, capped at MaxTurnTraceReasons; ReasonTotal is the
	// number of entries evaluated, so a capped list is visible as
	// capped rather than complete.
	Reasons     []MatchReason
	ReasonTotal int
	// Diagnostic is the typed build/output diagnostic of the
	// turn's most recent invocation, when one failed: a fixed
	// safe code (context_too_large, context_build_failed or
	// capacity_exceeded), never caller text. It is retained on
	// the turn trace so a later delayed reconciliation can
	// classify the turn after the ContextModel wrapper is gone.
	// It is host-side metadata, never exposed on the wire.
	Diagnostic *BuildDiagnostic
}

// MaxTurnTraceReasons bounds the retained match reasons of one
// turn trace.
const MaxTurnTraceReasons = 128

// MaxTurnTracesPerSession bounds the retained dialogue turn traces
// of one conversation. It matches the turn attempt bound, so one
// session cannot retain more turn traces than turns.
const MaxTurnTracesPerSession = 32

// TraceStore retains bounded debug traces per conversation. It is
// process-local; nothing here is durable and nothing is served to the
// browser by this package.
type TraceStore struct {
	mu     sync.Mutex
	traces map[string][]ContextTrace
	turns  map[string][]DialogueTurnTrace
}

// NewTraceStore returns an empty trace store.
func NewTraceStore() *TraceStore {
	return &TraceStore{traces: make(map[string][]ContextTrace), turns: make(map[string][]DialogueTurnTrace)}
}

// RetainedBytes returns the exact trace bytes retained for one
// session: the sum of the stored request bodies plus the encoded
// size of the retained turn traces. It is infallible — an
// in-memory read of the store — so the admission gate can refresh
// its host-retained level from it without a failure path. A
// missing session retains nothing.
func (s *TraceStore) RetainedBytes(sessionID string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	var total int64
	for _, trace := range s.traces[sessionID] {
		total += int64(len(trace.RequestBody))
	}
	for _, turn := range s.turns[sessionID] {
		raw, err := json.Marshal(turn)
		if err != nil {
			continue
		}
		total += int64(len(raw))
	}
	return total
}

// Record appends one trace for a session, dropping the oldest traces
// when the per-session count or byte bound is exceeded. The stored
// trace owns a copy of the body: later caller mutation cannot affect
// it. A single record over the per-record cap keeps its metadata but
// drops the body. Dropped traces are released: the retained list is
// copied into a fresh slice when trimming, so evicted traces'
// backing arrays and bodies cannot stay reachable through the
// retained slice.
func (s *TraceStore) Record(sessionID string, trace ContextTrace) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(trace.RequestBody) > MaxTraceBytes {
		trace.RequestBody = nil
		trace.Unavailable = true
	} else {
		trace.RequestBody = bytes.Clone(trace.RequestBody)
	}
	list := append(s.traces[sessionID], trace)
	bytes := 0
	for i := range list {
		bytes += len(list[i].RequestBody)
	}
	trimmed := false
	for len(list) > MaxTracesPerSession || bytes > MaxTraceBytesPerSession {
		bytes -= len(list[0].RequestBody)
		list = list[1:]
		trimmed = true
	}
	if len(list) == 0 {
		delete(s.traces, sessionID)
		return
	}
	if trimmed {
		fresh := make([]ContextTrace, len(list))
		copy(fresh, list)
		list = fresh
	}
	s.traces[sessionID] = list
}

// List returns the retained traces of a session in capture order.
// The returned slice and bodies are copies; the caller owns them.
func (s *TraceStore) List(sessionID string) []ContextTrace {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.traces[sessionID]
	out := make([]ContextTrace, len(list))
	for i := range list {
		out[i] = list[i]
		if list[i].RequestBody != nil {
			out[i].RequestBody = bytes.Clone(list[i].RequestBody)
		}
	}
	return out
}

// RecordTurn appends one dialogue turn correlation record for a
// session, dropping the oldest traces when the per-session bound
// is exceeded. Reasons are capped at MaxTurnTraceReasons with
// their total retained, so one turn cannot retain an unbounded
// reason list. The stored record owns copies of its slices; later
// caller mutation cannot affect it. Turn traces share the
// session's lifetime with the debug traces but not their bound:
// provider-request capture is never evicted by turn records.
func (s *TraceStore) RecordTurn(sessionID string, turn DialogueTurnTrace) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(turn.Reasons) > MaxTurnTraceReasons {
		turn.Reasons = append([]MatchReason(nil), turn.Reasons[:MaxTurnTraceReasons]...)
	}
	turn.MatchedIDs = append([]string(nil), turn.MatchedIDs...)
	list := append(s.turns[sessionID], turn)
	if len(list) > MaxTurnTracesPerSession {
		fresh := make([]DialogueTurnTrace, len(list)-1)
		copy(fresh, list[1:])
		list = fresh
	}
	s.turns[sessionID] = list
}

// AttachTurnDiagnostic retains the typed build/output
// diagnostic on one dialogue turn trace, for a later delayed
// reconciliation. The diagnostic is stored as a value copy; a
// missing turn trace is a no-op, and a nil diagnostic clears a
// retained one. The diagnostic is fixed safe metadata (a code
// and a fixed message), never caller text.
func (s *TraceStore) AttachTurnDiagnostic(sessionID, runID string, diag *BuildDiagnostic) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.turns[sessionID] {
		if s.turns[sessionID][i].RunID != runID {
			continue
		}
		if diag == nil {
			s.turns[sessionID][i].Diagnostic = nil
			return
		}
		stored := *diag
		s.turns[sessionID][i].Diagnostic = &stored
		return
	}
}

// TurnDiagnostic returns the typed build/output diagnostic
// retained on one dialogue turn trace, or nil when none was
// retained or the turn trace is absent. The returned value is a
// copy; the caller owns it.
func (s *TraceStore) TurnDiagnostic(sessionID, runID string) *BuildDiagnostic {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.turns[sessionID] {
		if s.turns[sessionID][i].RunID != runID {
			continue
		}
		if s.turns[sessionID][i].Diagnostic == nil {
			return nil
		}
		stored := *s.turns[sessionID][i].Diagnostic
		return &stored
	}
	return nil
}

// ListTurns returns the retained dialogue turn correlation records
// of a session in admission order. The returned slice and its
// reason lists are copies; the caller owns them.
func (s *TraceStore) ListTurns(sessionID string) []DialogueTurnTrace {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.turns[sessionID]
	out := make([]DialogueTurnTrace, len(list))
	for i := range list {
		out[i] = list[i]
		out[i].MatchedIDs = append([]string(nil), list[i].MatchedIDs...)
		out[i].Reasons = append([]MatchReason(nil), list[i].Reasons...)
		if list[i].Diagnostic != nil {
			stored := *list[i].Diagnostic
			out[i].Diagnostic = &stored
		}
	}
	return out
}

// Clear removes all traces of a session, for example after the
// conversation is closed and cleaned up.
func (s *TraceStore) Clear(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.traces, sessionID)
	delete(s.turns, sessionID)
}

// trace context keys correlate a provider attempt with its Run and
// invocation ordinal. The values travel on the request context only;
// they never reach the provider payload.
type traceContextKey string

const (
	runRefContextKey  traceContextKey = "loreframe-run-ref"
	ordinalContextKey traceContextKey = "loreframe-invocation"
)

// WithTraceContext attaches the Run identity and invocation ordinal
// to ctx for the trace transport.
func WithTraceContext(ctx context.Context, ref domain.RunRef, ordinal int) context.Context {
	ctx = context.WithValue(ctx, runRefContextKey, ref)
	return context.WithValue(ctx, ordinalContextKey, ordinal)
}

func traceContextFrom(ctx context.Context) (domain.RunRef, int, bool) {
	ref, ok := ctx.Value(runRefContextKey).(domain.RunRef)
	if !ok {
		return domain.RunRef{}, 0, false
	}
	ordinal, ok := ctx.Value(ordinalContextKey).(int)
	if !ok {
		return domain.RunRef{}, 0, false
	}
	return ref, ordinal, true
}

// rejectionSink records, per invocation, whether the transport
// rejected the provider request before sending it. The ContextModel
// creates one per Stream call and carries it on the request context;
// the transport marks it on rejection. Only pre-send rejections are
// recorded, so a marked rejection means nothing was sent and the
// outcome is certain. The sink is independent of DebugTrace: it
// travels on the request context even when no trace is captured.
type rejectionSink struct {
	mu       sync.Mutex
	rejected bool
}

func (s *rejectionSink) mark() {
	s.mu.Lock()
	s.rejected = true
	s.mu.Unlock()
}

func (s *rejectionSink) wasRejected() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rejected
}

const rejectionSinkContextKey traceContextKey = "loreframe-rejection-sink"

// WithRejectionSink attaches the per-invocation rejection sink to
// ctx for the trace transport.
func WithRejectionSink(ctx context.Context, sink *rejectionSink) context.Context {
	return context.WithValue(ctx, rejectionSinkContextKey, sink)
}

func rejectionSinkFrom(ctx context.Context) (*rejectionSink, bool) {
	sink, ok := ctx.Value(rejectionSinkContextKey).(*rejectionSink)
	return sink, ok
}

// traceTransport is an http.RoundTripper that enforces the hard
// serialized provider-request bound and, when a trace store is
// attached, captures a bounded, redacted copy of the outgoing
// provider request body for local debug inspection. It never consumes
// or alters the provider request: the body is inspected through an
// independent GetBody copy when one is available, otherwise through
// a bounded read that restores every consumed byte before delegating,
// preserving request body, length and close semantics. The response
// body is never read.
//
// The bound fails closed: a body whose size cannot be established —
// unknown length with a failing GetBody copy, or a bounded read that
// fails before the bound is reached — is rejected before sending,
// never passed through as an unverified stream. A positive
// ContentLength from the pinned SDK is trustworthy (it is set from
// the serialized bytes), so a trace-only inspection failure is
// nonfatal only when the hard size bound is already established by
// it. When capture exceeds the trace bound, or redaction fails, the
// trace is marked unavailable and the original request is still sent
// unchanged. No Authorization header or credential is captured: only
// the request body is stored, and configured secrets are redacted
// from that inspection-only copy. The serialized bound applies
// whether or not a trace store is attached, so it is independent of
// DebugTrace: a request over it is rejected before it is sent.
type traceTransport struct {
	base     http.RoundTripper
	store    *TraceStore
	maxBytes int
	// maxRequestBytes bounds the serialized provider request body.
	// Zero selects MaxSerializedRequestBytes.
	maxRequestBytes int
	// secrets are the configured credentials redacted from the
	// inspection-only copy. They are never written to the provider
	// request, which always carries the original bytes.
	secrets []string
}

// NewTraceTransport wraps base with bounded request capture into
// store and the hard serialized-request bound. A nil base uses
// http.DefaultTransport. A nil store disables capture: requests
// still pass through the serialized bound unchanged. secrets are
// redacted from captured bodies only; empty secrets are ignored.
func NewTraceTransport(base http.RoundTripper, store *TraceStore, secrets ...string) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &traceTransport{base: base, store: store, maxBytes: MaxTraceBytes, secrets: secrets}
}

// serializedLimit returns the enforced serialized-request bound.
func (t *traceTransport) serializedLimit() int {
	if t.maxRequestBytes > 0 {
		return t.maxRequestBytes
	}
	return MaxSerializedRequestBytes
}

// secretKeyNames are the JSON key names whose values are credentials
// by construction, redacted at any depth whether or not the value
// matches a configured secret. Matching is exact on the lowercased
// key: a key that merely contains one of these words (for example
// "tokenizer") is not a credential.
var secretKeyNames = map[string]bool{
	"api_key": true, "apikey": true, "api-key": true, "x-api-key": true,
	"authorization": true, "auth": true,
	"token": true, "access_token": true, "accesstoken": true,
	"access-token": true, "refresh_token": true, "refreshtoken": true,
	"secret": true, "client_secret": true, "clientsecret": true,
	"password": true, "passwd": true, "pwd": true,
	"private_key": true, "privatekey": true, "private-key": true,
	"bearer": true, "session_key": true, "sessionkey": true,
	"session_token": true, "sessiontoken": true,
	"cookie": true, "credentials": true, "credential": true,
}

// isSecretKey reports whether a JSON object key names a credential.
func isSecretKey(key string) bool {
	return secretKeyNames[strings.ToLower(key)]
}

// redact returns a sanitized copy of body with every credential
// removed from decoded JSON string values and secret-bearing keys,
// and whether the sanitized copy is safe to retain. It parses the
// captured body as JSON, redacts with redactJSONValue, and
// re-encodes with bounded output — but only when redaction changed
// something: an unredacted body is returned byte-identical to the
// outgoing request. A body that is not a single JSON value cannot
// be proven secret-free when secrets are configured, so it reports
// false and the caller must retain no body; with no configured
// secrets there is nothing to prove, so it passes through
// unchanged. Duplicate JSON keys anywhere in the body are
// ambiguous — decoding keeps only the last value, so a secret in
// a discarded first value would survive redaction unchanged —
// and are rejected before decode, again reporting false. The
// provider bytes are never redacted: only the inspection-only
// copy passes through here.
//
// Raw byte replacement cannot do this: Go's JSON encoder escapes
// <, > and & inside strings, so a secret containing one of them
// never appears literally in the serialized body, and a replacement
// could expand the stored body past the cap or break the JSON when
// a key matches syntax. This stays a small known-JSON-payload path,
// not a general sanitization service.
func (t *traceTransport) redact(body []byte) ([]byte, bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		if len(t.secrets) == 0 {
			return bytes.Clone(body), true
		}
		return nil, false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if len(t.secrets) == 0 {
			return bytes.Clone(body), true
		}
		return nil, false
	}
	// The body is one valid JSON value: a duplicate key anywhere
	// in it is ambiguity, not a decodable document. The decoded
	// map cannot prove the discarded first values secret-free,
	// so the trace is unavailable.
	if err := work.CheckDuplicateKeys(body); err != nil {
		return nil, false
	}
	redacted, changed, err := redactJSONValue(value, t.secrets, 0)
	if err != nil {
		return nil, false
	}
	if !changed {
		return bytes.Clone(body), true
	}
	out, err := json.Marshal(redacted)
	if err != nil {
		return nil, false
	}
	if len(out) > t.maxBytes {
		return nil, false
	}
	return out, true
}

// maxSerializedRedactDepth bounds nested serialized JSON decoding
// during redaction: a string that itself parses as a JSON object
// or array is redacted the same way, but only this many
// string-to-JSON transitions deep. Deeper nesting fails closed to
// unavailable, so an adversarial body cannot force unbounded
// recursion on the inspection path. Structural map/array nesting
// does not count toward this bound: it is already bounded by the
// JSON decoder's own nesting limit and the 256 KiB body cap.
// Real payloads nest at most three serialized levels (an arguments
// string, then an inner serialized string), so the cap is generous.
const maxSerializedRedactDepth = 8

// redactJSONValue returns a copy of a decoded JSON value with
// credentials removed, whether anything was redacted, and whether
// the value is unsafe to retain. It redacts in three ways, all on
// the inspection-only copy: (1) the value of any key naming a
// credential is replaced wholesale with "[redacted]", at any depth,
// whether or not the value matches a configured secret; (2) every
// configured secret is replaced inside string values; (3) a string
// value that itself parses as a JSON object or array — a nested
// serialized field, such as a tool argument carried as a string —
// is redacted the same way and re-encoded. Object keys are otherwise
// left alone, except for one fail-closed rule: a decoded key that
// CONTAINS a configured secret substring makes the whole body
// unsafe (an error), because the secret would otherwise survive
// redaction unchanged in the stored trace, and renaming the key
// could collide with another key. The key is checked after JSON
// decoding, so an escaped key is caught too. Numbers, booleans and
// null pass through unchanged.
func redactJSONValue(value any, secrets []string, depth int) (any, bool, error) {
	switch v := value.(type) {
	case string:
		// A nested serialized field is checked first: recurse
		// into a string that parses as a JSON object or array,
		// and re-encode the redacted result. The recursion
		// checks decoded keys for configured secrets, so it must
		// run before any raw replacement on the serialized
		// string, which would otherwise destroy that evidence.
		// Other JSON values (a string, number, boolean or null)
		// are not serialized fields: re-encoding them would
		// unwrap or reformat the value, so they are left alone.
		// A duplicate key in the nested field is ambiguous like
		// one at the top level — the nested decode keeps only
		// the last value, so an escaped secret in a discarded
		// first value would survive — and fails closed before
		// the nested decode.
		//
		// The nested field is inspected with the same
		// single-value UseNumber decoder as the outer payload:
		// a plain Unmarshal into any fails on a number outside
		// float64 range (1e400), and the literal-replacement
		// fallback below would miss an escaped secret key in
		// that field. A string that is not a single JSON value
		// is ordinary text and falls through to the replacement
		// below; a string that is syntactically valid JSON the
		// inspection decoder could not read cannot be proven
		// secret-free, so the trace is unavailable rather than
		// retaining the unchecked original.
		var nested any
		dec := json.NewDecoder(strings.NewReader(v))
		dec.UseNumber()
		if err := dec.Decode(&nested); err == nil {
			var extra any
			if err := dec.Decode(&extra); err == io.EOF {
				switch nested.(type) {
				case map[string]any, []any:
					if err := work.CheckDuplicateKeys([]byte(v)); err != nil {
						return nil, false, errUnsafeRedaction
					}
					if depth >= maxSerializedRedactDepth {
						return nil, false, errUnsafeRedaction
					}
					redacted, nestedChanged, err := redactJSONValue(nested, secrets, depth+1)
					if err != nil {
						return nil, false, err
					}
					if nestedChanged {
						if raw, err := json.Marshal(redacted); err == nil {
							return string(raw), true, nil
						}
					}
				}
			}
		} else if json.Valid([]byte(v)) {
			return nil, false, errUnsafeRedaction
		}
		changed := false
		for _, secret := range secrets {
			if secret == "" {
				continue
			}
			if strings.Contains(v, secret) {
				v = strings.ReplaceAll(v, secret, "[redacted]")
				changed = true
			}
		}
		return v, changed, nil
	case map[string]any:
		changed := false
		for key, val := range v {
			if containsConfiguredSecret(key, secrets) {
				return nil, false, errUnsafeRedaction
			}
			if isSecretKey(key) {
				v[key] = "[redacted]"
				changed = true
				continue
			}
			redacted, childChanged, err := redactJSONValue(val, secrets, depth)
			if err != nil {
				return nil, false, err
			}
			v[key] = redacted
			changed = changed || childChanged
		}
		return v, changed, nil
	case []any:
		changed := false
		for i, val := range v {
			redacted, childChanged, err := redactJSONValue(val, secrets, depth)
			if err != nil {
				return nil, false, err
			}
			v[i] = redacted
			changed = changed || childChanged
		}
		return v, changed, nil
	default:
		return value, false, nil
	}
}

// errUnsafeRedaction marks a body that cannot be proven
// secret-free: a decoded key contains a configured secret, or
// nested serialized JSON runs deeper than the redaction bound.
// The caller fails closed to unavailable.
var errUnsafeRedaction = errors.New("agent: redaction unsafe")

// containsConfiguredSecret reports whether s contains any
// non-empty configured secret.
func containsConfiguredSecret(s string, secrets []string) bool {
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		if strings.Contains(s, secret) {
			return true
		}
	}
	return false
}

func (t *traceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ref, ordinal, ok := traceContextFrom(req.Context())
	record := ok && t.store != nil
	trace := ContextTrace{
		SessionID:  ref.SessionID,
		RunID:      ref.RunID,
		Invocation: ordinal,
		CapturedAt: time.Now(),
	}
	// Work on a clone: the caller's request is never mutated. The
	// clone shares the body reader until it is replaced below, so
	// inspection reads the original stream exactly once.
	out := req.Clone(req.Context())
	if req.Body != nil {
		if err := t.inspect(out, &trace, record); err != nil {
			// The request is rejected before sending. Close the
			// body unconditionally: a RoundTripper owns closing
			// the request body on error too, even when inspection
			// made no replacement.
			_ = out.Body.Close()
			// Record the pre-send rejection in the
			// invocation-local sink, so the wrapper can report
			// the typed failure after terminal reconciliation.
			// Nothing was sent, so the outcome is certain.
			if sink, ok := rejectionSinkFrom(req.Context()); ok {
				sink.mark()
			}
			if record {
				trace.Failed = true
				trace.Unavailable = true
				t.store.Record(ref.SessionID, trace)
			}
			return nil, err
		}
	}
	resp, err := t.base.RoundTrip(out)
	if err != nil {
		trace.Failed = true
	} else if resp != nil {
		trace.StatusCode = resp.StatusCode
	}
	if record {
		t.store.Record(ref.SessionID, trace)
	}
	return resp, err
}

// inspect measures and optionally captures the outgoing request body
// of out, which is the clone RoundTrip delegates with. It returns
// ErrRequestTooLarge without sending when the body exceeds the
// serialized bound; any other outcome leaves out.Body usable for the
// provider, with the trace fields filled in. When the body is known
// from ContentLength to exceed the trace bound, capture is marked
// unavailable without reading it.
//
// The guard fails closed: when the size is unknown and cannot be
// established — a GetBody copy that cannot be read, or a bounded
// read that fails before the bound is reached — the request is
// rejected instead of passing an unverified stream through. A
// trace-only inspection failure is nonfatal only when the hard size
// bound is already established, by a positive ContentLength within
// the bound or by a completed bounded read within the bound: then
// the trace is marked unavailable and the original request is sent
// unchanged.
func (t *traceTransport) inspect(out *http.Request, trace *ContextTrace, record bool) error {
	// A body already known to exceed the serialized bound is
	// rejected without reading it.
	if out.ContentLength > int64(t.serializedLimit()) {
		trace.Unavailable = true
		return ErrRequestTooLarge
	}
	if out.ContentLength > 0 {
		// The length is known and within the serialized bound,
		// so the size is settled. When nothing is recorded there
		// is nothing to read; when the body also exceeds the
		// trace bound, capture is unavailable without reading it.
		if !record {
			return nil
		}
		if out.ContentLength > int64(t.maxBytes) {
			trace.Unavailable = true
			return nil
		}
	}
	// The length is unknown (or a small known body is being
	// captured): read up to the serialized bound plus one byte.
	// That single read serves both the size enforcement and, when
	// the body fits the trace bound, the capture. Reaching here
	// with a positive ContentLength means the size is already
	// established within the bound.
	sizeEstablished := out.ContentLength > 0
	body, overflow, readErr := readForInspection(out, t.serializedLimit())
	if overflow {
		trace.Unavailable = true
		return ErrRequestTooLarge
	}
	if readErr != nil {
		// Without an established size the stream is unverified:
		// fail closed instead of delegating it. With the size
		// established, only the capture failed: the body was
		// restored with the error replayed, so the provider
		// attempt fails loudly instead of sending a shortened
		// request.
		trace.Unavailable = true
		if !sizeEstablished {
			return ErrRequestTooLarge
		}
		return nil
	}
	if record && len(body) <= t.maxBytes {
		sanitized, ok := t.redact(body)
		if !ok {
			trace.Unavailable = true
		} else {
			trace.RequestBody = sanitized
		}
	} else if record {
		trace.Unavailable = true
	}
	return nil
}

// readForInspection returns the request body bytes of out, read up to
// limit+1 bytes, and reports whether more than limit bytes were
// available and whether reading failed. It leaves out.Body usable for
// the provider:
//
//   - When GetBody is available, an independent copy is read and the
//     original body is never touched. When GetBody itself errors,
//     the original is left untouched and the error is reported with
//     no bytes: the size is unestablished and the caller must fail
//     closed.
//   - Otherwise the original body is read and restored: on a clean
//     read the exhausted original is closed and out.Body is replaced
//     with the captured bytes (with matching GetBody and
//     ContentLength); on overflow or a read error the consumed bytes
//     are replayed in front of the unread remainder through a
//     ReadCloser that closes the original body, and GetBody and
//     ContentLength are left alone. A read error is replayed after
//     the consumed bytes, so the attempt fails instead of sending a
//     truncated body.
func readForInspection(out *http.Request, limit int) (body []byte, overflow bool, readErr error) {
	if out.GetBody != nil {
		rc, err := out.GetBody()
		if err != nil {
			return nil, false, err
		}
		defer rc.Close()
		return readBounded(rc, limit)
	}
	consumed, overflow, readErr := readBounded(out.Body, limit)
	if readErr == nil && !overflow {
		// Fully read: the original is exhausted and can be closed
		// now; the replacement carries the exact bytes.
		_ = out.Body.Close()
		out.Body = io.NopCloser(bytes.NewReader(consumed))
		out.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(consumed)), nil
		}
		out.ContentLength = int64(len(consumed))
		return consumed, false, nil
	}
	// Overflow or read error: replay the consumed bytes in front of
	// the unread remainder. The recorded read error, if any, is
	// replayed after the consumed bytes so the provider attempt
	// fails loudly instead of sending a shortened body. Closing the
	// replacement closes the original body.
	out.Body = &restoreReadCloser{replay: consumed, rest: out.Body, err: readErr}
	return consumed, overflow, readErr
}

// restoreReadCloser replays already-consumed bytes in front of the
// unread remainder of a request body. When the consumed bytes are
// exhausted it either returns the recorded read error, so a broken
// body fails the provider attempt instead of being silently
// truncated, or delegates to the original body. Closing it closes
// the original body, so replacing a request body never leaks the
// original's Close.
type restoreReadCloser struct {
	replay []byte
	rest   io.ReadCloser
	err    error
}

func (c *restoreReadCloser) Read(p []byte) (int, error) {
	if len(c.replay) > 0 {
		n := copy(p, c.replay)
		c.replay = c.replay[n:]
		return n, nil
	}
	if c.err != nil {
		return 0, c.err
	}
	return c.rest.Read(p)
}

func (c *restoreReadCloser) Close() error {
	return c.rest.Close()
}

// readBounded reads r up to limit+1 bytes and reports whether more
// than limit bytes were available, and any non-EOF read error. The
// returned slice is a copy owned by the caller. When the input
// exceeds the limit all bytes read are returned, so the caller can
// restore them together with the unread remainder. When reading
// fails, the bytes read before the error are returned with the error,
// so the caller can restore them and replay the error instead of
// silently truncating. A read that delivers more than limit bytes
// together with a non-EOF error reports overflow as well as the
// error: the caller must treat it as over the bound, not as a mere
// read failure.
func readBounded(r io.Reader, limit int) ([]byte, bool, error) {
	buf := make([]byte, 0, min(limit+1, 4096))
	tmp := make([]byte, 4096)
	for len(buf) <= limit {
		want := min(len(tmp), limit+1-len(buf))
		n, err := r.Read(tmp[:want])
		if n > 0 {
			buf = append(buf, tmp[:n]...)
		}
		if err != nil {
			if err == io.EOF {
				// A reader may return its last bytes together
				// with EOF: more than limit bytes is still an
				// overflow, even though the read itself ended
				// cleanly.
				return buf, len(buf) > limit, nil
			}
			return buf, len(buf) > limit, err
		}
		if n == 0 {
			return buf, false, errors.New("agent: trace body read made no progress")
		}
	}
	return buf, true, nil
}
