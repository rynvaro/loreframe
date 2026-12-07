package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/loreframe/internal/admission"
	"github.com/rynvaro/loreframe/internal/work"
)

func newTestCreatorSessions(t *testing.T, env *creatorTestEnv, gate *admission.Gate) *CreatorSessions {
	t.Helper()
	if gate == nil {
		gate = admission.NewGate(admission.Config{})
	}
	mgr, err := NewCreatorSessions(env.svc, env.rt, gate, nil, 0, nil)
	if err != nil {
		t.Fatalf("NewCreatorSessions: %v", err)
	}
	return mgr
}

func creatorInput(workID, baseRev, requestID, input string) CreatorMessageInput {
	return CreatorMessageInput{WorkID: workID, BaseRevisionID: baseRev, RequestID: requestID, Input: input}
}

// Create reserves a shared session slot; Close releases it, and a
// second Close reports session_not_found.
func TestCreatorSessionsCreateAndClose(t *testing.T) {
	env := newCreatorTestEnv(t)
	gate := admission.NewGate(admission.Config{})
	mgr := newTestCreatorSessions(t, env, gate)
	ctx := context.Background()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if id == "" {
		t.Fatal("session ID is empty")
	}
	if gate.SessionCount() != 1 {
		t.Fatalf("SessionCount = %d, want 1", gate.SessionCount())
	}
	if _, err := mgr.Create(ctx, "", "req-create"); !isCreatorError(err, "invalid_input") {
		t.Fatalf("Create empty work = %v, want invalid_input", err)
	}
	if _, err := mgr.Create(ctx, env.workID, ""); !isCreatorError(err, "invalid_input") {
		t.Fatalf("Create empty request ID = %v, want invalid_input", err)
	}
	if _, err := mgr.Create(ctx, env.workID, strings.Repeat("x", work.MaxRequestIDLength+1)); !isCreatorError(err, "invalid_input") {
		t.Fatalf("Create overlong request ID = %v, want invalid_input", err)
	}
	if err := mgr.Close(ctx, id); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if gate.SessionCount() != 0 {
		t.Fatalf("SessionCount = %d, want 0 after Close", gate.SessionCount())
	}
	if err := mgr.Close(ctx, id); !isCreatorError(err, "session_not_found") {
		t.Fatalf("second Close = %v, want session_not_found", err)
	}
	if err := mgr.Close(ctx, "missing"); !isCreatorError(err, "session_not_found") {
		t.Fatalf("Close missing = %v, want session_not_found", err)
	}
}

// A creator message runs to a saved proposal, counts one attempt,
// and holds one reservation.
func TestCreatorSessionsSendMessage(t *testing.T) {
	env := newCreatorTestEnv(t)
	gate := admission.NewGate(admission.Config{})
	mgr := newTestCreatorSessions(t, env, gate)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	out, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "creator propose"))
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if out.Kind != CreatorOutcomeProposalSaved || out.Proposal == nil {
		t.Fatalf("outcome = %+v, want proposal_saved", out)
	}
	if out.Proposal.SourceSessionID != id || out.Proposal.RequestID != "req-1" {
		t.Fatalf("proposal = %+v, want this session and request", out.Proposal)
	}
	info, err := mgr.Get(id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if info.Attempts != 1 {
		t.Fatalf("Attempts = %d, want 1", info.Attempts)
	}
	if got := gate.Retained(id); got != admission.DefaultReservationBytes {
		t.Fatalf("Retained = %d, want the reservation", got)
	}
	if gate.RunsInFlight() != 0 {
		t.Fatalf("RunsInFlight = %d, want 0", gate.RunsInFlight())
	}
}

// A message for another work is rejected before any model call.
func TestCreatorSessionsWorkBinding(t *testing.T) {
	env := newCreatorTestEnv(t)
	mgr := newTestCreatorSessions(t, env, nil)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	before := env.fixture.count()
	if _, err := mgr.SendMessage(ctx, id, creatorInput("work-other", env.baseRev.ID, "req-1", "creator propose")); !isCreatorError(err, "invalid_input") {
		t.Fatalf("SendMessage other work = %v, want invalid_input", err)
	}
	if env.fixture.count() != before {
		t.Fatal("a work-binding rejection made a model call")
	}
}

// A missing session replays a durably saved proposal without a
// model call, and reports session_not_found otherwise. This is the
// restart path: the manager is rebuilt over the same store.
func TestCreatorSessionsReplayAfterRestart(t *testing.T) {
	env := newCreatorTestEnv(t)
	gate := admission.NewGate(admission.Config{})
	mgr := newTestCreatorSessions(t, env, gate)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	out, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "creator propose"))
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if out.Kind != CreatorOutcomeProposalSaved {
		t.Fatalf("outcome = %+v, want proposal_saved", out)
	}
	// Simulate a restart: a fresh manager and gate over the same
	// store and runtime. The session is gone, but the proposal is
	// durable.
	mgr2 := newTestCreatorSessions(t, env, admission.NewGate(admission.Config{}))
	before := env.fixture.count()
	replayed, err := mgr2.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "creator propose"))
	if err != nil {
		t.Fatalf("replay SendMessage: %v", err)
	}
	if replayed.Kind != CreatorOutcomeProposalSaved || replayed.Proposal == nil {
		t.Fatalf("replayed = %+v, want proposal_saved", replayed)
	}
	if replayed.Proposal.ID != out.Proposal.ID {
		t.Fatalf("replayed proposal = %s, want the original %s", replayed.Proposal.ID, out.Proposal.ID)
	}
	if replayed.Ref != out.Ref {
		t.Fatalf("replayed ref = %+v, want the original %+v", replayed.Ref, out.Ref)
	}
	if env.fixture.count() != before {
		t.Fatal("the durable replay made a model call")
	}
	// An unsaved request on the missing session is not found.
	if _, err := mgr2.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-2", "creator propose")); !isCreatorError(err, "session_not_found") {
		t.Fatalf("SendMessage missing session = %v, want session_not_found", err)
	}
	if env.fixture.count() != before {
		t.Fatal("a missing-session request made a model call")
	}
}

// A durable replay does not count as an attempt and does not
// reserve bytes.
func TestCreatorSessionsReplayCountsNoAttempt(t *testing.T) {
	env := newCreatorTestEnv(t)
	gate := admission.NewGate(admission.Config{})
	mgr := newTestCreatorSessions(t, env, gate)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "creator propose")); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if _, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "creator propose")); err != nil {
		t.Fatalf("replay SendMessage: %v", err)
	}
	info, err := mgr.Get(id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if info.Attempts != 1 {
		t.Fatalf("Attempts = %d, want 1 (the replay counts nothing)", info.Attempts)
	}
	if got := gate.Retained(id); got != admission.DefaultReservationBytes {
		t.Fatalf("Retained = %d, want one reservation", got)
	}
}

// 32 admitted Runs exhaust the per-conversation attempt cap; the
// 33rd is rejected before any model call.
func TestCreatorSessionsAttemptCap(t *testing.T) {
	env := newCreatorTestEnv(t)
	gate := admission.NewGate(admission.Config{})
	mgr := newTestCreatorSessions(t, env, gate)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	for i := 0; i < MaxCreatorAttemptsPerSession; i++ {
		reqID := fmt.Sprintf("req-cap-%d", i)
		if _, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, reqID, "hello")); err != nil {
			t.Fatalf("SendMessage %d: %v", i, err)
		}
	}
	if env.fixture.count() != MaxCreatorAttemptsPerSession {
		t.Fatalf("model calls = %d, want %d", env.fixture.count(), MaxCreatorAttemptsPerSession)
	}
	if _, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-cap-32", "hello")); !isCreatorError(err, "capacity_exceeded") {
		t.Fatalf("33rd SendMessage = %v, want capacity_exceeded", err)
	}
	if env.fixture.count() != MaxCreatorAttemptsPerSession {
		t.Fatalf("model calls = %d, want still %d", env.fixture.count(), MaxCreatorAttemptsPerSession)
	}
}

