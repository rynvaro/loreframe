package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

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
	if err != nil || len(active) != 1 || active[0] != saved {
		t.Fatalf("resumed drafts: %+v %v", active, err)
	}
	same, err := s.CreateDraft(ctx, "create-one")
	if err != nil || same != d {
		t.Fatalf("create replay: %+v %v", same, err)
	}
	discarded, err := s.DiscardDraft(ctx, d.ID, "explicit-discard", 2)
	if err != nil || discarded.State != storydraft.Discarded || discarded.Content != saved.Content {
		t.Fatalf("discard: %+v %v", discarded, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	again, err := s.DiscardDraft(ctx, d.ID, "explicit-discard", 2)
	if err != nil || again != discarded {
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
		if winner.request != "" && (out.d != winner.d || out.request != winner.request) {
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
	if err != nil || replay != winner.d {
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
