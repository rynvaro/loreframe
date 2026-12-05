package player

import (
	"encoding/json"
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
type requestRecord struct {
	kind    requestKind
	payload string // normalized request fields; for dialogue, the raw input
	done    bool   // true once the terminal outcome is retained

	// Success outcome: the committed event and the committed state
	// snapshot the result was derived from. The PageView is rebuilt
	// from the snapshot on replay, so no view bytes are retained.
	event    *ActionEvent
	snapshot GameState

	// Dialogue success outcome: the reply and the immutable turn
	// snapshot it was produced from.
	reply    *DialogueReply
	turnSnap *TurnSnapshot

	// Failure outcome: the terminal error of a confirmed failure.
	err *RuntimeError
}

// recordBytes measures one record as canonical JSON of its retained
// outcome, for the retained record byte budget.
func (r *requestRecord) recordBytes() int {
	if r == nil || !r.done {
		return 0
	}
	if r.err != nil {
		return len(r.err.Message)
	}
	if r.reply != nil {
		n := len(r.reply.Text)
		if r.turnSnap != nil {
			if data, err := json.Marshal(r.turnSnap); err == nil {
				n += len(data)
			}
		}
		return n
	}
	n := 0
	if r.event != nil {
		n += eventBytes(r.event)
	}
	if data, err := json.Marshal(r.snapshot.Values); err == nil {
		n += len(data)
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
// admitted operation per session; competing operations return busy)
// and is never held across model I/O. mu protects the mutable
// fields and is only held for short critical sections. Lock order
// is always gate, then mu. State is staged on copies and published
// wholesale under mu.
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

	closing       bool // close in progress; admission fenced
	cleanupFailed bool // cleanup failed; admission fenced, retry close only
	lastActivity  time.Time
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
