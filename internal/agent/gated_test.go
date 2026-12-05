package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/loreframe/internal/admission"
	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/player"
	"github.com/rynvaro/loreframe/internal/work"
)

// fakeInnerDialogue is a deterministic dialogue service plus
// reconciler for the GatedDialogue tests. It can block, fail, or
// return a canned reply; its RunIDs name no real Run, so
// measurement falls back to the reservation.
type fakeInnerDialogue struct {
	mu           sync.Mutex
	calls        int
	sendErr      error
	sendReply    *player.DialogueReply
	blockSend    chan struct{}
	reconcileRes *player.ReconciledTurn
	reconcileErr error
}

func (f *fakeInnerDialogue) SendTurn(ctx context.Context, snap *player.TurnSnapshot) (*player.DialogueReply, error) {
	f.mu.Lock()
	f.calls++
	block := f.blockSend
	err := f.sendErr
	reply := f.sendReply
	f.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err != nil {
		return nil, err
	}
	return reply, nil
}

func (f *fakeInnerDialogue) CloseSession(ctx context.Context, dialogueSessionID string) error {
	return nil
}

func (f *fakeInnerDialogue) History(ctx context.Context, dialogueSessionID string) ([]player.DialogueHistoryMessage, error) {
	return []player.DialogueHistoryMessage{}, nil
}

func (f *fakeInnerDialogue) ReconcileTurn(ctx context.Context, sessionID, runID string, own bool) (*player.ReconciledTurn, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reconcileErr != nil {
		return nil, f.reconcileErr
	}
	if f.reconcileRes != nil {
		return f.reconcileRes, nil
	}
	return &player.ReconciledTurn{Terminal: false}, nil
}