// A fifth concurrent Run is rejected with capacity_exceeded while
// a Run is in flight on another session; the slot frees when that
// Run ends.
func TestCreatorSessionsConcurrentRunLimit(t *testing.T) {
	env := newCreatorTestEnv(t)
	gate := admission.NewGate(admission.Config{MaxConcurrentRuns: 1})
	mgr := newTestCreatorSessions(t, env, gate)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id1, err := mgr.Create(ctx, env.workID, "req-create-1")
	if err != nil {
		t.Fatalf("Create 1: %v", err)
	}
	id2, err := mgr.Create(ctx, env.workID, "req-create-2")
	if err != nil {
		t.Fatalf("Create 2: %v", err)
	}
	blockCtx, blockCancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		_, err := mgr.SendMessage(blockCtx, id1, creatorInput(env.workID, env.baseRev.ID, "req-block", "block please"))
		done <- err
	}()
	// Wait until the provider request is actually in flight, then
	// cancel the wait. The Run must terminate as Cancelled and
	// reconcile to a confirmed model failure. Waiting only for the
	// Run slot is not enough: the slot is acquired before the
	// pre-Run checks, and a cancel during those checks correctly
	// returns context.Canceled with no Run admitted.
	deadline := time.Now().Add(10 * time.Second)
	for env.fixture.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if env.fixture.count() == 0 {
		t.Fatal("provider request did not arrive")
	}
	if gate.RunsInFlight() != 1 {
		t.Fatalf("RunsInFlight = %d, want 1", gate.RunsInFlight())
	}
	if _, err := mgr.SendMessage(ctx, id2, creatorInput(env.workID, env.baseRev.ID, "req-2", "hello")); !isCreatorError(err, "capacity_exceeded") {
		t.Fatalf("concurrent SendMessage = %v, want capacity_exceeded", err)
	}
	// Release the blocked Run: cancelling the wait cancels the
	// Run, and the fixture unblocks.
	blockCancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("blocked SendMessage = nil, want the cancelled Run's failure")
		}
		if !isCreatorError(err, "model_failed") {
			t.Fatalf("blocked SendMessage = %v, want model_failed", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("blocked SendMessage did not complete after cancel")
	}
	if gate.RunsInFlight() != 0 {
		t.Fatalf("RunsInFlight = %d, want 0", gate.RunsInFlight())
	}
	// The slot freed: a new message is admitted.
	if _, err := mgr.SendMessage(ctx, id2, creatorInput(env.workID, env.baseRev.ID, "req-3", "hello")); err != nil {
		t.Fatalf("SendMessage after release = %v, want nil", err)
	}
}

