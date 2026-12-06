package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/rynvaro/loreframe/internal/storydraft"
	"github.com/rynvaro/loreframe/internal/work"
)

func TestStoryDraftRestartAndDiscardFence(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "drafts.db")
	open := func() *Store {
		t.Helper()
		s, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	s := open()
	d, err := s.CreateDraft(ctx, "create-one")
	if err != nil || d.Version != 1 || d.State != storydraft.Active {
		t.Fatalf("create: %+v %v", d, err)
	}
	saved, err := s.SaveDraft(ctx, d.ID, "save-new", 1, storydraft.Content{Brief: "海边", Title: "Unfinished"})
	if err != nil || saved.Version != 2 {
		t.Fatalf("save: %+v %v", saved, err)
	}
	if _, err := s.DiscardDraft(ctx, d.ID, "stale-discard", 1); err == nil {
		t.Fatal("stale discard succeeded")
	} else {
		var got *storydraft.Error
		if !errors.As(err, &got) || got.Code != storydraft.CodeVersionConflict || got.CurrentVersion != 2 {
			t.Fatalf("wrong conflict: %v", err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	active, err := s.ListDrafts(ctx)
	if err != nil || len(active) != 1 || !reflect.DeepEqual(active[0], saved) {
		t.Fatalf("resumed drafts: %+v %v", active, err)
	}
	same, err := s.CreateDraft(ctx, "create-one")
	if err != nil || !reflect.DeepEqual(same, d) {
		t.Fatalf("create replay: %+v %v", same, err)
	}
	discarded, err := s.DiscardDraft(ctx, d.ID, "explicit-discard", 2)
	if err != nil || discarded.State != storydraft.Discarded || !reflect.DeepEqual(discarded.Content, saved.Content) {
		t.Fatalf("discard: %+v %v", discarded, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	again, err := s.DiscardDraft(ctx, d.ID, "explicit-discard", 2)
	if err != nil || !reflect.DeepEqual(again, discarded) {
		t.Fatalf("discard replay: %+v %v", again, err)
	}
	if _, err := s.DiscardDraft(ctx, d.ID, "explicit-discard", 1); repositoryCode(err) != work.CodeIdempotencyConflict {
		t.Fatalf("changed replay error: %v", err)
	}
	list, err := s.ListDrafts(ctx)
	if err != nil || len(list) != 0 {
		t.Fatalf("discarded draft remained in list: %+v %v", list, err)
	}
	assertDraftCounts(t, s, 0)
}

func TestStoryDraftConfirmAtomicAndOnce(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "drafts.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	d, err := s.CreateDraft(ctx, "create-one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfirmDraft(ctx, d.ID, "incomplete", 1); repositoryCode(err) != work.CodeInvalidInput {
		t.Fatalf("incomplete confirm: %v", err)
	}
	_, err = s.SaveDraft(ctx, d.ID, "save-complete", 1, storydraft.Content{Title: "Seaside", CharacterName: "Ava", CharacterPersona: "Friendly", Opening: "Hello"})
	if err != nil {
		t.Fatal(err)
	}
	assertDraftCounts(t, s, 0)
	s.fault = func() error { return errors.New("between initial work insertion and draft transition") }
	if _, err := s.ConfirmDraft(ctx, d.ID, "confirm-one", 2); err == nil {
		t.Fatal("injected failure did not roll back")
	}
	assertDraftCounts(t, s, 0)
	if found, err := s.ReadDraft(ctx, d.ID); err != nil || found.State != storydraft.Active || found.Version != 2 {
		t.Fatalf("draft after failed transaction: %+v %v", found, err)
	}
	s.fault = nil
	type result struct {
		request string
		d       storydraft.Draft
		err     error
	}
	results := make(chan result, 3)
	for _, id := range []string{"confirm-one", "confirm-one", "confirm-competing"} {
		go func() { d, err := s.ConfirmDraft(ctx, d.ID, id, 2); results <- result{id, d, err} }()
	}
	var winner result
	for range 3 {
		out := <-results
		if out.err != nil {
			var lifecycle *storydraft.Error
			if !errors.As(out.err, &lifecycle) || lifecycle.Code != storydraft.CodeNotActive {
				t.Fatalf("competing confirm: %v", out.err)
			}
			continue
		}
		if out.d.State != storydraft.Converted || out.d.WorkID == "" || out.d.RevisionID == "" {
			t.Fatalf("bad conversion: %+v", out)
		}
		if winner.request != "" && (!reflect.DeepEqual(out.d, winner.d) || out.request != winner.request) {
			t.Fatalf("two independent conversions: %+v %+v", winner, out)
		}
		winner = out
	}
	if winner.request == "" {
		t.Fatal("no confirm succeeded")
	}
	assertDraftCounts(t, s, 1)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	replay, err := reopened.ConfirmDraft(ctx, d.ID, winner.request, 2)
	if err != nil || !reflect.DeepEqual(replay, winner.d) {
		t.Fatalf("confirm replay: %+v %v", replay, err)
	}
	if _, err := reopened.ConfirmDraft(ctx, d.ID, winner.request, 1); repositoryCode(err) != work.CodeIdempotencyConflict {
		t.Fatalf("conflicting confirm replay: %v", err)
	}
	revision, err := reopened.Revision(ctx, replay.WorkID, replay.RevisionID)
	if err != nil || revision.Definition.Title != "Seaside" || revision.Definition.EntryPageID != "chat" || len(revision.Definition.Pages) != 1 {
		t.Fatalf("wrong initial revision: %+v %v", revision, err)
	}
}

func repositoryCode(err error) string {
	var e *work.RepositoryError
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func assertDraftCounts(t *testing.T, s *Store, expected int) {
	t.Helper()
	for _, table := range []string{"works", "work_revisions", "change_proposals"} {
		var count int
		want := expected
		if table == "change_proposals" {
			want = 0
		}
		if err := s.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != want {
			t.Fatalf("%s count=%d want=%d: %v", table, count, want, err)
		}
	}
}

func TestStoryDraftReceiptCapacityReservesTerminalTransitions(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "quota.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	a, err := s.CreateDraft(ctx, "create-a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreateDraft(ctx, "create-b")
	if err != nil {
		t.Fatal(err)
	}
	content := storydraft.Content{Title: "Seaside", CharacterName: "Ava", CharacterPersona: "Friendly", Opening: "Hello"}
	saved, err := s.SaveDraft(ctx, a.ID, "saved", 1, content)
	if err != nil {
		t.Fatal(err)
	}
	expectCapacity := func(err error) {
		t.Helper()
		var e *storydraft.Error
		if !errors.As(err, &e) || e.Code != storydraft.CodeCapacity {
			t.Fatalf("expected capacity error, got %v", err)
		}
	}
	// Use supported equal saves to consume successful receipts while holding the
	// saved version constant. Two create receipts and one save already exist.
	for n := 3; n < storydraft.MaxOperations-3; n++ {
		if _, err := s.SaveDraft(ctx, a.ID, fmt.Sprintf("filler-%d", n), saved.Version, content); err != nil {
			t.Fatalf("fill ordinary receipts at %d: %v", n, err)
		}
	}
	// With one free slot, create needs two but save can still use the last one.
	_, err = s.CreateDraft(ctx, "too-late-create")
	expectCapacity(err)
	last, err := s.SaveDraft(ctx, a.ID, "last-ordinary", saved.Version, content)
	if err != nil || !reflect.DeepEqual(last, saved) {
		t.Fatalf("last ordinary save: %+v %v", last, err)
	}
	_, err = s.SaveDraft(ctx, b.ID, "over-limit", b.Version, storydraft.Content{Title: "Cannot save"})
	expectCapacity(err)
	_, err = s.CreateDraft(ctx, "over-limit-create")
	expectCapacity(err)

	finished, err := s.ConfirmDraft(ctx, a.ID, "confirm", saved.Version)
	if err != nil || finished.State != storydraft.Converted {
		t.Fatalf("reserved confirm: %+v %v", finished, err)
	}
	dropped, err := s.DiscardDraft(ctx, b.ID, "discard", b.Version)
	if err != nil || dropped.State != storydraft.Discarded {
		t.Fatalf("reserved discard: %+v %v", dropped, err)
	}
	if n := draftReceiptCount(t, s); n != storydraft.MaxOperations {
		t.Fatalf("receipt count=%d, limit=%d", n, storydraft.MaxOperations)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	replay := func(got storydraft.Draft, err error, want storydraft.Draft) {
		t.Helper()
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("capacity replay: %+v, want %+v; %v", got, want, err)
		}
	}
	got, err := reopened.CreateDraft(ctx, "create-a")
	replay(got, err, a)
	got, err = reopened.SaveDraft(ctx, a.ID, "last-ordinary", saved.Version, content)
	replay(got, err, last)
	got, err = reopened.ConfirmDraft(ctx, a.ID, "confirm", saved.Version)
	replay(got, err, finished)
	got, err = reopened.DiscardDraft(ctx, b.ID, "discard", b.Version)
	replay(got, err, dropped)
	assertDraftCounts(t, reopened, 1)
	_, err = reopened.CreateDraft(ctx, "still-full")
	expectCapacity(err)
}

func TestStoryDraftSaveReplayConflictAndUnchangedOrder(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, err := Open(ctx, filepath.Join(t.TempDir(), "save.db"), WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a, err := s.CreateDraft(ctx, "create-a")
	if err != nil {
		t.Fatal(err)
	}
	first := storydraft.Content{Title: "First"}
	now = now.Add(time.Second)
	v2, err := s.SaveDraft(ctx, a.ID, "save-first", 1, first)
	if err != nil || v2.Version != 2 {
		t.Fatalf("first save: %+v %v", v2, err)
	}
	second := storydraft.Content{Title: "Second"}
	now = now.Add(time.Second)
	v3, err := s.SaveDraft(ctx, a.ID, "save-second", 2, second)
	if err != nil || v3.Version != 3 {
		t.Fatalf("newer save: %+v %v", v3, err)
	}
	now = now.Add(time.Second)
	b, err := s.CreateDraft(ctx, "create-b")
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	equal, err := s.SaveDraft(ctx, a.ID, "save-equal", 3, second)
	if err != nil || !reflect.DeepEqual(equal, v3) {
		t.Fatalf("equal save reordered or changed draft: %+v %v", equal, err)
	}
	list, err := s.ListDrafts(ctx)
	if err != nil || len(list) != 2 || list[0].ID != b.ID || !reflect.DeepEqual(list[1], v3) {
		t.Fatalf("equal save changed list order: %+v %v", list, err)
	}
	checkOriginal := func() {
		t.Helper()
		got, err := s.SaveDraft(ctx, a.ID, "save-first", 1, first)
		if err != nil || !reflect.DeepEqual(got, v2) {
			t.Fatalf("save replay did not return original receipt: %+v %v", got, err)
		}
	}
	before := draftReceiptCount(t, s)
	checkOriginal()
	if _, err := s.SaveDraft(ctx, a.ID, "save-first", 1, second); repositoryCode(err) != work.CodeIdempotencyConflict {
		t.Fatalf("changed content under existing ID: %v", err)
	}
	if _, err := s.SaveDraft(ctx, a.ID, "save-first", 3, first); repositoryCode(err) != work.CodeIdempotencyConflict {
		t.Fatalf("changed version under existing ID: %v", err)
	}
	if _, err := s.SaveDraft(ctx, a.ID, "stale-fresh-id", 2, first); err == nil {
		t.Fatal("stale save unexpectedly succeeded")
	} else {
		var e *storydraft.Error
		if !errors.As(err, &e) || e.Code != storydraft.CodeVersionConflict || e.CurrentVersion != 3 {
			t.Fatalf("wrong stale-save response: %v", err)
		}
	}
	if current, err := s.ReadDraft(ctx, a.ID); err != nil || !reflect.DeepEqual(current, v3) || draftReceiptCount(t, s) != before {
		t.Fatalf("replay or rejected save changed saved state: %+v %v", current, err)
	}
	if _, err := s.DiscardDraft(ctx, a.ID, "discard-a", 3); err != nil {
		t.Fatal(err)
	}
	checkOriginal()
	if count := draftReceiptCount(t, s); count != before+1 {
		t.Fatalf("unexpected receipt count after discard and replay: %d", count)
	}
	assertDraftCounts(t, s, 0)
}

func draftReceiptCount(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM story_draft_operations").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Seed the exact version/content wrapper used before initialWorldbook existed.
func TestStoryDraftLegacySaveReceiptSurvivesWorldbookExtension(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	d, err := s.CreateDraft(ctx, "legacy-create")
	if err != nil {
		t.Fatal(err)
	}
	body := `{"brief":"","title":"\u003c海边\u003e","characterName":"Ava","characterPersona":"Guide","opening":"Welcome"}`
	hash := sha256.Sum256([]byte(`{"Version":1,"Content":` + body + `}`))
	old := fmt.Sprintf(`{"draftId":%q,"version":2,"state":"active","content":%s,"createdAt":%q,"updatedAt":%q}`, d.ID, body, d.CreatedAt.Format(time.RFC3339Nano), d.UpdatedAt.Format(time.RFC3339Nano))
	if _, err := s.db.Exec(`UPDATE story_drafts SET version=2,content_json=? WHERE id=?`, body, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO story_draft_operations (kind,scope,request_id,fingerprint,draft_id,result_json) VALUES ('save',?,'legacy-save',?,?,?)`, d.ID, hex.EncodeToString(hash[:]), d.ID, old); err != nil {
		t.Fatal(err)
	}
	payload := storydraft.Content{Title: "<海边>", CharacterName: "Ava", CharacterPersona: "Guide", Opening: "Welcome", InitialWorldbook: []storydraft.InitialEntry{}}
	newer := payload.Clone()
	newer.InitialWorldbook = []storydraft.InitialEntry{{Keywords: []string{" 灯塔 "}, Content: "  Low tide reveals a door. "}}
	saved, err := s.SaveDraft(ctx, d.ID, "save-worldbook", 2, newer)
	if err != nil || saved.Version != 3 {
		t.Fatalf("adding content: %+v %v", saved, err)
	}
	newer.InitialWorldbook[0].Keywords[0] = "edited locally"
	if saved.Content.InitialWorldbook[0].Keywords[0] == "edited locally" {
		t.Fatal("save aliased caller's draft")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	current, err := s.ReadDraft(ctx, d.ID)
	if err != nil || !reflect.DeepEqual(saved, current) {
		t.Fatalf("worldbook lost on restart: %+v %v", current, err)
	}
	if _, err := s.ConfirmDraft(ctx, d.ID, "confirm-worldbook", 3); err != nil {
		t.Fatal(err)
	}
	replay, err := s.SaveDraft(ctx, d.ID, "legacy-save", 1, payload)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(replay)
	if err != nil || string(got) != old {
		t.Fatalf("legacy receipt changed: %s want %s (%v)", got, old, err)
	}
}
