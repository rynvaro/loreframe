package player

import (
	"encoding/json"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/rynvaro/loreframe/internal/work"
)

// GameState is the logical view of a play session: the current page,
// the typed variable values and the state sequence. Values are
// canonical Go values (bool, int64, float64 or string, as produced
// by work.TypedValue and WorkDefinition.DefaultValues). A GameState
// is a snapshot: Values is always an owned copy, never shared with
// session state.
type GameState struct {
	CurrentPageID string         `json:"currentPageId"`
	Values        map[string]any `json:"values"`
	StateSequence int64          `json:"stateSequence"`
}

// copyValues returns an owned copy of a typed values map. Values
// are scalars, so a shallow copy is a deep copy.
func copyValues(values map[string]any) map[string]any {
	out := make(map[string]any, len(values))
	for k, v := range values {
		out[k] = v
	}
	return out
}

// VariableChange records one variable value change in an action
// event: the value before and after the committed action.
type VariableChange struct {
	Before any `json:"before"`
	After  any `json:"after"`
}

// ActionEvent records one successful action. It is an event record,
// not a second state authority: the authoritative state lives in
// the session, and events are never used to reconstruct it. Failed
// actions create no event. The event sequence is the committed
// StateSequence after the action.
type ActionEvent struct {
	PlaySessionID   string                    `json:"playSessionId"`
	Sequence        int64                     `json:"sequence"`
	SourcePageID    string                    `json:"sourcePageId"`
	ElementID       string                    `json:"elementId"`
	ActionID        string                    `json:"actionId"`
	RequestID       string                    `json:"requestId"`
	BeforePageID    string                    `json:"beforePageId"`
	AfterPageID     string                    `json:"afterPageId"`
	VariableChanges map[string]VariableChange `json:"variableChanges,omitempty"`
	Notifications   []string                  `json:"notifications,omitempty"`
}

// clone returns an owned copy of the event.
func (e *ActionEvent) clone() *ActionEvent {
	if e == nil {
		return nil
	}
	out := *e
	if e.VariableChanges != nil {
		out.VariableChanges = make(map[string]VariableChange, len(e.VariableChanges))
		for k, v := range e.VariableChanges {
			out.VariableChanges[k] = v
		}
	}
	if e.Notifications != nil {
		out.Notifications = append([]string(nil), e.Notifications...)
	}
	return &out
}

// eventBytes measures one event as canonical JSON, for the retained
// event byte budget.
func eventBytes(e *ActionEvent) int {
	data, err := json.Marshal(e)
	if err != nil {
		return 0
	}
	return len(data)
}

// requestKind identifies the operation kind a request record
// belongs to. Actions and dialogue share one session-scoped request
// record space, so a kind is part of the replay identity.
type requestKind string

const (
	requestKindAction   requestKind = "action"
	requestKindDialogue requestKind = "dialogue"
)

// requestRecord is one admitted session-scoped request. It retains
// the terminal outcome, including confirmed failures, so an
// identical retry replays the recorded outcome instead of
// re-executing. A reused ID with a different kind or payload is a
// conflict, not a new record. Records are never evicted while the
// session is usable; the record count and byte budgets bound them
// instead.
//
// The retained content is bounded: requestID and payload are
// bounded at the request boundary, and every outcome field is
// measured by recordBytes. A dialogue record retains only the
// bounded reply plus correlation (state sequence, character and
// page at admission) — never a full TurnSnapshot copy.
type requestRecord struct {
	kind      requestKind
	requestID string // the map key, retained for byte accounting
	payload   string // normalized request fields; for dialogue, the canonical {expectedSequence, input}
	done      bool   // true once the terminal outcome is retained

	// Success outcome: the committed event and the committed state
	// snapshot the result was derived from. The PageView is rebuilt
	// from the snapshot on replay, so no view bytes are retained.
	event    *ActionEvent
	snapshot GameState

	// Dialogue success outcome: the bounded reply plus the
	// correlation needed to replay it. The full TurnSnapshot is
	// preserved through the admitted call only; it is not retained
	// per record.
	reply             *DialogueReply
	dialogueSequence  int64
	dialogueCharacter string
	dialoguePage      string
	dialogueRunID     string // the Axiom Run that produced the reply, for history correlation

	// Failure outcome: the terminal error of a confirmed failure.
	// uncertain is true when the outcome is outcome_unavailable:
	// the admitted operation may or may not have committed, so it
	// must never be re-executed and the session is fenced until
	// T10 reconciliation. uncertainOwn, meaningful only with
	// uncertain, says whether the Run in dialogueRunID was
	// admitted by this turn (true) or was an active reservation
	// observed before admission, or unknown (false): T10 may
	// publish an own Run's reply to the turn, but must never
	// attach a foreign Run's reply to it.
	err          *RuntimeError
	uncertain    bool
	uncertainOwn bool
}