// An uncertain creator outcome is retained with its staging and
// finalizes exactly once on a same-request retry, without a new
// model call. The Run is started directly with a staging the test
// owns, so its proposal was never saved; the pending outcome is
// then injected white-box with a real slot and reservation held
// for it.
func TestCreatorSessionsPendingFinalizesOnce(t *testing.T) {
	env := newCreatorTestEnv(t)
	gate := admission.NewGate(admission.Config{})
	mgr := newTestCreatorSessions(t, env, gate)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// A real completed creator Run in this session, started
	// directly with a staging the test owns. Its proposal was
	// never saved: finalization is what the pending outcome is
	// for.
	staging := newCreatorStaging(env.baseRev.Definition, testCreatorCatalog(t))
	registry, err := creatorRegistry(staging)
	if err != nil {
		t.Fatalf("creatorRegistry: %v", err)
	}
	model := env.rt.CreatorModel(creatorEnricher("creator propose", creatorContextBlock(env.workID, env.baseRev.ID, nil, env.baseRev.Definition)))
	handle, err := env.rt.StartRun(ctx, model, registry, domain.RunRequest{
		SessionID: id,
		Agent:     CreatorAgent(env.rt.Config().ModelRef, creatorInstructions(env.workID, env.baseRev.ID, nil), creatorToolNames),
		Input:     "creator propose",
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	if _, err := handle.Wait(ctx); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	// Retain the pending outcome for the Run's request, with a
	// real slot and reservation held for it.
	release, ok := gate.TryAcquireRun()
	if !ok {
		t.Fatal("TryAcquireRun = false, want a slot")
	}
	if err := gate.ReserveRun(id); err != nil {
		t.Fatalf("ReserveRun: %v", err)
	}
	pending := &pendingCreatorOutcome{
		req: CreatorMessageRequest{
			SessionID: id, WorkID: env.workID, BaseRevisionID: env.baseRev.ID,
			RequestID: "req-pending", Input: "creator propose",
		},
		ref:     handle.Ref(),
		staging: staging,
		model:   model,
	}
	mgr.mu.Lock()
	sess := mgr.sessions[id]
	mgr.mu.Unlock()
	sess.gate.Lock()
	sess.pending = &retainedPending{pending: pending, requestID: "req-pending", release: release}
	sess.gate.Unlock()
	before := env.fixture.count()
	// A same-request retry finalizes the pending Run once: the
	// proposal is saved, no new model call is made, and the slot
	// and reservation settle.
	out, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-pending", "creator propose"))
	if err != nil {
		t.Fatalf("retry SendMessage: %v", err)
	}
	if out.Kind != CreatorOutcomeProposalSaved || out.Proposal == nil {
		t.Fatalf("outcome = %+v, want proposal_saved", out)
	}
	if out.Proposal.RequestID != "req-pending" {
		t.Fatalf("proposal RequestID = %q, want req-pending", out.Proposal.RequestID)
	}
	if out.Ref != handle.Ref() {
		t.Fatalf("outcome ref = %+v, want %+v", out.Ref, handle.Ref())
	}
	if env.fixture.count() != before {
		t.Fatal("finalizing the pending outcome made a model call")
	}
	if gate.RunsInFlight() != 0 {
		t.Fatalf("RunsInFlight = %d, want 0 after finalization", gate.RunsInFlight())
	}
	// A further retry replays the now-saved proposal durably.
	replayed, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-pending", "creator propose"))
	if err != nil {
		t.Fatalf("second retry: %v", err)
	}
	if replayed.Proposal == nil || replayed.Proposal.ID != out.Proposal.ID {
		t.Fatalf("replayed = %+v, want the finalized proposal %s", replayed, out.Proposal.ID)
	}
	if env.fixture.count() != before {
		t.Fatal("the durable replay made a model call")
	}
}

// A stale base is rejected before any model call and counts no
// attempt.
func TestCreatorSessionsStaleBaseCountsNoAttempt(t *testing.T) {
	env := newCreatorTestEnv(t)
	gate := admission.NewGate(admission.Config{})
	mgr := newTestCreatorSessions(t, env, gate)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	before := env.fixture.count()
	if _, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, "rev-old", "req-1", "creator propose")); !isCreatorError(err, "stale_revision") {
		t.Fatalf("SendMessage stale base = %v, want stale_revision", err)
	}
	if env.fixture.count() != before {
		t.Fatal("a stale-base rejection made a model call")
	}
	info, err := mgr.Get(id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if info.Attempts != 0 {
		t.Fatalf("Attempts = %d, want 0", info.Attempts)
	}
	if got := gate.Retained(id); got != 0 {
		t.Fatalf("Retained = %d, want 0 (refunded)", got)
	}
}

// Idle sessions expire; the sweeper reports failures and keeps the
// rest. A clock is injected through the manager constructor.
func TestCreatorSessionsExpireIdle(t *testing.T) {
	env := newCreatorTestEnv(t)
	gate := admission.NewGate(admission.Config{})
	now := time.Now()
	clock := func() time.Time { return now }
	mgr, err := NewCreatorSessions(env.svc, env.rt, gate, clock, time.Minute, nil)
	if err != nil {
		t.Fatalf("NewCreatorSessions: %v", err)
	}
	ctx := context.Background()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	now = now.Add(30 * time.Second)
	if failed := mgr.ExpireIdle(ctx); len(failed) != 0 {
		t.Fatalf("ExpireIdle early = %v, want none", failed)
	}
	if _, err := mgr.Get(id); err != nil {
		t.Fatalf("Get before expiry: %v", err)
	}
	now = now.Add(31 * time.Second)
	if failed := mgr.ExpireIdle(ctx); len(failed) != 0 {
		t.Fatalf("ExpireIdle = %v, want none", failed)
	}
	if _, err := mgr.Get(id); !isCreatorError(err, "session_not_found") {
		t.Fatalf("Get after expiry = %v, want session_not_found", err)
	}
	if gate.SessionCount() != 0 {
		t.Fatalf("SessionCount = %d, want 0 after expiry", gate.SessionCount())
	}
}

// NewCreatorSessions rejects nil dependencies.
func TestNewCreatorSessionsValidation(t *testing.T) {
	env := newCreatorTestEnv(t)
	gate := admission.NewGate(admission.Config{})
	if _, err := NewCreatorSessions(nil, env.rt, gate, nil, 0, nil); err == nil {
		t.Error("nil creator = nil, want an error")
	}
	if _, err := NewCreatorSessions(env.svc, nil, gate, nil, 0, nil); err == nil {
		t.Error("nil runtime = nil, want an error")
	}
	if _, err := NewCreatorSessions(env.svc, env.rt, nil, nil, 0, nil); err == nil {
		t.Error("nil gate = nil, want an error")
	}
}

// A same-requestId creator creation retry returns the original
// session ID and reserves no second shared slot (D7 section 4).
func TestCreatorSessionsCreateIdempotent(t *testing.T) {
	env := newCreatorTestEnv(t)
	gate := admission.NewGate(admission.Config{})
	mgr := newTestCreatorSessions(t, env, gate)
	ctx := context.Background()
	id, err := mgr.Create(ctx, env.workID, "req-create-idem")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	same, err := mgr.Create(ctx, env.workID, "req-create-idem")
	if err != nil {
		t.Fatalf("retry Create: %v", err)
	}
	if same != id {
		t.Fatalf("retry Create = %q, want the original %q", same, id)
	}
	if gate.SessionCount() != 1 {
		t.Fatalf("SessionCount = %d, want 1 after the replay", gate.SessionCount())
	}
}

// The same creation request ID with a different work conflicts
// instead of replaying (D7 section 4).
func TestCreatorSessionsCreateIdempotencyConflict(t *testing.T) {
	env := newCreatorTestEnv(t)
	mgr := newTestCreatorSessions(t, env, nil)
	ctx := context.Background()
	if _, err := mgr.Create(ctx, env.workID, "req-create-conflict"); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := mgr.Create(ctx, "work-other", "req-create-conflict"); !isCreatorError(err, "idempotency_conflict") {
		t.Fatalf("Create other work = %v, want idempotency_conflict", err)
	}
}

// A creation retry after the session closed reports
// session_closed instead of resurrecting the session (D7
// section 4).
func TestCreatorSessionsCreateRetryAfterClose(t *testing.T) {
	env := newCreatorTestEnv(t)
	mgr := newTestCreatorSessions(t, env, nil)
	ctx := context.Background()
	id, err := mgr.Create(ctx, env.workID, "req-create-closed")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := mgr.Close(ctx, id); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := mgr.Create(ctx, env.workID, "req-create-closed"); !isCreatorError(err, "session_closed") {
		t.Fatalf("retry after close = %v, want session_closed", err)
	}
}

// Once the bound evicts a removed session's creation record there
// is no deduplication promise for that request ID (D7 section 4):
// a retry creates a fresh session. A live session's record is
// never evicted, so its retry still replays.
func TestCreatorSessionsCreateRecordEviction(t *testing.T) {
	env := newCreatorTestEnv(t)
	mgr := newTestCreatorSessions(t, env, nil)
	ctx := context.Background()
	first, err := mgr.Create(ctx, env.workID, "req-evict-first")
	if err != nil {
		t.Fatalf("Create first: %v", err)
	}
	if err := mgr.Close(ctx, first); err != nil {
		t.Fatalf("Close first: %v", err)
	}
	// Fill the record bound with closed sessions: each close
	// releases its shared slot, so only the record bound stops
	// the fill. The first record is the oldest dead one and is
	// evicted by the last creation.
	for i := 0; i < DefaultCreatorMaxCreationRecords; i++ {
		id, err := mgr.Create(ctx, env.workID, fmt.Sprintf("req-evict-%d", i))
		if err != nil {
			t.Fatalf("Create %d: %v", i, err)
		}
		if err := mgr.Close(ctx, id); err != nil {
			t.Fatalf("Close %d: %v", i, err)
		}
	}
	fresh, err := mgr.Create(ctx, env.workID, "req-evict-first")
	if err != nil {
		t.Fatalf("retry evicted Create: %v", err)
	}
	if fresh == first {
		t.Fatalf("retry evicted Create = %q, want a fresh session ID", fresh)
	}
	if _, err := mgr.Get(fresh); err != nil {
		t.Fatalf("Get fresh session: %v", err)
	}
	// The newest closed record is still retained: its retry
	// reports session_closed instead of creating a session.
	if _, err := mgr.Create(ctx, env.workID, fmt.Sprintf("req-evict-%d", DefaultCreatorMaxCreationRecords-1)); !isCreatorError(err, "session_closed") {
		t.Fatalf("retry retained closed Create = %v, want session_closed", err)
	}
}

// A completed plain answer is retained by request identity: an
// identical retry replays the recorded answer without a new model
// call. (Review #41 finding 1 reproduction: only durable proposals
// and one pending request ID were retained before.)
func TestCreatorSessionsRequestOutcomeReplayAnswer(t *testing.T) {
	env := newCreatorTestEnv(t)
	mgr := newTestCreatorSessions(t, env, nil)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	out, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "creator no proposal"))
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if out.Kind != CreatorOutcomeAnswer || out.Reply == "" {
		t.Fatalf("outcome = %+v, want an answer", out)
	}
	before := env.fixture.count()
	replayed, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "creator no proposal"))
	if err != nil {
		t.Fatalf("retry SendMessage: %v", err)
	}
	if replayed.Kind != CreatorOutcomeAnswer || replayed.Reply != out.Reply {
		t.Fatalf("replayed = %+v, want the recorded answer %q", replayed, out.Reply)
	}
	if replayed.Ref != out.Ref {
		t.Fatalf("replayed ref = %+v, want the original %+v", replayed.Ref, out.Ref)
	}
	if env.fixture.count() != before {
		t.Fatalf("provider requests = %d, want %d (the retry made a model call)", env.fixture.count(), before)
	}
}

