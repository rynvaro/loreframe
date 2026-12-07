package agent

import (
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/axiom/store"
)

type creatorActivityFaultStore struct {
	store.Store
	failTerminal atomic.Bool
}

func (s *creatorActivityFaultStore) LoadRun(ctx context.Context, ref domain.RunRef) (domain.RunSnapshot, error) {
	snap, err := s.Store.LoadRun(ctx, ref)
	if err == nil && (snap.Status == domain.RunStatusCompleted || snap.Status == domain.RunStatusFailed) &&
		s.failTerminal.CompareAndSwap(true, false) {
		return domain.RunSnapshot{}, errors.New("terminal snapshot temporarily unavailable")
	}
	return snap, err
}

func TestCreatorActivityExactRetryConfirmsExistingOutcome(t *testing.T) {
	for _, tc := range []struct {
		input, finalKind, errorCode string
	}{
		{"creator propose", "proposal.saved", ""},
		{"fail please", "turn.failed", "model_failed"},
	} {
		t.Run(tc.finalKind, func(t *testing.T) {
			env := newCreatorTestEnv(t)
			fault := &creatorActivityFaultStore{Store: env.rt.store}
			env.rt.store = fault
			fault.failTerminal.Store(true)
			mgr := newTestCreatorSessions(t, env, nil)
			ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
			defer cancel()
			id, err := mgr.Create(ctx, env.workID, "activity-retry-creation")
			if err != nil {
				t.Fatal(err)
			}
			const req = "activity-exact-retry"
			in := creatorInput(env.workID, env.baseRev.ID, req, tc.input)
			if out, err := mgr.SendMessage(ctx, id, in); out != nil || !isCreatorError(err, "outcome_unavailable") {
				t.Fatalf("first send: %+v, %v", out, err)
			}
			rows, changed, done, err := mgr.ReadActivity(id, req, 0)
			if err != nil || done || len(rows) == 0 || rows[len(rows)-1].Kind != "turn.unavailable" {
				t.Fatalf("unconfirmed timeline: %+v done=%v err=%v", rows, done, err)
			}
			calls := env.fixture.count()
			out, err := mgr.SendMessage(ctx, id, in)
			if tc.errorCode == "" {
				if err != nil || out == nil || out.Kind != CreatorOutcomeProposalSaved || out.Proposal == nil {
					t.Fatalf("reconciled proposal: %+v %v", out, err)
				}
			} else if !isCreatorError(err, tc.errorCode) {
				t.Fatalf("reconciled failure: %v, want %s", err, tc.errorCode)
			}
			select {
			case <-changed:
			default:
				t.Fatal("observer did not see the confirmed outcome")
			}
			tail, _, done, err := mgr.ReadActivity(id, req, len(rows))
			want := []CreatorActivityEvent{{Sequence: len(rows) + 1, Kind: tc.finalKind}}
			if err != nil || !done || !reflect.DeepEqual(tail, want) {
				t.Fatalf("cursor replay: %+v done=%v err=%v, want %+v", tail, done, err, want)
			}
			replayed, _, done, err := mgr.ReadActivity(id, req, 0)
			if err != nil || !done || !reflect.DeepEqual(replayed, append(rows, want...)) {
				t.Fatalf("historical events changed on reconciliation: %+v", replayed)
			}
			if env.fixture.count() != calls {
				t.Fatal("reconciling or watching called the provider again")
			}
		})
	}
}

func TestCreatorActivitySupersededCursorDoesNotWaitOrReadReplacement(t *testing.T) {
	sess := &creatorSession{}
	mgr := &CreatorSessions{sessions: map[string]*creatorSession{"session": sess}}
	sess.activity.start("first")
	sess.activity.finish("first", nil, true, nil)
	rows, changed, done, err := mgr.ReadActivity("session", "first", 0)
	if len(rows) != 2 || done || err != nil {
		t.Fatalf("first activity: %+v done=%v err=%v", rows, done, err)
	}
	sess.activity.start("second")
	select {
	case <-changed:
	default:
		t.Fatal("replacement did not wake an active reader")
	}
	sess.activity.finish("first", nil, false, nil) // A late confirmation cannot modify the replacement.
	if newRows, _, done, err := mgr.ReadActivity("session", "first", len(rows)); len(newRows) != 0 || !done || err != nil {
		t.Fatalf("superseded read: %+v done=%v err=%v", newRows, done, err)
	}
	if newRows, _, done, err := mgr.ReadActivity("session", "second", 0); len(newRows) != 1 || done || err != nil {
		t.Fatalf("replacement: %+v done=%v err=%v", newRows, done, err)
	}
	if newRows, _, done, err := mgr.ReadActivity("session", "not-yet-admitted", 0); len(newRows) != 0 || done || err != nil {
		t.Fatalf("pre-POST observer should still wait without reading other turns: %+v done=%v err=%v", newRows, done, err)
	}
}