// retainedError is the canonical JSON form of a retained failure.
type retainedError struct {
	Code    string `json:"code"`
	Phase   string `json:"phase"`
	Message string `json:"message"`
}

// retainedDialogue is the canonical JSON form of a retained
// dialogue success: the bounded reply plus correlation.
type retainedDialogue struct {
	Reply     string `json:"reply"`
	Sequence  int64  `json:"sequence"`
	Character string `json:"character"`
	Page      string `json:"page"`
	RunID     string `json:"runId,omitempty"`
}

// retainedRecord is the canonical JSON form of a retained request
// record. recordBytes measures exactly this: every retained field
// (request identity, payload and the full outcome, including the
// snapshot page and sequence) is counted, so the session record
// byte budget bounds the real retained size. A dialogue failure
// also retains its Run correlation (RunID, admission sequence,
// character and page) at the top level, so an uncertain or
// over-budget outcome keeps the exact Run T10 must reconcile even
// though no reply text is retained.
type retainedRecord struct {
	Kind      requestKind       `json:"kind"`
	Request   string            `json:"requestId"`
	Payload   string            `json:"payload"`
	Error     *retainedError    `json:"error,omitempty"`
	Reply     *retainedDialogue `json:"reply,omitempty"`
	Event     *ActionEvent      `json:"event,omitempty"`
	Values    map[string]any    `json:"values,omitempty"`
	Page      string            `json:"page,omitempty"`
	Sequence  int64             `json:"sequence,omitempty"`
	Uncertain bool              `json:"uncertain,omitempty"`
	// UncertainOwn is set only on an uncertain dialogue record:
	// the Run in RunID was admitted by this turn. A foreign or
	// unknown identity omits it.
	UncertainOwn bool   `json:"uncertainOwn,omitempty"`
	RunID        string `json:"runId,omitempty"`
	Character    string `json:"character,omitempty"`
}

// retainedJSON returns the canonical JSON of the retained record.
func (r *requestRecord) retainedJSON() ([]byte, error) {
	rec := retainedRecord{
		Kind:         r.kind,
		Request:      r.requestID,
		Payload:      r.payload,
		Uncertain:    r.uncertain,
		UncertainOwn: r.uncertainOwn,
	}
	if r.err != nil {
		rec.Error = &retainedError{Code: r.err.Code, Phase: r.err.Phase, Message: r.err.Message}
		rec.RunID = r.dialogueRunID
		rec.Sequence = r.dialogueSequence
		rec.Character = r.dialogueCharacter
		rec.Page = r.dialoguePage
	} else if r.reply != nil {
		rec.Reply = &retainedDialogue{
			Reply:     r.reply.Text,
			Sequence:  r.dialogueSequence,
			Character: r.dialogueCharacter,
			Page:      r.dialoguePage,
			RunID:     r.dialogueRunID,
		}
	} else {
		rec.Event = r.event
		rec.Values = r.snapshot.Values
		rec.Page = r.snapshot.CurrentPageID
		rec.Sequence = r.snapshot.StateSequence
	}
	return json.Marshal(rec)
}