// A measurement failure flags the session: its totals no longer
// reflect reality, so the next message is rejected with
// capacity_exceeded without a new model call.
func TestCreatorSessionsMeasurementFailureFlagsSession(t *testing.T) {
	env := newCreatorTestEnv(t)
	gate := admission.NewGate(admission.Config{})
	mgr := newTestCreatorSessions(t, env, gate)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// Settle a Run that was never admitted: measurement fails
	// (the Run does not exist), so the session is flagged.
	mgr.settle(id, "run-missing", 0)
	before := env.fixture.count()
	_, err = mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "creator no proposal"))
	if !isCreatorError(err, "capacity_exceeded") {
		t.Fatalf("SendMessage after measurement failure = %v, want capacity_exceeded", err)
	}
	if env.fixture.count() != before {
		t.Fatalf("provider requests = %d, want %d (the rejected message made a model call)", env.fixture.count(), before)
	}
}

// A completed Run whose final proposal attempt failed is retained
// by request identity: an identical retry replays the recorded
// no_valid_candidate outcome (with its diagnostic) without a new
// model call.
func TestCreatorSessionsRequestOutcomeReplayNoValidCandidate(t *testing.T) {
	env := newCreatorTestEnv(t)
	mgr := newTestCreatorSessions(t, env, nil)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	out, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "creator propose bad then chat"))
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if out.Kind != CreatorOutcomeNoValidCandidate || out.Diagnostic == "" {
		t.Fatalf("outcome = %+v, want no_valid_candidate with a diagnostic", out)
	}
	before := env.fixture.count()
	replayed, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "creator propose bad then chat"))
	if err != nil {
		t.Fatalf("retry SendMessage: %v", err)
	}
	if replayed.Kind != CreatorOutcomeNoValidCandidate || replayed.Diagnostic != out.Diagnostic {
		t.Fatalf("replayed = %+v, want the recorded no_valid_candidate %q", replayed, out.Diagnostic)
	}
	if replayed.Ref != out.Ref {
		t.Fatalf("replayed ref = %+v, want the original %+v", replayed.Ref, out.Ref)
	}
	if env.fixture.count() != before {
		t.Fatalf("provider requests = %d, want %d (the retry made a model call)", env.fixture.count(), before)
	}
}

// A terminal model failure is retained by request identity: an
// identical retry replays the recorded failure without a new model
// call.
func TestCreatorSessionsRequestOutcomeReplayFailure(t *testing.T) {
	env := newCreatorTestEnv(t)
	mgr := newTestCreatorSessions(t, env, nil)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	_, err = mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "fail please"))
	if !isCreatorError(err, "model_failed") {
		t.Fatalf("SendMessage = %v, want model_failed", err)
	}
	before := env.fixture.count()
	_, err = mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "fail please"))
	if !isCreatorError(err, "model_failed") {
		t.Fatalf("retry SendMessage = %v, want the recorded model_failed", err)
	}
	if env.fixture.count() != before {
		t.Fatalf("provider requests = %d, want %d (the retry made a model call)", env.fixture.count(), before)
	}
}

// A proposal persistence failure is retained by request identity:
// an identical retry replays the recorded storage_failed without
// a new model call.
func TestCreatorSessionsRequestOutcomeReplayPersistenceFailure(t *testing.T) {
	env := newCreatorTestEnv(t)
	cat := testCreatorCatalog(t)
	works, err := work.NewWorkService(failingSaveRepository{env.store}, cat)
	if err != nil {
		t.Fatalf("NewWorkService = %v, want nil", err)
	}
	svc, err := NewCreatorService(env.rt, works, failingSaveRepository{env.store}, cat)
	if err != nil {
		t.Fatalf("NewCreatorService = %v, want nil", err)
	}
	env2 := *env
	env2.works = works
	env2.svc = svc
	mgr := newTestCreatorSessions(t, &env2, nil)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	_, err = mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "creator propose"))
	if !isCreatorError(err, "storage_failed") {
		t.Fatalf("SendMessage = %v, want storage_failed", err)
	}
	before := env.fixture.count()
	_, err = mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "creator propose"))
	if !isCreatorError(err, "storage_failed") {
		t.Fatalf("retry SendMessage = %v, want the recorded storage_failed", err)
	}
	if env.fixture.count() != before {
		t.Fatalf("provider requests = %d, want %d (the retry made a model call)", env.fixture.count(), before)
	}
}

// The same request ID with a different payload conflicts instead
// of starting another Run.
func TestCreatorSessionsRequestOutcomeChangedPayload(t *testing.T) {
	env := newCreatorTestEnv(t)
	mgr := newTestCreatorSessions(t, env, nil)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "creator no proposal")); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	before := env.fixture.count()
	if _, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "creator propose")); !isCreatorError(err, "idempotency_conflict") {
		t.Fatalf("changed-payload SendMessage = %v, want idempotency_conflict", err)
	}
	if env.fixture.count() != before {
		t.Fatalf("provider requests = %d, want %d (the conflict made a model call)", env.fixture.count(), before)
	}
	// A changed base revision conflicts the same way.
	if _, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, "rev-other", "req-1", "creator no proposal")); !isCreatorError(err, "idempotency_conflict") {
		t.Fatalf("changed-base SendMessage = %v, want idempotency_conflict", err)
	}
	if env.fixture.count() != before {
		t.Fatalf("provider requests = %d, want %d (the conflict made a model call)", env.fixture.count(), before)
	}
}

// A pending answer finalized by a different request is recorded,
// not lost: a later retry of the original request replays the
// recorded answer without a new model call.
func TestCreatorSessionsPendingFinalizedByAnotherRequest(t *testing.T) {
	env := newCreatorTestEnv(t)
	gate := admission.NewGate(admission.Config{})
	mgr := newTestCreatorSessions(t, env, gate)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// A real completed creator Run in this session, started
	// directly with a staging the test owns. It only answered:
	// its outcome is not durable, so only the request-outcome
	// record can replay it.
	staging := newCreatorStaging(env.baseRev.Definition, testCreatorCatalog(t))
	registry, err := creatorRegistry(staging)
	if err != nil {
		t.Fatalf("creatorRegistry: %v", err)
	}
	model := env.rt.CreatorModel(creatorEnricher("creator no proposal", creatorContextBlock(env.workID, env.baseRev.ID, nil, env.baseRev.Definition)))
	handle, err := env.rt.StartRun(ctx, model, registry, domain.RunRequest{
		SessionID: id,
		Agent:     CreatorAgent(env.rt.Config().ModelRef, creatorInstructions(env.workID, env.baseRev.ID, nil), creatorToolNames),
		Input:     "creator no proposal",
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	if _, err := handle.Wait(ctx); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	release, ok := gate.TryAcquireRun()
	if !ok {
		t.Fatal("TryAcquireRun = false, want a slot")
	}
	if err := gate.ReserveRun(id); err != nil {
		t.Fatalf("ReserveRun: %v", err)
	}
	pending := &pendingCreatorOutcome{
		req: CreatorMessageRequest{
			SessionID: id, WorkID: env.workID, BaseRevisionID: env.baseRev.ID,
			RequestID: "req-pending", Input: "creator no proposal",
		},
		ref:     handle.Ref(),
		staging: staging,
		model:   model,
	}
	mgr.mu.Lock()
	sess := mgr.sessions[id]
	mgr.mu.Unlock()
	sess.gate.Lock()
	sess.pending = &retainedPending{pending: pending, requestID: "req-pending", release: release}
	sess.gate.Unlock()
	before := env.fixture.count()
	// A different request finalizes the pending answer and then
	// runs its own Run.
	other, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-other", "hello"))
	if err != nil {
		t.Fatalf("other SendMessage: %v", err)
	}
	if other.Kind != CreatorOutcomeAnswer {
		t.Fatalf("other outcome = %+v, want an answer", other)
	}
	if env.fixture.count() != before+1 {
		t.Fatalf("provider requests = %d, want %d (one Run for the other request)", env.fixture.count(), before+1)
	}
	if gate.RunsInFlight() != 0 {
		t.Fatalf("RunsInFlight = %d, want 0 after finalization", gate.RunsInFlight())
	}
	// The original request replays the recorded answer: the
	// pending outcome was not lost when another request
	// finalized it.
	replayed, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-pending", "creator no proposal"))
	if err != nil {
		t.Fatalf("retry SendMessage: %v", err)
	}
	if replayed.Kind != CreatorOutcomeAnswer || replayed.Reply == "" {
		t.Fatalf("replayed = %+v, want the recorded answer", replayed)
	}
	if replayed.Ref != handle.Ref() {
		t.Fatalf("replayed ref = %+v, want the original %+v", replayed.Ref, handle.Ref())
	}
	if env.fixture.count() != before+1 {
		t.Fatalf("provider requests = %d, want %d (the replay made a model call)", env.fixture.count(), before+1)
	}
}

// An identical replay still works at the attempt cap: the cap
// rejects new admissions, not recorded outcomes.
func TestCreatorSessionsRequestOutcomeReplayAtCapacity(t *testing.T) {
	env := newCreatorTestEnv(t)
	gate := admission.NewGate(admission.Config{})
	mgr := newTestCreatorSessions(t, env, gate)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	for i := 0; i < MaxCreatorAttemptsPerSession; i++ {
		reqID := fmt.Sprintf("req-cap-%d", i)
		if _, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, reqID, "hello")); err != nil {
			t.Fatalf("SendMessage %d: %v", i, err)
		}
	}
	before := env.fixture.count()
	replayed, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-cap-0", "hello"))
	if err != nil {
		t.Fatalf("replay at capacity: %v", err)
	}
	if replayed.Kind != CreatorOutcomeAnswer {
		t.Fatalf("replayed = %+v, want the recorded answer", replayed)
	}
	if env.fixture.count() != before {
		t.Fatalf("provider requests = %d, want %d (the replay made a model call)", env.fixture.count(), before)
	}
	if _, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-cap-32", "hello")); !isCreatorError(err, "capacity_exceeded") {
		t.Fatalf("33rd SendMessage = %v, want capacity_exceeded", err)
	}
	if env.fixture.count() != before {
		t.Fatalf("provider requests = %d, want %d (the rejection made a model call)", env.fixture.count(), before)
	}
}

