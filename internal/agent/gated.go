package agent

import (
	"context"
	"errors"
	"sync"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/loreframe/internal/admission"
	"github.com/rynvaro/loreframe/internal/player"
	"github.com/rynvaro/loreframe/internal/work"
)

// dialoguePort is the dialogue service plus its reconciliation
// port: the real DialogueAdapter implements both.
type dialoguePort interface {
	player.DialogueService
	player.DialogueReconciler
}

// GatedDialogue wraps a dialogue service with the shared D7
// section 9 admission gate: one concurrent-Run slot and one
// retained-byte reservation per admitted turn. The player wires
// the same wrapper as both its Dialogue and its Reconciler, so a
// reservation charged by SendTurn is settled by exactly one
// terminal reconciliation.
//
// Admission is non-blocking and fail-closed: a fifth concurrent
// Run is rejected immediately with capacity_exceeded, never
// queued. The slot and the reservation are held while the Run is
// in flight, including while its outcome is uncertain: an own
// uncertain outcome keeps both until the player's ReconcileTurn
// (through this wrapper) resolves it. A foreign uncertain outcome
// admitted nothing here, so its reservation is refunded and its
// slot released at once. A terminal outcome settles the
// reservation with the measured retained bytes and releases the
// slot; a pre-Run failure refunds the reservation. The slot for an
// uncertain own Run is tracked by Run ref, so a terminal
// reconciliation releases exactly the slot that Run held — even
// when the reconciliation arrives through another turn's fence.
type GatedDialogue struct {
	inner   dialoguePort
	runtime *Runtime
	gate    *admission.Gate

	mu    sync.Mutex
	slots map[domain.RunRef]func()
}

// NewGatedDialogue builds the wrapper. All three arguments must be
// non-nil.
func NewGatedDialogue(inner dialoguePort, rt *Runtime, gate *admission.Gate) (*GatedDialogue, error) {
	if inner == nil {
		return nil, errors.New("agent: gated dialogue requires a dialogue service")
	}
	if rt == nil {
		return nil, errors.New("agent: gated dialogue requires a runtime")
	}
	if gate == nil {
		return nil, errors.New("agent: gated dialogue requires an admission gate")
	}
	return &GatedDialogue{inner: inner, runtime: rt, gate: gate, slots: make(map[domain.RunRef]func())}, nil
}

var _ player.DialogueService = (*GatedDialogue)(nil)
var _ player.DialogueReconciler = (*GatedDialogue)(nil)

// SendTurn admits one turn through the shared gate and runs it.
// The slot and reservation rules are on GatedDialogue.
func (g *GatedDialogue) SendTurn(ctx context.Context, snap *player.TurnSnapshot) (*player.DialogueReply, error) {
	if snap == nil {
		return nil, &player.RuntimeError{Code: player.CodeExecutionFailed, Phase: work.PhaseOperation, Message: "dialogue turn failed"}
	}
	release, ok := g.gate.TryAcquireRun()
	if !ok {
		return nil, &player.RuntimeError{Code: player.CodeCapacityExceeded, Phase: work.PhaseOperation, Message: "concurrent run capacity reached"}
	}
	// Refresh the host-retained level (trace capture) before
	// reserving: trace bytes do not fit inside the per-Run
	// reservation, so the quota check must see them.
	g.gate.SetHostRetained(snap.DialogueSessionID, g.runtime.MeasureHostRetained(snap.DialogueSessionID))
	if err := g.gate.ReserveRun(snap.DialogueSessionID); err != nil {
		release()
		return nil, &player.RuntimeError{Code: player.CodeCapacityExceeded, Phase: work.PhaseOperation, Message: "retained byte capacity reached"}
	}
	reply, err := g.inner.SendTurn(ctx, snap)
	// An own uncertain outcome means the Run was admitted and may
	// still commit: the slot and the reservation stay held until
	// the player's ReconcileTurn (through this wrapper) resolves
	// it. A foreign or unknown uncertain outcome admitted nothing
	// here — the Run, if any, belongs to another turn and its
	// reservation is charged there — so the reservation is
	// refunded and the slot released at once. A terminal outcome
	// settles the reservation with the measured retained bytes and
	// releases the slot; a pre-Run failure refunds the reservation.
	if re, ok := err.(*player.RuntimeError); ok && re.Code == player.CodeOutcomeUnavailable {
		if re.UncertainOwn && re.RunID != "" {
			g.holdSlot(domain.RunRef{SessionID: snap.DialogueSessionID, RunID: re.RunID}, release)
			return reply, err
		}
		release()
		g.gate.RefundRun(snap.DialogueSessionID)
		return reply, err
	}
	release()
	runID := ""
	if reply != nil {
		runID = reply.RunID
	}
	if runID == "" {
		if re, ok := err.(*player.RuntimeError); ok {
			runID = re.RunID
		}
	}
	if runID != "" {
		// A terminal outcome with a Run identity: the Run was
		// this turn's (the inner service reports only its own
		// Run), so settle its reservation with the measured
		// retained bytes.
		g.settle(snap.DialogueSessionID, runID)
	} else {
		// No Run identity: no Run was admitted by this turn (a
		// pre-Run failure). The inner service reports every
		// admitted Run by its RunID; a non-RuntimeError is a
		// contract violation and is treated the same way.
		g.gate.RefundRun(snap.DialogueSessionID)
	}
	return reply, err
}