// recordBytesFloor sums the retained string lengths plus a fixed
// envelope allowance. It is the fallback when the canonical JSON
// cannot be produced (unreachable for validated retained data);
// it never returns zero for a done record.
func (r *requestRecord) recordBytesFloor() int {
	n := len(string(r.kind)) + len(r.requestID) + len(r.payload) + 64
	if r.err != nil {
		n += len(r.err.Code) + len(r.err.Phase) + len(r.err.Message)
	}
	if r.reply != nil {
		n += len(r.reply.Text) + len(r.dialogueCharacter) + len(r.dialoguePage) + len(r.dialogueRunID) + 16
	}
	if r.err != nil {
		n += len(r.dialogueRunID) + len(r.dialogueCharacter) + len(r.dialoguePage) + 20
	}
	if r.event != nil {
		n += eventBytes(r.event)
	}
	n += len(r.snapshot.Values) * 64
	return n
}

// recordBytes measures one record as canonical JSON of everything
// it retains: request identity, normalized payload and the full
// outcome (event + snapshot values, bounded reply + correlation,
// or error code + phase + message). A failed marshal never counts
// zero: the summed field lengths are used instead.
func (r *requestRecord) recordBytes() int {
	if r == nil || !r.done {
		return 0
	}
	if data, err := r.retainedJSON(); err == nil {
		return len(data)
	}
	return r.recordBytesFloor()
}

// minimalOutcomeBytes measures the largest bounded fallback
// outcome this request can retain: its identity and payload plus
// a short fixed failure. Admission reserves this much before
// creating the record, so a confirmed failure always fits
// afterwards. For dialogue the uncertain fallback is larger than
// the capacity fallback (longer fixed message plus the uncertain
// flag and, for an own admitted Run, the uncertainOwn flag), so
// the reservation covers the maximum of both; an uncertain turn
// then fits without truncation. Both dialogue fallbacks carry the maximum Run correlation (a 32-character Run
// ID plus the admission sequence, character and page at their
// length bounds), so a retained uncertain or over-budget outcome
// never exceeds the reservation either.
func minimalOutcomeBytes(kind requestKind, requestID, payload string) int {
	capacity := &requestRecord{
		kind:      kind,
		requestID: requestID,
		payload:   payload,
		done:      true,
		err:       &RuntimeError{Code: CodeCapacityExceeded, Phase: work.PhaseOperation, Message: "capacity exceeded"},
	}
	n := capacity.recordBytes()
	if kind == requestKindDialogue {
		capacity.dialogueRunID = strings.Repeat("0", 32)
		capacity.dialogueSequence = math.MaxInt64
		capacity.dialogueCharacter = strings.Repeat("c", work.MaxIDLength)
		capacity.dialoguePage = strings.Repeat("p", work.MaxIDLength)
		if c := capacity.recordBytes(); c > n {
			n = c
		}
		uncertain := &requestRecord{
			kind:      kind,
			requestID: requestID,
			payload:   payload,
			done:      true,
			err:       uncertainOutcomeError(),
			uncertain: true,
		}
		uncertain.dialogueRunID = strings.Repeat("0", 32)
		uncertain.dialogueSequence = math.MaxInt64
		uncertain.dialogueCharacter = strings.Repeat("c", work.MaxIDLength)
		uncertain.dialoguePage = strings.Repeat("p", work.MaxIDLength)
		// The worst case is an own admitted Run: the retained
		// JSON then also carries the uncertainOwn flag.
		uncertain.uncertainOwn = true
		if u := uncertain.recordBytes(); u > n {
			n = u
		}
	}
	return n
}

// sessionState is the mutable gameplay state of one session. It is
// only ever replaced wholesale under the session lock, from a
// staged copy, so no partial state is ever visible.
type sessionState struct {
	currentPageID string
	values        map[string]any
	sequence      int64
}