// A pending outcome whose Run failed terminally is settled, not
// held forever: the same-request retry reports the failure, the
// shared Run slot is released, and the session closes. (Review
// #41 finding 2 reproduction: reconcilePendingLocked used to
// return on ANY error without clearing the pending.)
func TestCreatorSessionsPendingFailedReleasesSlot(t *testing.T) {
	env := newCreatorTestEnv(t)
	gate := admission.NewGate(admission.Config{})
	mgr := newTestCreatorSessions(t, env, gate)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// A real failed Run in this session, started directly with a
	// staging the test owns, then retained as the pending
	// outcome.
	staging := newCreatorStaging(env.baseRev.Definition, testCreatorCatalog(t))
	registry, err := creatorRegistry(staging)
	if err != nil {
		t.Fatalf("creatorRegistry: %v", err)
	}
	model := env.rt.CreatorModel(creatorEnricher("fail please", creatorContextBlock(env.workID, env.baseRev.ID, nil, env.baseRev.Definition)))
	handle, err := env.rt.StartRun(ctx, model, registry, domain.RunRequest{
		SessionID: id,
		Agent:     CreatorAgent(env.rt.Config().ModelRef, creatorInstructions(env.workID, env.baseRev.ID, nil), creatorToolNames),
		Input:     "fail please",
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	if _, err := handle.Wait(ctx); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	release, ok := gate.TryAcquireRun()
	if !ok {
		t.Fatal("TryAcquireRun = false, want a slot")
	}
	if err := gate.ReserveRun(id); err != nil {
		t.Fatalf("ReserveRun: %v", err)
	}
	pending := &pendingCreatorOutcome{
		req: CreatorMessageRequest{
			SessionID: id, WorkID: env.workID, BaseRevisionID: env.baseRev.ID,
			RequestID: "req-failed", Input: "fail please",
		},
		ref:     handle.Ref(),
		staging: staging,
		model:   model,
	}
	mgr.mu.Lock()
	sess := mgr.sessions[id]
	mgr.mu.Unlock()
	sess.gate.Lock()
	sess.pending = &retainedPending{pending: pending, requestID: "req-failed", release: release}
	sess.gate.Unlock()
	before := env.fixture.count()
	if _, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-failed", "fail please")); !isCreatorError(err, "model_failed") {
		t.Fatalf("retry SendMessage = %v, want model_failed", err)
	}
	if gate.RunsInFlight() != 0 {
		t.Fatalf("RunsInFlight = %d, want 0 after the terminal failure settles", gate.RunsInFlight())
	}
	if err := mgr.Close(ctx, id); err != nil {
		t.Fatalf("Close after terminal failure = %v, want nil", err)
	}
	// The failure is recorded: a later retry replays it without
	// a new model call (the session is closed, so the retry
	// reports session_not_found through the durable replay path
	// only for proposals; here the record is gone with the
	// session — assert no new call was made for the retry above).
	if env.fixture.count() != before {
		t.Fatalf("provider requests = %d, want %d (the retry made a model call)", env.fixture.count(), before)
	}
}

// A pending outcome whose Run was cancelled is settled the same
// way as a failed one: the slot releases and the session closes.
func TestCreatorSessionsPendingCancelledReleasesSlot(t *testing.T) {
	env := newCreatorTestEnv(t)
	gate := admission.NewGate(admission.Config{})
	mgr := newTestCreatorSessions(t, env, gate)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	staging := newCreatorStaging(env.baseRev.Definition, testCreatorCatalog(t))
	registry, err := creatorRegistry(staging)
	if err != nil {
		t.Fatalf("creatorRegistry: %v", err)
	}
	model := env.rt.CreatorModel(creatorEnricher("creator block", creatorContextBlock(env.workID, env.baseRev.ID, nil, env.baseRev.Definition)))
	handle, err := env.rt.StartRun(ctx, model, registry, domain.RunRequest{
		SessionID: id,
		Agent:     CreatorAgent(env.rt.Config().ModelRef, creatorInstructions(env.workID, env.baseRev.ID, nil), creatorToolNames),
		Input:     "creator block",
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for env.fixture.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if env.fixture.count() == 0 {
		t.Fatal("provider request did not arrive")
	}
	handle.Cancel()
	// Wait returns the terminal record with a nil error for a
	// cancelled Run: the record itself carries the status.
	rec, err := handle.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if rec.Status != domain.RunStatusCancelled {
		t.Fatalf("Run status = %v, want cancelled", rec.Status)
	}
	release, ok := gate.TryAcquireRun()
	if !ok {
		t.Fatal("TryAcquireRun = false, want a slot")
	}
	if err := gate.ReserveRun(id); err != nil {
		t.Fatalf("ReserveRun: %v", err)
	}
	pending := &pendingCreatorOutcome{
		req: CreatorMessageRequest{
			SessionID: id, WorkID: env.workID, BaseRevisionID: env.baseRev.ID,
			RequestID: "req-cancelled", Input: "creator block",
		},
		ref:     handle.Ref(),
		staging: staging,
		model:   model,
	}
	mgr.mu.Lock()
	sess := mgr.sessions[id]
	mgr.mu.Unlock()
	sess.gate.Lock()
	sess.pending = &retainedPending{pending: pending, requestID: "req-cancelled", release: release}
	sess.gate.Unlock()
	if _, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-cancelled", "creator block")); !isCreatorError(err, "model_failed") {
		t.Fatalf("retry SendMessage = %v, want model_failed", err)
	}
	if gate.RunsInFlight() != 0 {
		t.Fatalf("RunsInFlight = %d, want 0 after the cancelled Run settles", gate.RunsInFlight())
	}
	if err := mgr.Close(ctx, id); err != nil {
		t.Fatalf("Close after cancellation = %v, want nil", err)
	}
}

// A pending outcome whose proposal cannot be persisted is a
// terminal failure, not an uncertain one: the slot releases and
// the failure is recorded by request identity.
func TestCreatorSessionsPendingSaveErrorReleasesSlot(t *testing.T) {
	env := newCreatorTestEnv(t)
	cat := testCreatorCatalog(t)
	works, err := work.NewWorkService(failingSaveRepository{env.store}, cat)
	if err != nil {
		t.Fatalf("NewWorkService = %v, want nil", err)
	}
	svc, err := NewCreatorService(env.rt, works, failingSaveRepository{env.store}, cat)
	if err != nil {
		t.Fatalf("NewCreatorService = %v, want nil", err)
	}
	env2 := *env
	env2.works = works
	env2.svc = svc
	gate := admission.NewGate(admission.Config{})
	mgr := newTestCreatorSessions(t, &env2, gate)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	staging := newCreatorStaging(env.baseRev.Definition, cat)
	registry, err := creatorRegistry(staging)
	if err != nil {
		t.Fatalf("creatorRegistry: %v", err)
	}
	model := env.rt.CreatorModel(creatorEnricher("creator propose", creatorContextBlock(env.workID, env.baseRev.ID, nil, env.baseRev.Definition)))
	handle, err := env.rt.StartRun(ctx, model, registry, domain.RunRequest{
		SessionID: id,
		Agent:     CreatorAgent(env.rt.Config().ModelRef, creatorInstructions(env.workID, env.baseRev.ID, nil), creatorToolNames),
		Input:     "creator propose",
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	if _, err := handle.Wait(ctx); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	release, ok := gate.TryAcquireRun()
	if !ok {
		t.Fatal("TryAcquireRun = false, want a slot")
	}
	if err := gate.ReserveRun(id); err != nil {
		t.Fatalf("ReserveRun: %v", err)
	}
	pending := &pendingCreatorOutcome{
		req: CreatorMessageRequest{
			SessionID: id, WorkID: env.workID, BaseRevisionID: env.baseRev.ID,
			RequestID: "req-save", Input: "creator propose",
		},
		ref:     handle.Ref(),
		staging: staging,
		model:   model,
	}
	mgr.mu.Lock()
	sess := mgr.sessions[id]
	mgr.mu.Unlock()
	sess.gate.Lock()
	sess.pending = &retainedPending{pending: pending, requestID: "req-save", release: release}
	sess.gate.Unlock()
	before := env.fixture.count()
	if _, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-save", "creator propose")); !isCreatorError(err, "storage_failed") {
		t.Fatalf("retry SendMessage = %v, want storage_failed", err)
	}
	if gate.RunsInFlight() != 0 {
		t.Fatalf("RunsInFlight = %d, want 0 after the save failure settles", gate.RunsInFlight())
	}
	if err := mgr.Close(ctx, id); err != nil {
		t.Fatalf("Close after save failure = %v, want nil", err)
	}
	if env.fixture.count() != before {
		t.Fatalf("provider requests = %d, want %d (the retry made a model call)", env.fixture.count(), before)
	}
}

// Competing messages, reads and closes during a Run in flight
// report session_busy immediately instead of waiting for the Run
// to finish and then executing.
func TestCreatorSessionsConcurrentOperationsReportBusy(t *testing.T) {
	env := newCreatorTestEnv(t)
	gate := admission.NewGate(admission.Config{})
	mgr := newTestCreatorSessions(t, env, gate)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	blockCtx, blockCancel := context.WithCancel(ctx)
	defer blockCancel()
	done := make(chan error, 1)
	go func() {
		_, err := mgr.SendMessage(blockCtx, id, creatorInput(env.workID, env.baseRev.ID, "req-block", "creator block"))
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for env.fixture.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if env.fixture.count() == 0 {
		t.Fatal("provider request did not arrive")
	}
	stillBlocked := func() {
		select {
		case err := <-done:
			t.Fatalf("blocked SendMessage finished early with %v", err)
		default:
		}
	}
	if _, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-other", "hello")); !isCreatorError(err, "session_busy") {
		t.Fatalf("concurrent SendMessage = %v, want session_busy", err)
	}
	stillBlocked()
	if _, err := mgr.Get(id); !isCreatorError(err, "session_busy") {
		t.Fatalf("concurrent Get = %v, want session_busy", err)
	}
	stillBlocked()
	if err := mgr.Close(ctx, id); !isCreatorError(err, "session_busy") {
		t.Fatalf("concurrent Close = %v, want session_busy", err)
	}
	stillBlocked()
	if _, err := mgr.Create(ctx, env.workID, "req-create"); !isCreatorError(err, "session_busy") {
		t.Fatalf("concurrent creation replay = %v, want session_busy", err)
	}
	stillBlocked()
	// Release the blocked Run: cancelling the wait cancels the
	// Run, and the blocked message reconciles to a confirmed
	// model failure. No extra provider call was made.
	blockCancel()
	select {
	case err := <-done:
		if !isCreatorError(err, "model_failed") {
			t.Fatalf("blocked SendMessage = %v, want model_failed", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("blocked SendMessage did not complete after cancel")
	}
	if env.fixture.count() != 1 {
		t.Fatalf("provider requests = %d, want 1 (the competing calls made a model call)", env.fixture.count())
	}
	if gate.RunsInFlight() != 0 {
		t.Fatalf("RunsInFlight = %d, want 0 after the blocked Run settles", gate.RunsInFlight())
	}
}

// A cleanup failure fences admission and reports cleanup_failed;
// only a close retry is admitted, and it succeeds once the
// cleanup can run again.
func TestCreatorSessionsCleanupFailureFencesThenRetrySucceeds(t *testing.T) {
	env := newCreatorTestEnv(t)
	gate := admission.NewGate(admission.Config{})
	mgr := newTestCreatorSessions(t, env, gate)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if gate.SessionCount() != 1 {
		t.Fatalf("SessionCount = %d, want 1", gate.SessionCount())
	}
	// A cancelled context makes the Axiom session deletion fail:
	// the close reports cleanup_failed and fences admission.
	closedCtx, closedCancel := context.WithCancel(ctx)
	closedCancel()
	if err := mgr.Close(closedCtx, id); !isCreatorError(err, "cleanup_failed") {
		t.Fatalf("Close with a failing cleanup = %v, want cleanup_failed", err)
	}
	if _, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "hello")); !isCreatorError(err, "session_closed") {
		t.Fatalf("SendMessage on a fenced session = %v, want session_closed", err)
	}
	if _, err := mgr.Get(id); !isCreatorError(err, "session_closed") {
		t.Fatalf("Get on a fenced session = %v, want session_closed", err)
	}
	if _, err := mgr.Create(ctx, env.workID, "req-create"); !isCreatorError(err, "session_closed") {
		t.Fatalf("creation replay on a fenced session = %v, want session_closed", err)
	}
	if gate.SessionCount() != 1 {
		t.Fatalf("SessionCount = %d, want 1 (the fence keeps the shared slot)", gate.SessionCount())
	}
	// Expiry retries the cleanup too, and fails the same way
	// while the cleanup cannot run.
	if failed := mgr.ExpireIdle(closedCtx); len(failed) != 1 || failed[0] != id {
		t.Fatalf("ExpireIdle on a fenced session = %v, want [%s]", failed, id)
	}
	// The close retry is the admitted operation: it succeeds
	// once the cleanup can run, and releases the shared slot.
	if err := mgr.Close(ctx, id); err != nil {
		t.Fatalf("close retry = %v, want nil", err)
	}
	if _, err := mgr.Get(id); !isCreatorError(err, "session_not_found") {
		t.Fatalf("Get after close = %v, want session_not_found", err)
	}
	if gate.SessionCount() != 0 {
		t.Fatalf("SessionCount = %d, want 0 after the close retry", gate.SessionCount())
	}
}

// failingLookupRepository fails the durable proposal lookup on
// demand while every other repository call passes through to the
// real store, so a transient read failure can be injected after a
// proposal was saved.
type failingLookupRepository struct {
	work.Repository
	fail bool
}

func (f *failingLookupRepository) ProposalByRequest(ctx context.Context, sourceSessionID, requestID, requestHash string) (*work.Proposal, error) {
	if f.fail {
		return nil, work.NewRepositoryError(work.CodeStorageFailed, "storage failed")
	}
	return f.Repository.ProposalByRequest(ctx, sourceSessionID, requestID, requestHash)
}

// A recorded proposal outcome refreshes its status from the durable
// store. After apply, the cached "pending" is stale: a transient
// lookup failure must report the storage failure, never the stale
// cached status as authoritative.
func TestCreatorSessionsReplayStaleProposalStatusOnLookupFailure(t *testing.T) {
	env := newCreatorTestEnv(t)
	lookup := &failingLookupRepository{Repository: env.store}
	svc, err := NewCreatorService(env.rt, env.works, lookup, testCreatorCatalog(t))
	if err != nil {
		t.Fatalf("NewCreatorService: %v", err)
	}
	env2 := *env
	env2.svc = svc
	mgr := newTestCreatorSessions(t, &env2, nil)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	out, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "creator propose"))
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if out.Kind != CreatorOutcomeProposalSaved || out.Proposal == nil {
		t.Fatalf("outcome = %+v, want proposal_saved", out)
	}
	if out.Proposal.Status != work.ProposalPending {
		t.Fatalf("proposal status = %q, want pending", out.Proposal.Status)
	}
	// Apply the proposal: the durable status is now applied, so
	// the recorded "pending" is stale.
	applied, _, err := env.works.ApplyProposal(ctx, out.Proposal.ID)
	if err != nil {
		t.Fatalf("ApplyProposal: %v", err)
	}
	if applied.Status != work.ProposalApplied {
		t.Fatalf("applied status = %q, want applied", applied.Status)
	}
	// A transient lookup failure must surface, not the stale
	// cached pending status.
	lookup.fail = true
	before := env.fixture.count()
	_, err = mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "creator propose"))
	if !isCreatorError(err, "storage_failed") {
		t.Fatalf("retry SendMessage = %v, want storage_failed", err)
	}
	if env.fixture.count() != before {
		t.Fatalf("provider requests = %d, want %d (the retry made a model call)", env.fixture.count(), before)
	}
}