// History passes through to the inner service: history is
// read-only inspection and charges no admission.
func (g *GatedDialogue) History(ctx context.Context, dialogueSessionID string) ([]player.DialogueHistoryMessage, error) {
	return g.inner.History(ctx, dialogueSessionID)
}

// CloseSession passes through to the inner service: cleanup is
// not a Run and charges no admission.
func (g *GatedDialogue) CloseSession(ctx context.Context, dialogueSessionID string) error {
	return g.inner.CloseSession(ctx, dialogueSessionID)
}

// ReconcileTurn resolves a fenced uncertain dialogue turn through
// the inner reconciler. When the outcome is terminal it settles
// the Run's reservation with the measured retained bytes and
// releases the slot that Run held, if either is still held here.
// A non-terminal outcome, a reconciler error, or an unknown Run
// holds nothing: the slot and reservation stay with the Run until
// a terminal reconciliation. Settling and releasing are
// idempotent: a Run reconciled twice (once through its own turn's
// fence and once through a busy turn's fence) is settled and
// released exactly once.
func (g *GatedDialogue) ReconcileTurn(ctx context.Context, sessionID, runID string, own bool) (*player.ReconciledTurn, error) {
	res, err := g.inner.ReconcileTurn(ctx, sessionID, runID, own)
	if err != nil || res == nil || !res.Terminal || runID == "" {
		return res, err
	}
	// Settle only when this wrapper actually held the Run's
	// slot: a foreign Run holds no slot here, and settling it
	// would consume an outstanding reservation belonging to
	// another Run of the same session. The slot release reports
	// whether one was held, so a double reconciliation settles
	// exactly once.
	if g.releaseSlot(domain.RunRef{SessionID: sessionID, RunID: runID}) {
		g.settle(sessionID, runID)
	}
	return res, nil
}

// holdSlot records a Run's slot release, to be released by a
// terminal reconciliation of that Run.
func (g *GatedDialogue) holdSlot(ref domain.RunRef, release func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.slots[ref] = release
}

// releaseSlot releases the slot held for ref, if one is held. It
// is idempotent: a second release is a no-op. It reports whether a
// slot was actually released, so the caller settles only a
// reservation this wrapper held.
func (g *GatedDialogue) releaseSlot(ref domain.RunRef) bool {
	g.mu.Lock()
	release, ok := g.slots[ref]
	if ok {
		delete(g.slots, ref)
	}
	g.mu.Unlock()
	if ok {
		release()
	}
	return ok
}

// settle closes one reservation with the measured retained bytes
// of the terminal Run. A measurement failure keeps the reservation
// (settle with zero): the Run's bytes are unknown, so the
// conservative estimate stands — and the session admits nothing
// further, because its totals no longer reflect reality.
func (g *GatedDialogue) settle(sessionID, runID string) {
	measured, err := g.runtime.MeasureRetained(context.Background(), domain.RunRef{SessionID: sessionID, RunID: runID})
	if err != nil {
		measured = 0
		g.gate.FlagMeasurementFailed(sessionID)
	}
	g.gate.SettleRun(sessionID, measured)
	// Refresh the host-retained level: the Run's traces were
	// captured while it ran.
	g.gate.SetHostRetained(sessionID, g.runtime.MeasureHostRetained(sessionID))
}