// Session is one play session: a pinned immutable definition plus
// mutable gameplay facts. Sessions are independent: no mutable
// state, request record, event or dialogue identity is shared
// between sessions.
//
// Concurrency: gate is the exclusive logical operation gate (one
// admitted operation per session; competing operations return busy).
// The gate is held across model I/O by design: it serializes the
// session while a turn is in flight, so no second operation can
// start until the turn outcome is recorded. mu protects the mutable
// fields and is only held for short critical sections, never across
// model I/O. Lock order is always gate, then mu; the service mutex
// is never taken while holding the gate, and the gate is never
// taken while holding mu.
//
// Lifecycle flags (closing, cleanupFailed, closed, uncertain) are
// written only while holding the gate (and under mu, so a reader
// without the gate sees a consistent value). They are read either
// under the gate or under mu alone. The registry maps live under
// the service mutex only; a gate holder never touches them, so a
// session removed between lookup and gate acquisition is detected
// by rechecking the flags after acquiring the gate.
type Session struct {
	gate sync.Mutex // exclusive logical operation gate
	mu   sync.Mutex // protects the mutable fields below

	id                string
	workID            string
	revisionID        string
	def               *work.WorkDefinition // pinned, immutable
	dialogueSessionID string

	state       sessionState
	events      []*ActionEvent
	eventBytes  int
	records     map[string]*requestRecord
	recordBytes int
	actionCount int
	turnCount   int

	closing       bool // cleanup executing or its registry update pending; admission fenced
	cleanupFailed bool // cleanup failed; admission fenced, retry close only
	closed        bool // cleanup succeeded; the session is removed or being removed, never resurrected
	uncertain     bool // an admitted dialogue outcome is unreconciled; fenced until T10 reconciliation
	// uncertainRunID is the Axiom Run the unreconciled outcome
	// belongs to, or "" when its identity is unknown (no Run was
	// admitted for it, or the reservation released before its
	// identity could be read). T10 reconciles against exactly
	// this Run when set; an empty value means there is no known
	// Run to reconcile and the fence clears only after verifying
	// the dialogue session has no active Run.
	uncertainRunID string
	// uncertainOwn says whether the Run in uncertainRunID was
	// admitted by the fenced turn itself. T10 may publish an own
	// Run's reply to the turn; a foreign Run's reply must never
	// be attached to it. False covers both the foreign and the
	// unknown cases.
	uncertainOwn bool
	// uncertainRequestID is the request ID of the fenced
	// uncertain turn, so T10 reconciliation resolves exactly that
	// record. Empty when the session is not uncertain.
	uncertainRequestID string
	lastActivity       time.Time
}

// lifecycleState reports the session lifecycle flags. It may be
// called with or without the gate; the flags are read under mu.
func (s *Session) lifecycleState() (closed, fenced, uncertain bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed, s.cleanupFailed, s.uncertain
}

// uncertainRun returns the Axiom Run the session's unreconciled
// outcome belongs to, or "" when its identity is unknown. It
// may be called with or without the gate; the value is read under
// mu.
func (s *Session) uncertainRun() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.uncertainRunID
}

// uncertainOwnRun reports whether the session's unreconciled
// outcome belongs to a Run admitted by the fenced turn itself.
// T10 may publish such a Run's reply to the turn once terminal;
// a false value means the Run was a foreign reservation (or its
// identity is unknown) and its reply must never be attached to
// the turn. It may be called with or without the gate; the value
// is read under mu.
func (s *Session) uncertainOwnRun() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.uncertainOwn
}

// isClosing reports whether a cleanup is executing. It may be
// called with or without the gate; the flag is read under mu.
func (s *Session) isClosing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closing
}

// ID returns the unique play session ID.
func (s *Session) ID() string { return s.id }

// WorkID returns the work this session plays.
func (s *Session) WorkID() string { return s.workID }

// RevisionID returns the exact revision this session is pinned to.
func (s *Session) RevisionID() string { return s.revisionID }

// DialogueSessionID returns the stable dialogue session identity.
// Navigation never changes it.
func (s *Session) DialogueSessionID() string { return s.dialogueSessionID }

// snapshotState returns an owned copy of the committed state. The
// caller must hold s.mu.
func (s *Session) snapshotState() GameState {
	return GameState{
		CurrentPageID: s.state.currentPageID,
		Values:        copyValues(s.state.values),
		StateSequence: s.state.sequence,
	}
}

// touch records activity at now. The caller must hold s.mu.
func (s *Session) touch(now time.Time) {
	s.lastActivity = now
}