// A pending same-ID request with a changed payload must conflict
// even while the Run is unresolved, before any reconciliation: the
// conflict is about the admitted request identity, not the Run's
// eventual outcome.
func TestCreatorSessionsPendingChangedPayloadConflicts(t *testing.T) {
	env := newCreatorTestEnv(t)
	gate := admission.NewGate(admission.Config{})
	mgr := newTestCreatorSessions(t, env, gate)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// Start a real creator Run that blocks at the provider, and
	// retain its pending outcome without waiting for it.
	staging := newCreatorStaging(env.baseRev.Definition, testCreatorCatalog(t))
	registry, err := creatorRegistry(staging)
	if err != nil {
		t.Fatalf("creatorRegistry: %v", err)
	}
	model := env.rt.CreatorModel(creatorEnricher("creator block", creatorContextBlock(env.workID, env.baseRev.ID, nil, env.baseRev.Definition)))
	handle, err := env.rt.StartRun(context.Background(), model, registry, domain.RunRequest{
		SessionID: id,
		Agent:     CreatorAgent(env.rt.Config().ModelRef, creatorInstructions(env.workID, env.baseRev.ID, nil), creatorToolNames),
		Input:     "creator block",
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	defer handle.Cancel()
	deadline := time.Now().Add(5 * time.Second)
	for env.fixture.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if env.fixture.count() == 0 {
		t.Fatal("provider request never started")
	}
	release, ok := gate.TryAcquireRun()
	if !ok {
		t.Fatal("TryAcquireRun = false, want a slot")
	}
	if err := gate.ReserveRun(id); err != nil {
		t.Fatalf("ReserveRun: %v", err)
	}
	pending := &pendingCreatorOutcome{
		req: CreatorMessageRequest{
			SessionID: id, WorkID: env.workID, BaseRevisionID: env.baseRev.ID,
			RequestID: "req-pending", Input: "creator block",
		},
		ref: handle.Ref(), staging: staging, model: model,
	}
	mgr.mu.Lock()
	sess := mgr.sessions[id]
	mgr.mu.Unlock()
	sess.gate.Lock()
	sess.pending = &retainedPending{pending: pending, requestID: "req-pending", release: release}
	sess.gate.Unlock()
	// Same request ID, changed payload, Run still unresolved.
	before := env.fixture.count()
	_, err = mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-pending", "creator propose"))
	if !isCreatorError(err, "idempotency_conflict") {
		t.Fatalf("changed-payload SendMessage = %v, want idempotency_conflict", err)
	}
	if env.fixture.count() != before {
		t.Fatalf("provider requests = %d, want %d (the conflict made a model call)", env.fixture.count(), before)
	}
	// The pending Run is untouched by the conflict: still
	// retained, still unresolved, its slot still held.
	mgr.mu.Lock()
	sess = mgr.sessions[id]
	mgr.mu.Unlock()
	sess.gate.Lock()
	stillPending := sess.pending != nil
	sess.gate.Unlock()
	if !stillPending {
		t.Fatal("the pending outcome was cleared by the conflict")
	}
	if gate.RunsInFlight() != 1 {
		t.Fatalf("RunsInFlight = %d, want 1 (the unresolved Run still holds its slot)", gate.RunsInFlight())
	}
}

// Retained request outcomes are host bytes the admission gate
// counts: each admitted outcome's record is folded into its Run's
// settle measurement, so the per-Run reservation must cover the
// Run plus its record and any excess is charged. The record is
// counted inside the reservation, not on top of it: 32
// reservations exactly fill the 128 MiB session quota, so any
// per-attempt byte on top of the reservations would reject the
// 32nd small attempt. Retained therefore grows by exactly one
// reservation per admitted attempt — small or near-cap — and is
// released wholesale when the session closes.
func TestCreatorSessionsHostRetainedCountsOutcomes(t *testing.T) {
	env := newCreatorTestEnv(t)
	gate := admission.NewGate(admission.Config{})
	mgr := newTestCreatorSessions(t, env, gate)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got := gate.Retained(id); got != 0 {
		t.Fatalf("Retained before any Run = %d, want 0", got)
	}
	if _, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "creator no proposal")); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if got := gate.Retained(id); got != admission.DefaultReservationBytes {
		t.Fatalf("Retained after one outcome = %d, want exactly the %d reservation: the record is counted inside the reservation, not on top of it",
			got, admission.DefaultReservationBytes)
	}
	if _, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-2", "creator no proposal")); err != nil {
		t.Fatalf("SendMessage 2: %v", err)
	}
	if got := gate.Retained(id); got != 2*admission.DefaultReservationBytes {
		t.Fatalf("Retained after two outcomes = %d, want %d", got, 2*admission.DefaultReservationBytes)
	}
	// A near-cap answer (~900 KiB reply) still fits inside its
	// reservation: the Run retains ~1.58 MiB and its record
	// ~0.9 MiB, under 4 MiB combined, so no excess is charged.
	if _, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-3", "creator large reply")); err != nil {
		t.Fatalf("SendMessage 3: %v", err)
	}
	if got := gate.Retained(id); got != 3*admission.DefaultReservationBytes {
		t.Fatalf("Retained after a near-cap outcome = %d, want %d (Run plus record inside the reservation)",
			got, 3*admission.DefaultReservationBytes)
	}
	if err := mgr.Close(ctx, id); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := gate.Retained(id); got != 0 {
		t.Fatalf("Retained after Close = %d, want 0", got)
	}
	if got := gate.GlobalRetained(); got != 0 {
		t.Fatalf("GlobalRetained after Close = %d, want 0", got)
	}
}

