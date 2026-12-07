package agent

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/rynvaro/axiom"
	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/axiom/event"
)

// CreatorActivityEvent is deliberately not a kernel event. No provider text,
// arguments, results, raw error, or internal model/tool IDs cross this boundary.
type CreatorActivityEvent struct {
	Sequence int    `json:"sequence"`
	Kind     string `json:"kind"`
	Tool     string `json:"tool,omitempty"`
}

const maxCreatorActivityEvents = 256

// creatorActivitySlot retains only the latest admitted turn. Its lock is
// independent of the session admission gate, so a reader can watch a busy
// session without extending its lifetime or causing session_busy.
type creatorActivitySlot struct {
	mu              sync.Mutex
	requestID       string
	rows            []CreatorActivityEvent
	changed         chan struct{}
	done            bool
	awaitingOutcome bool
	closed          bool
}

func (s *creatorActivitySlot) signal() {
	if s.changed != nil {
		close(s.changed)
		s.changed = nil
	}
}

func (s *creatorActivitySlot) start(requestID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requestID, s.rows, s.done, s.awaitingOutcome = requestID, nil, false, false
	s.append("turn.started", "")
}

func (s *creatorActivitySlot) append(kind, tool string) {
	s.rows = append(s.rows, CreatorActivityEvent{Sequence: len(s.rows) + 1, Kind: kind, Tool: tool})
	s.signal()
}

func (s *creatorActivitySlot) record(requestID, kind, tool string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.requestID != requestID || s.done || s.awaitingOutcome {
		return
	}
	// Reserve space for a gap notice, an uncertain outcome and a confirmed outcome.
	if len(s.rows) == maxCreatorActivityEvents-3 {
		s.append("activity.incomplete", "")
		return
	}
	if len(s.rows) < maxCreatorActivityEvents-3 {
		s.append(kind, tool)
	}
}

func (s *creatorActivitySlot) finish(requestID string, out *CreatorOutcome, pending bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.requestID != requestID || s.done {
		return
	}
	if pending {
		if !s.awaitingOutcome {
			s.awaitingOutcome = true
			s.append("turn.unavailable", "")
		}
		return
	}
	s.done = true
	s.awaitingOutcome = false
	switch {
	case err != nil || out == nil || out.RunStatus != domain.RunStatusCompleted || out.Kind == CreatorOutcomeNoValidCandidate:
		s.append("turn.failed", "")
	case out.Kind == CreatorOutcomeProposalSaved:
		s.append("proposal.saved", "")
	default:
		s.append("turn.completed", "")
	}
}

func (s *creatorActivitySlot) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.rows = nil
	s.signal()
}

// ReadActivity reads a bounded batch and its change notification atomically.
// Callers must close their own stream on context cancellation; watching never
// cancels, admits, or retries the Creator run.
func (m *CreatorSessions) ReadActivity(sessionID, requestID string, after int) ([]CreatorActivityEvent, <-chan struct{}, bool, error) {
	m.mu.Lock()
	sess := m.sessions[sessionID]
	m.mu.Unlock()
	if sess == nil {
		return nil, nil, true, creatorError("session_not_found", "creator session does not exist", domain.RunRef{}, "")
	}
	s := &sess.activity
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, nil, true, creatorError("session_not_found", "creator session does not exist", domain.RunRef{}, "")
	}
	// A positive cursor proves this observer has already seen its turn.
	// Do not keep it waiting for a turn that is no longer retained.
	if s.requestID != requestID && after > 0 {
		return nil, nil, true, nil
	}
	if s.changed == nil {
		s.changed = make(chan struct{})
	}
	if s.requestID != requestID {
		return nil, s.changed, false, nil
	}
	var rows []CreatorActivityEvent
	if after >= 0 && after < len(s.rows) {
		rows = append(rows, s.rows[after:]...)
	}
	return rows, s.changed, s.done, nil
}

func safeCreatorActivityTool(name string) string {
	switch name {
	case ToolListResources, ToolReadResource, ToolSearchAssets, ToolProposeChanges:
		return name
	default:
		return ""
	}
}

// observeCreatorActivity owns the single kernel event reader. It never drives
// execution; the existing Wait/reconcile path still owns the outcome.
func observeCreatorActivity(handle axiom.RunHandle, slot *creatorActivitySlot, requestID string) func() {
	slot.start(requestID)
	stream := handle.Events()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer stream.Close()
		names := make(map[string]string)
		for {
			e, err := stream.Next(ctx)
			if err != nil {
				if !errors.Is(err, io.EOF) && ctx.Err() == nil {
					slot.record(requestID, "activity.incomplete", "")
				}
				return
			}
			switch e.Type {
			case event.EventMessageCompleted:
				if e.Message != nil && e.Message.Role == domain.MessageRoleAssistant {
					clear(names)
					for _, call := range e.Message.ToolCalls {
						names[call.ID] = safeCreatorActivityTool(call.Name)
					}
				}
			case event.EventModelStarted, event.EventModelCompleted:
				slot.record(requestID, string(e.Type), "")
			case event.EventToolStarted, event.EventToolCompleted, event.EventToolFailed:
				slot.record(requestID, string(e.Type), names[e.ToolCallID])
			case event.EventRunCompleted, event.EventRunFailed, event.EventRunCancelled:
				return
			}
		}
	}()
	return func() {
		// After terminal reconciliation the reader should already be
		// drainable. Bound cleanup even if the run outcome is uncertain.
		timer := time.NewTimer(250 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-done:
			cancel()
		case <-timer.C:
			slot.record(requestID, "activity.incomplete", "")
			cancel()
			<-done
		}
	}
}
