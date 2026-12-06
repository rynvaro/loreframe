package storage

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/rynvaro/loreframe/internal/storydraft"
)

func openGenerationDraft(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}
func seedGenerationDraft(t *testing.T, s *Store, id string) (storydraft.Draft, storydraft.Intent) {
	t.Helper()
	ctx := context.Background()
	d, err := s.CreateDraft(ctx, "create-"+id)
	if err != nil {
		t.Fatal(err)
	}
	d, err = s.SaveDraft(ctx, d.ID, "save-manual", 1, storydraft.Content{Brief: "海边", Title: "Manual", InitialWorldbook: []storydraft.InitialEntry{{Content: "  Partial manual entry.  "}}})
	if err != nil {
		t.Fatal(err)
	}
	return d, storydraft.Intent{Brief: d.Content.Brief, ExpectedVersion: d.Version}
}
func generatedFields() storydraft.Content {
	return storydraft.Content{Title: "海边故事", CharacterName: "Ava", CharacterPersona: "A guide", Opening: "Welcome"}
}
func checkGenerationCode(t *testing.T, err error, code string) {
	t.Helper()
	var e *storydraft.Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("want %s: %v", code, err)
	}
}
func TestStoryDraftGenerationDurableReplayAndPartialManualPreservation(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "durable.db")
	s := openGenerationDraft(t, path)
	d, intent := seedGenerationDraft(t, s, "manual")
	g, start, err := s.BeginGeneration(ctx, d.ID, "first", intent, false)
	if err != nil || !start || g.Status != storydraft.Pending {
		t.Fatalf("begin: %+v %v", g, err)
	}
	replay, start, err := s.BeginGeneration(ctx, d.ID, "first", intent, false)
	if err != nil || start || replay.Attempt != g.Attempt {
		t.Fatalf("duplicate: %+v %v", replay, err)
	}
	_, _, err = s.BeginGeneration(ctx, d.ID, "different", intent, false)
	checkGenerationCode(t, err, storydraft.CodeGenerationBusy)
	_, err = s.DiscardDraft(ctx, d.ID, "stale", 1)
	checkGenerationCode(t, err, storydraft.CodeVersionConflict)
	ref := storydraft.RunRef{SessionID: "isolated-init", RunID: "run-id"}
	if ok, err := s.RecordGenerationRun(ctx, g, ref); err != nil || !ok {
		t.Fatalf("run ref: %v %v", ok, err)
	}
	candidate := generatedFields()
	s.fault = func() error { return errors.New("before receipt commit") }
	if _, err := s.FinishGeneration(ctx, g, &candidate, ""); err == nil {
		t.Fatal("injected publication committed")
	}
	s.fault = nil
	old, err := s.ReadDraft(ctx, d.ID)
	if err != nil || !reflect.DeepEqual(old, d) {
		t.Fatalf("rollback changed content: %+v %v", old, err)
	}
	done, err := s.FinishGeneration(ctx, g, &candidate, "")
	if err != nil || done.Status != storydraft.Succeeded || done.PublishedVersion != 3 || done.RunRef == nil || *done.RunRef != ref {
		t.Fatalf("publication: %+v %v", done, err)
	}
	current, err := s.ReadDraft(ctx, d.ID)
	if err != nil || current.Content.Title != candidate.Title || !reflect.DeepEqual(current.Content.InitialWorldbook, d.Content.InitialWorldbook) {
		t.Fatalf("manual partial row lost: %+v %v", current, err)
	}
	if _, err := s.ConfirmDraft(ctx, d.ID, "blocked", 3); err == nil {
		t.Fatal("incomplete row confirmed")
	}
	assertDraftCounts(t, s, 0)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openGenerationDraft(t, path)
	recovered, err := s.FindGeneration(ctx, d.ID, "first", intent)
	if err != nil || !reflect.DeepEqual(recovered, done) {
		t.Fatalf("restart: %+v %v", recovered, err)
	}
	changed := intent
	changed.IncludeInitialWorldbook = true
	if _, err = s.FindGeneration(ctx, d.ID, "first", changed); repositoryCode(err) != "idempotency_conflict" {
		t.Fatalf("changed opt-in: %v", err)
	}
	cancelled, err := s.CancelGeneration(ctx, d.ID, "first")
	if err != nil || !reflect.DeepEqual(cancelled, done) {
		t.Fatalf("committed generation was rolled back: %+v %v", cancelled, err)
	}
}
func TestStoryDraftGenerationResumeStaleAndCancelFences(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "resume.db")
	s := openGenerationDraft(t, path)
	d, intent := seedGenerationDraft(t, s, "resume")
	original, start, err := s.BeginGeneration(ctx, d.ID, "r", intent, false)
	if err != nil || !start {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openGenerationDraft(t, path)
	resumed, start, err := s.BeginGeneration(ctx, d.ID, "r", intent, true)
	if err != nil || !start || resumed.Attempt == original.Attempt {
		t.Fatalf("resume: %+v %v", resumed, err)
	}
	suggestion := generatedFields()
	if observed, err := s.FinishGeneration(ctx, original, &suggestion, ""); err != nil || observed.Status != storydraft.Pending {
		t.Fatalf("stale attempt escaped: %+v %v", observed, err)
	}
	newer := d.Content.Clone()
	newer.Title = "newer manual"
	manual, err := s.SaveDraft(ctx, d.ID, "newer", d.Version, newer)
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := s.FinishGeneration(ctx, resumed, &suggestion, "")
	if err != nil || outcome.Status != storydraft.Stale || outcome.Suggestion == nil || outcome.Suggestion.Title != suggestion.Title {
		t.Fatalf("stale result: %+v %v", outcome, err)
	}
	current, err := s.ReadDraft(ctx, d.ID)
	if err != nil || !reflect.DeepEqual(current, manual) {
		t.Fatalf("stale generation generated a write: %+v %v", current, err)
	}

	newIntent := intent
	newIntent.ExpectedVersion = current.Version
	newIntent.IncludeInitialWorldbook = true
	active, start, err := s.BeginGeneration(ctx, d.ID, "opt-in", newIntent, false)
	if err != nil || !start {
		t.Fatalf("begin opt-in: %+v %v", active, err)
	}
	suggestion.InitialWorldbook = []storydraft.InitialEntry{{Keywords: []string{"灯塔"}, Content: "Low tide reveals a door."}}
	if _, err = s.CancelGeneration(ctx, d.ID, "opt-in"); err != nil {
		t.Fatal(err)
	}
	outcome, err = s.FinishGeneration(ctx, active, &suggestion, "")
	if err != nil || outcome.Status != storydraft.Cancelled {
		t.Fatalf("cancel fence: %+v %v", outcome, err)
	}
	current, err = s.ReadDraft(ctx, d.ID)
	if err != nil || !reflect.DeepEqual(current, manual) {
		t.Fatalf("cancelled generation wrote: %+v %v", current, err)
	}
	pending, start, err := s.BeginGeneration(ctx, d.ID, "replace", newIntent, false)
	if err != nil || !start {
		t.Fatal(err)
	}
	done, err := s.FinishGeneration(ctx, pending, &suggestion, "")
	if err != nil || done.Status != storydraft.Succeeded {
		t.Fatalf("opt-in: %+v %v", done, err)
	}
	current, err = s.ReadDraft(ctx, d.ID)
	if err != nil || !reflect.DeepEqual(current.Content.InitialWorldbook, suggestion.InitialWorldbook) {
		t.Fatalf("replacement did not publish: %+v %v", current, err)
	}
	newIntent.ExpectedVersion = current.Version
	active, start, err = s.BeginGeneration(ctx, d.ID, "discard-race", newIntent, false)
	if err != nil || !start {
		t.Fatal(err)
	}
	if _, err = s.DiscardDraft(ctx, d.ID, "discard", current.Version); err != nil {
		t.Fatal(err)
	}
	outcome, err = s.FinishGeneration(ctx, active, &suggestion, "")
	if err != nil || outcome.Status != storydraft.Cancelled {
		t.Fatalf("discard fence: %+v %v", outcome, err)
	}
	assertDraftCounts(t, s, 0)
}