// A retained creator outcome is minimal and bounded: an Answer
// record holds its bounded reply, a ProposalSaved record holds
// only the durable proposal identity (never the candidate,
// operations or diff, and no acknowledgement), and a failure
// record holds only the typed error. The measured bytes grow with
// the reply and stay small for a proposal outcome even when the
// proposal itself is large.
func TestCreatorRequestOutcomeRecordBytes(t *testing.T) {
	ref := domain.RunRef{SessionID: "creator-s", RunID: "run-r"}
	small := newCreatorRequestOutcome("fp-small",
		&CreatorOutcome{Ref: ref, RunStatus: domain.RunStatusCompleted, Kind: CreatorOutcomeAnswer, Reply: "Hi there."}, nil)
	if got := small.recordBytes(); got <= 0 || got > 1024 {
		t.Fatalf("small answer record = %d bytes, want between 1 and 1024", got)
	}
	if small.proposalID != "" {
		t.Fatalf("small answer proposalID = %q, want empty", small.proposalID)
	}
	large := newCreatorRequestOutcome("fp-large",
		&CreatorOutcome{Ref: ref, RunStatus: domain.RunStatusCompleted, Kind: CreatorOutcomeAnswer, Reply: strings.Repeat("x", 900*1024)}, nil)
	if got := large.recordBytes(); got <= 900*1024 || got > 1024*1024+4096 {
		t.Fatalf("near-cap answer record = %d bytes, want between 900 KiB and 1 MiB + 4 KiB", got)
	}
	prop := &work.Proposal{
		ID: "prop-1", Candidate: &work.WorkDefinition{Title: strings.Repeat("t", 256*1024)},
		Operations: []work.Operation{{Op: "set_title", Title: strings.Repeat("v", 256*1024)}},
	}
	saved := newCreatorRequestOutcome("fp-saved",
		&CreatorOutcome{Ref: ref, RunStatus: domain.RunStatusCompleted, Kind: CreatorOutcomeProposalSaved, Reply: strings.Repeat("a", 900*1024), Proposal: prop}, nil)
	if saved.proposalID != "prop-1" {
		t.Fatalf("saved proposalID = %q, want prop-1", saved.proposalID)
	}
	if saved.reply != "" {
		t.Fatalf("saved reply = %d bytes, want empty (the acknowledgement is not retained)", len(saved.reply))
	}
	if got := saved.recordBytes(); got > 1024 {
		t.Fatalf("saved proposal record = %d bytes, want at most 1024 (no candidate, operations, diff or acknowledgement)", got)
	}
	failed := newCreatorRequestOutcome("fp-failed", nil,
		creatorError("model_failed", "creator run failed", ref, domain.RunStatusFailed))
	if failed.ref != ref || failed.runStatus != domain.RunStatusFailed {
		t.Fatalf("failed record ref = %+v status = %q, want %+v failed", failed.ref, failed.runStatus, ref)
	}
	if got := failed.recordBytes(); got <= 0 || got > 1024 {
		t.Fatalf("failure record = %d bytes, want between 1 and 1024", got)
	}
}