func (f *fakeInnerDialogue) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func newGatedTest(t *testing.T, inner dialoguePort, gate *admission.Gate) (*GatedDialogue, *Runtime) {
	t.Helper()
	fx := newDialogueFixture(t)
	rt, err := NewRuntime(ProviderConfig{
		BaseURL:  fx.server.URL,
		ModelRef: "test-model",
		APIKey:   "test-key",
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	gated, err := NewGatedDialogue(inner, rt, gate)
	if err != nil {
		t.Fatalf("NewGatedDialogue: %v", err)
	}
	return gated, rt
}

func gatedTurn(sessionID string) *player.TurnSnapshot {
	return &player.TurnSnapshot{
		PlaySessionID:     "play-" + sessionID,
		DialogueSessionID: sessionID,
		WorkID:            "work_1",
		RevisionID:        "rev_1",
		CharacterID:       "keeper",
		CurrentPageID:     "chat",
		Input:             "hello",
	}
}

// Reconciling a foreign Run that holds no slot here must not
// settle: settling it would consume an outstanding reservation
// belonging to another Run of the same session.
func TestGatedDialogueForeignReconcileDoesNotSettle(t *testing.T) {
	gate := admission.NewGate(admission.Config{})
	inner := &fakeInnerDialogue{reconcileRes: &player.ReconciledTurn{Terminal: true}}
	gated, _ := newGatedTest(t, inner, gate)
	ctx := context.Background()
	if err := gate.AdmitSession("dlg-1"); err != nil {
		t.Fatal(err)
	}
	// One outstanding reservation for a real Run of this session.
	if err := gate.ReserveRun("dlg-1"); err != nil {
		t.Fatalf("ReserveRun: %v", err)
	}
	// Reconcile a foreign Run that never held a slot here.
	if _, err := gated.ReconcileTurn(ctx, "dlg-1", "run-foreign", false); err != nil {
		t.Fatalf("ReconcileTurn: %v", err)
	}
	// The reservation is still outstanding: a second reservation
	// plus two settles with an excess each must both charge. If
	// the foreign reconcile had settled, the second settle would
	// be a no-op and the total would fall short by the excess.
	if err := gate.ReserveRun("dlg-1"); err != nil {
		t.Fatalf("second ReserveRun: %v", err)
	}
	gate.SettleRun("dlg-1", admission.DefaultReservationBytes+1024)
	gate.SettleRun("dlg-1", admission.DefaultReservationBytes+1024)
	want := int64(2*admission.DefaultReservationBytes + 2048)
	if got := gate.Retained("dlg-1"); got != want {
		t.Fatalf("Retained = %d, want %d (the foreign reconcile consumed a reservation)", got, want)
	}
}

// A Run admitted on a session with prior history measures the
// initial transcript copy: its snapshot carries the history it
// started from, so the quota impact of a late Run's large snapshot
// is charged at settle.
func TestMeasureRetainedIncludesInitialTranscript(t *testing.T) {
	setup := newDialogueSetup(t, false, nil)
	res := setup.start(t)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	reply1, err := setup.svc.SendMessage(ctx, res.SessionID, player.SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	if err != nil {
		t.Fatalf("first SendMessage = %v, want nil", err)
	}
	reply2, err := setup.svc.SendMessage(ctx, res.SessionID, player.SendMessageRequest{RequestID: "d-2", ExpectedStateSequence: 0, Input: "hello again"})
	if err != nil {
		t.Fatalf("second SendMessage = %v, want nil", err)
	}
	m1, err := setup.rt.MeasureRetained(ctx, domain.RunRef{SessionID: res.DialogueSessionID, RunID: reply1.RunID})
	if err != nil {
		t.Fatalf("MeasureRetained first = %v, want nil", err)
	}
	m2, err := setup.rt.MeasureRetained(ctx, domain.RunRef{SessionID: res.DialogueSessionID, RunID: reply2.RunID})
	if err != nil {
		t.Fatalf("MeasureRetained second = %v, want nil", err)
	}
	// The second Run's snapshot carries the first turn's history
	// as its initial transcript, so it measures larger than the
	// first Run's snapshot did.
	if m2 <= m1 {
		t.Fatalf("MeasureRetained second = %d, want more than first %d", m2, m1)
	}
	// Recompute the second measure from the snapshots: the Run
	// snapshot plus the published history copy for that Run.
	snap, err := setup.rt.GetRun(ctx, domain.RunRef{SessionID: res.DialogueSessionID, RunID: reply2.RunID})
	if err != nil {
		t.Fatalf("GetRun = %v, want nil", err)
	}
	session, err := setup.rt.LoadSession(ctx, res.DialogueSessionID)
	if err != nil {
		t.Fatalf("LoadSession = %v, want nil", err)
	}
	want := int64(len(mustMarshalJSON(t, snap)))
	for i := range session.History {
		if session.History[i].RunID == reply2.RunID {
			want += int64(len(mustMarshalJSON(t, session.History[i])))
		}
	}
	if m2 != want {
		t.Fatalf("MeasureRetained second = %d, want %d", m2, want)
	}
}

// A fifth concurrent Run is rejected immediately with
// capacity_exceeded and never reaches the inner service; the slot
// frees when the blocking Run completes.
func TestGatedDialogueConcurrencyLimit(t *testing.T) {
	gate := admission.NewGate(admission.Config{MaxConcurrentRuns: 1})
	inner := &fakeInnerDialogue{
		blockSend: make(chan struct{}),
		sendReply: &player.DialogueReply{Text: "hi", RunID: "run-1"},
	}
	gated, _ := newGatedTest(t, inner, gate)
	if err := gate.AdmitSession("dlg-1"); err != nil {
		t.Fatal(err)
	}
	if err := gate.AdmitSession("dlg-2"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := gated.SendTurn(context.Background(), gatedTurn("dlg-1"))
		done <- err
	}()
	// Wait until the first turn holds the slot.
	deadline := time.Now().Add(5 * time.Second)
	for gate.RunsInFlight() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if gate.RunsInFlight() != 1 {
		t.Fatalf("RunsInFlight = %d, want 1", gate.RunsInFlight())
	}
	_, err := gated.SendTurn(context.Background(), gatedTurn("dlg-2"))
	if err == nil {
		t.Fatal("second SendTurn = nil, want capacity_exceeded")
	}
	re, ok := err.(*player.RuntimeError)
	if !ok || re.Code != player.CodeCapacityExceeded {
		t.Fatalf("second SendTurn = %v, want capacity_exceeded", err)
	}
	if inner.callCount() != 1 {
		t.Fatalf("inner calls = %d, want 1 (the rejected turn never started)", inner.callCount())
	}
	close(inner.blockSend)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("first SendTurn = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first SendTurn did not complete after unblocking")
	}
	if gate.RunsInFlight() != 0 {
		t.Fatalf("RunsInFlight = %d, want 0", gate.RunsInFlight())
	}
	// The first turn's Run is not in the store (the fake inner
	// never creates one), so its settle fails measurement and
	// flags dlg-1: the aggregate stop holds while any flagged
	// session is retained, so a new turn on another session is
	// still rejected even though the slot freed. Releasing the
	// flagged session clears the stop.
	if _, err := gated.SendTurn(context.Background(), gatedTurn("dlg-2")); err == nil {
		t.Fatal("SendTurn with a flagged session retained = nil, want capacity_exceeded (aggregate stop)")
	} else if re, ok := err.(*player.RuntimeError); !ok || re.Code != player.CodeCapacityExceeded {
		t.Fatalf("SendTurn with a flagged session retained = %v, want capacity_exceeded", err)
	}
	gate.ReleaseSession("dlg-1")
	// The slot freed and the stop cleared: a new turn is admitted.
	if _, err := gated.SendTurn(context.Background(), gatedTurn("dlg-2")); err != nil {
		t.Fatalf("SendTurn after release = %v, want nil", err)
	}
}

// A pre-Run failure refunds the reservation and releases the slot.
func TestGatedDialoguePreRunFailureRefunds(t *testing.T) {
	gate := admission.NewGate(admission.Config{})
	inner := &fakeInnerDialogue{sendErr: &player.RuntimeError{Code: player.CodeExecutionFailed, Phase: "operation", Message: "dialogue context cannot be resolved"}}
	gated, _ := newGatedTest(t, inner, gate)
	if err := gate.AdmitSession("dlg-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := gated.SendTurn(context.Background(), gatedTurn("dlg-1")); err == nil {
		t.Fatal("SendTurn = nil, want the inner failure")
	}
	if got := gate.Retained("dlg-1"); got != 0 {
		t.Fatalf("Retained = %d, want 0 (refunded)", got)
	}
	if gate.RunsInFlight() != 0 {
		t.Fatalf("RunsInFlight = %d, want 0", gate.RunsInFlight())
	}
}

// An own uncertain outcome holds the slot and the reservation
// until a terminal reconciliation settles and releases them, and
// a second reconciliation is a no-op.
func TestGatedDialogueUncertainOwnHoldsUntilReconcile(t *testing.T) {
	gate := admission.NewGate(admission.Config{})
	inner := &fakeInnerDialogue{sendErr: &player.RuntimeError{Code: player.CodeOutcomeUnavailable, Phase: "operation", Message: "dialogue outcome is uncertain", RunID: "run-1", UncertainOwn: true}}
	gated, _ := newGatedTest(t, inner, gate)
	if err := gate.AdmitSession("dlg-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := gated.SendTurn(context.Background(), gatedTurn("dlg-1")); err == nil {
		t.Fatal("SendTurn = nil, want outcome_unavailable")
	}
	if gate.RunsInFlight() != 1 {
		t.Fatalf("RunsInFlight = %d, want 1 (the uncertain Run is still in flight)", gate.RunsInFlight())
	}
	if got := gate.Retained("dlg-1"); got != admission.DefaultReservationBytes {
		t.Fatalf("Retained = %d, want the reservation", got)
	}
	// A non-terminal reconciliation holds everything.
	inner.mu.Lock()
	inner.reconcileRes = &player.ReconciledTurn{Terminal: false}
	inner.mu.Unlock()
	if _, err := gated.ReconcileTurn(context.Background(), "dlg-1", "run-1", true); err != nil {
		t.Fatalf("ReconcileTurn non-terminal = %v, want nil", err)
	}
	if gate.RunsInFlight() != 1 {
		t.Fatalf("RunsInFlight = %d, want 1 after non-terminal reconciliation", gate.RunsInFlight())
	}
	// A terminal reconciliation releases the slot and settles the
	// reservation. The fake Run has no stored record, so the
	// measurement fails and the reservation stands.
	inner.mu.Lock()
	inner.reconcileRes = &player.ReconciledTurn{Terminal: true, Reply: &player.DialogueReply{Text: "hi", RunID: "run-1"}}
	inner.mu.Unlock()
	if _, err := gated.ReconcileTurn(context.Background(), "dlg-1", "run-1", true); err != nil {
		t.Fatalf("ReconcileTurn terminal = %v, want nil", err)
	}
	if gate.RunsInFlight() != 0 {
		t.Fatalf("RunsInFlight = %d, want 0 after terminal reconciliation", gate.RunsInFlight())
	}
	if got := gate.Retained("dlg-1"); got != admission.DefaultReservationBytes {
		t.Fatalf("Retained = %d, want the reservation (unmeasurable Run)", got)
	}
	// A second terminal reconciliation settles nothing twice.
	if _, err := gated.ReconcileTurn(context.Background(), "dlg-1", "run-1", true); err != nil {
		t.Fatalf("second ReconcileTurn = %v, want nil", err)
	}
	if got := gate.Retained("dlg-1"); got != admission.DefaultReservationBytes {
		t.Fatalf("Retained = %d, want the reservation after a second reconciliation", got)
	}
}

// A foreign uncertain outcome admitted nothing here: its
// reservation is refunded and its slot released at once.
func TestGatedDialogueForeignRefunds(t *testing.T) {
	gate := admission.NewGate(admission.Config{})
	inner := &fakeInnerDialogue{sendErr: &player.RuntimeError{Code: player.CodeOutcomeUnavailable, Phase: "operation", Message: "dialogue outcome is uncertain", RunID: "run-9", UncertainOwn: false}}
	gated, _ := newGatedTest(t, inner, gate)
	if err := gate.AdmitSession("dlg-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := gated.SendTurn(context.Background(), gatedTurn("dlg-1")); err == nil {
		t.Fatal("SendTurn = nil, want outcome_unavailable")
	}
	if gate.RunsInFlight() != 0 {
		t.Fatalf("RunsInFlight = %d, want 0 (the foreign Run is not ours)", gate.RunsInFlight())
	}
	if got := gate.Retained("dlg-1"); got != 0 {
		t.Fatalf("Retained = %d, want 0 (refunded)", got)
	}
}

// A session that exhausts its retained-byte quota rejects the next
// Run with capacity_exceeded before any model call.
func TestGatedDialogueSessionByteQuota(t *testing.T) {
	gate := admission.NewGate(admission.Config{MaxSessionRetainedBytes: admission.DefaultReservationBytes})
	inner := &fakeInnerDialogue{sendReply: &player.DialogueReply{Text: "hi", RunID: "run-1"}}
	gated, _ := newGatedTest(t, inner, gate)
	if err := gate.AdmitSession("dlg-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := gated.SendTurn(context.Background(), gatedTurn("dlg-1")); err != nil {
		t.Fatalf("first SendTurn = %v, want nil", err)
	}
	_, err := gated.SendTurn(context.Background(), gatedTurn("dlg-1"))
	if err == nil {
		t.Fatal("second SendTurn = nil, want capacity_exceeded")
	}
	re, ok := err.(*player.RuntimeError)
	if !ok || re.Code != player.CodeCapacityExceeded {
		t.Fatalf("second SendTurn = %v, want capacity_exceeded", err)
	}
	if inner.callCount() != 1 {
		t.Fatalf("inner calls = %d, want 1 (the rejected turn never started)", inner.callCount())
	}
}

// NewGatedDialogue rejects nil dependencies.
func TestNewGatedDialogueValidation(t *testing.T) {
	gate := admission.NewGate(admission.Config{})
	inner := &fakeInnerDialogue{}
	_, rt := newGatedTest(t, inner, gate)
	if _, err := NewGatedDialogue(nil, rt, gate); err == nil {
		t.Error("nil inner = nil, want an error")
	}
	if _, err := NewGatedDialogue(inner, nil, gate); err == nil {
		t.Error("nil runtime = nil, want an error")
	}
	if _, err := NewGatedDialogue(inner, rt, nil); err == nil {
		t.Error("nil gate = nil, want an error")
	}
}

// MeasureRetained measures the Run snapshot plus the published
// history copy, through a real Run.
func TestMeasureRetained(t *testing.T) {
	setup := newDialogueSetup(t, false, nil)
	res := setup.start(t)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	reply, err := setup.svc.SendMessage(ctx, res.SessionID, player.SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"})
	if err != nil {
		t.Fatalf("SendMessage = %v, want nil", err)
	}
	ref := domain.RunRef{SessionID: res.DialogueSessionID, RunID: reply.RunID}
	measured, err := setup.rt.MeasureRetained(ctx, ref)
	if err != nil {
		t.Fatalf("MeasureRetained = %v, want nil", err)
	}
	if measured <= 0 {
		t.Fatalf("MeasureRetained = %d, want positive", measured)
	}
	if measured > CreatorRunRetainedReservationBytes {
		t.Fatalf("MeasureRetained = %d, want at most the reservation", measured)
	}
	// The measure is the Run snapshot plus the published history
	// copy: recompute it from the snapshots.
	snap, err := setup.rt.GetRun(ctx, ref)
	if err != nil {
		t.Fatalf("GetRun = %v, want nil", err)
	}
	session, err := setup.rt.LoadSession(ctx, ref.SessionID)
	if err != nil {
		t.Fatalf("LoadSession = %v, want nil", err)
	}
	want := int64(len(mustMarshalJSON(t, snap)))
	for i := range session.History {
		if session.History[i].RunID == ref.RunID {
			want += int64(len(mustMarshalJSON(t, session.History[i])))
		}
	}
	if measured != want {
		t.Fatalf("MeasureRetained = %d, want %d", measured, want)
	}
	if _, err := setup.rt.MeasureRetained(ctx, domain.RunRef{SessionID: "missing", RunID: "missing"}); !isNotFound(err) {
		t.Fatalf("MeasureRetained missing = %v, want not_found", err)
	}
}

func mustMarshalJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal = %v, want nil", err)
	}
	return raw
}

// A real turn through the wrapper settles its reservation with the
// measured retained bytes: the measured representation is below
// the reservation, so the reservation stands.
func TestGatedDialogueRealTurnSettles(t *testing.T) {
	cat, err := assets.Load(filepath.Join("..", "..", "assets", "catalog.json"))
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "works", "quiet-bookshop", "work.json"))
	if err != nil {
		t.Fatal(err)
	}
	def, err := work.DecodeAndValidate(data, cat)
	if err != nil {
		t.Fatalf("fixture definition: %v", err)
	}
	fx := newDialogueFixture(t)
	rt, err := NewRuntime(ProviderConfig{
		BaseURL:  fx.server.URL,
		ModelRef: "test-model",
		APIKey:   "test-key",
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	reader := newTestRevisionReader()
	reader.put(&player.Revision{WorkID: "work_1", RevisionID: "rev_1", Definition: def})
	adapter, err := NewDialogueAdapter(rt, reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	gate := admission.NewGate(admission.Config{})
	gated, err := NewGatedDialogue(adapter, rt, gate)
	if err != nil {
		t.Fatalf("NewGatedDialogue: %v", err)
	}
	var idMu sync.Mutex
	idCounter := 0
	svc, err := player.NewService(reader, player.Config{
		Dialogue:   gated,
		Reconciler: gated,
		Admission:  gate,
		Catalog:    cat,
		NewSessionID: func() (string, error) {
			idMu.Lock()
			defer idMu.Unlock()
			idCounter++
			return fmt.Sprintf("play-%d", idCounter), nil
		},
	})
	if err != nil {
		t.Fatalf("player.NewService: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	res, err := svc.Start(ctx, player.StartRequest{WorkID: "work_1", RevisionID: "rev_1", RequestID: "start-1"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := svc.SendMessage(ctx, res.SessionID, player.SendMessageRequest{RequestID: "d-1", ExpectedStateSequence: 0, Input: "hello"}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if gate.RunsInFlight() != 0 {
		t.Fatalf("RunsInFlight = %d, want 0", gate.RunsInFlight())
	}
	// The reservation stands (the measured representation is below
	// it), and the host level — the turn's captured traces — is
	// accounted on top of it.
	if got, want := gate.Retained(res.DialogueSessionID), admission.DefaultReservationBytes+rt.MeasureHostRetained(res.DialogueSessionID); got != want {
		t.Fatalf("Retained = %d, want the reservation plus the host level %d", got, want)
	}
	if gate.SessionCount() != 1 {
		t.Fatalf("SessionCount = %d, want 1", gate.SessionCount())
	}
	// Reconciliation of a non-uncertain session is a no-op.
	if _, err := svc.Feed(ctx, res.SessionID, 0, ""); err != nil {
		t.Fatalf("Feed: %v", err)
	}
	if err := svc.Close(ctx, res.SessionID); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if gate.SessionCount() != 0 {
		t.Fatalf("SessionCount = %d, want 0 after Close", gate.SessionCount())
	}
	if got := gate.Retained(res.DialogueSessionID); got != 0 {
		t.Fatalf("Retained = %d, want 0 after Close", got)
	}
}