func TestStoryDraftGenerationUsesLastOrdinarySlotNotTerminalReservations(t *testing.T) {
	ctx := context.Background()
	s := openGenerationDraft(t, filepath.Join(t.TempDir(), "gen-quota.db"))
	a, intent := seedGenerationDraft(t, s, "confirm")
	b, _ := seedGenerationDraft(t, s, "discard")
	// Two creates and two saves already consumed four ordinary receipts.
	for n := 4; n < storydraft.MaxOperations-3; n++ {
		if _, err := s.SaveDraft(ctx, a.ID, fmt.Sprintf("filler-%d", n), a.Version, a.Content); err != nil {
			t.Fatalf("fill %d: %v", n, err)
		}
	}
	intent.IncludeInitialWorldbook = true
	g, started, err := s.BeginGeneration(ctx, a.ID, "final-ordinary", intent, false)
	if err != nil || !started {
		t.Fatalf("final ordinary slot: %+v %v", g, err)
	}
	_, _, err = s.BeginGeneration(ctx, b.ID, "cannot-use-terminal", intent, false)
	checkGenerationCode(t, err, storydraft.CodeCapacity)
	fields := generatedFields()
	done, err := s.FinishGeneration(ctx, g, &fields, "")
	if err != nil || done.Status != storydraft.Succeeded {
		t.Fatalf("generation should finalize without an additional slot: %+v %v", done, err)
	}
	if _, err := s.ConfirmDraft(ctx, a.ID, "confirm", done.PublishedVersion); err != nil {
		t.Fatalf("reserved confirm failed: %v", err)
	}
	if _, err := s.DiscardDraft(ctx, b.ID, "discard", b.Version); err != nil {
		t.Fatalf("reserved discard failed: %v", err)
	}
	if count := draftReceiptCount(t, s) + countRows(t, s.DB(), "SELECT count(*) FROM story_draft_generations"); count != storydraft.MaxOperations {
		t.Fatalf("combined receipt count=%d", count)
	}
	again, err := s.FindGeneration(ctx, a.ID, "final-ordinary", intent)
	if err != nil || !reflect.DeepEqual(again, done) {
		t.Fatalf("full-capacity replay: %+v %v", again, err)
	}
}