// A no-valid-candidate record keeps only ref/status/diagnostic:
// the wire carries a 422 error envelope with the diagnostic, so
// the model's reply text is not retained, however large.
func TestCreatorRequestOutcomeNoValidCandidateDropsReply(t *testing.T) {
	ref := domain.RunRef{SessionID: "creator-s", RunID: "run-r"}
	rec := newCreatorRequestOutcome("fp-nvc",
		&CreatorOutcome{Ref: ref, RunStatus: domain.RunStatusCompleted, Kind: CreatorOutcomeNoValidCandidate, Reply: strings.Repeat("x", 900*1024), Diagnostic: "the final proposal attempt did not match the staged candidate"}, nil)
	if rec.reply != "" {
		t.Fatalf("no-valid-candidate record reply = %d bytes, want empty", len(rec.reply))
	}
	if rec.diagnostic == "" {
		t.Fatal("no-valid-candidate record diagnostic is empty, want the safe reason retained")
	}
	if rec.kind != CreatorOutcomeNoValidCandidate {
		t.Fatalf("record kind = %q, want no_valid_candidate", rec.kind)
	}
	if got := rec.recordBytes(); got > 1024 {
		t.Fatalf("no-valid-candidate record = %d bytes, want at most 1024 (no reply text)", got)
	}
}

// Get rechecks the closed flag after acquiring the session gate:
// a close that won the race after Get's map lookup must report
// session_not_found, not the state of a closed session.
func TestCreatorSessionsGetRechecksClosed(t *testing.T) {
	env := newCreatorTestEnv(t)
	mgr := newTestCreatorSessions(t, env, nil)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// Simulate the race: the session is closed while still in
	// the registry (a close that ran between Get's lookup and its
	// gate acquisition).
	mgr.mu.Lock()
	mgr.sessions[id].closed = true
	mgr.mu.Unlock()
	if _, err := mgr.Get(id); !isCreatorError(err, "session_not_found") {
		t.Fatalf("Get closed session = %v, want session_not_found", err)
	}
}

// A SendMessage that captured a session just before a successful
// close must still attempt the durable replay before reporting
// not-found: a saved proposal replays even though the session is
// gone.
func TestCreatorSessionsSendMessageAfterCloseReplaysDurable(t *testing.T) {
	env := newCreatorTestEnv(t)
	mgr := newTestCreatorSessions(t, env, nil)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	id, err := mgr.Create(ctx, env.workID, "req-create")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	out, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "creator propose"))
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if out.Kind != CreatorOutcomeProposalSaved || out.Proposal == nil {
		t.Fatalf("outcome = %+v, want proposal_saved", out)
	}
	// Simulate the race: the session closed after SendMessage's
	// map lookup, while still in the registry.
	mgr.mu.Lock()
	mgr.sessions[id].closed = true
	mgr.mu.Unlock()
	before := env.fixture.count()
	replayed, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-1", "creator propose"))
	if err != nil {
		t.Fatalf("SendMessage after close = %v, want the durable proposal replay", err)
	}
	if replayed.Kind != CreatorOutcomeProposalSaved || replayed.Proposal == nil || replayed.Proposal.ID != out.Proposal.ID {
		t.Fatalf("replayed = %+v, want the saved proposal %s", replayed, out.Proposal.ID)
	}
	if env.fixture.count() != before {
		t.Fatalf("provider requests = %d, want %d (the replay made a model call)", env.fixture.count(), before)
	}
	// An unsaved request on the closed session is still not
	// found, not replayed.
	if _, err := mgr.SendMessage(ctx, id, creatorInput(env.workID, env.baseRev.ID, "req-2", "creator propose")); !isCreatorError(err, "session_not_found") {
		t.Fatalf("unsaved SendMessage after close = %v, want session_not_found", err)
	}
}
