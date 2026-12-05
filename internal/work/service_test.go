package work_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/storage"
	"github.com/rynvaro/loreframe/internal/work"
)

func testService(t *testing.T) *work.WorkService {
	t.Helper()
	cat, err := assets.Load(filepath.Join("..", "..", "assets", "catalog.json"))
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	store, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"), storage.WithCatalog(cat))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc, err := work.NewWorkService(store, cat)
	if err != nil {
		t.Fatalf("new work service: %v", err)
	}
	return svc
}

func repoCode(t *testing.T, err error) string {
	t.Helper()
	var re *work.RepositoryError
	if !errors.As(err, &re) {
		t.Fatalf("want RepositoryError, got %T (%v)", err, err)
	}
	return re.Code
}

func hasPhaseCode(t *testing.T, err error, phase, code string) bool {
	t.Helper()
	var ve *work.ValidationError
	if !errors.As(err, &ve) || ve.Phase != phase {
		return false
	}
	for _, d := range ve.Details {
		if d.Code == code {
			return true
		}
	}
	return false
}

// TestServiceCreateWork (E-01) covers creating a valid playable
// initial work, input validation and create replay.
func TestServiceCreateWork(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	w, rev, err := svc.CreateWork(ctx, work.CreateWorkInput{
		RequestID: "req-1", Title: "My Story", CharacterName: "Avery",
		CharacterPersona: "A friendly keeper", OpeningText: "Hello there.",
	})
	if err != nil {
		t.Fatalf("create work: %v", err)
	}
	if w.HeadRevisionID != rev.ID {
		t.Fatalf("head = %q, want revision %q", w.HeadRevisionID, rev.ID)
	}
	def := rev.Definition
	if def.EntryPageID != "chat" || len(def.Pages) != 1 {
		t.Fatalf("definition = %+v, want one chat entry page", def)
	}
	page := def.Pages["chat"]
	if page.Layout.Kind != work.LayoutChat || page.Layout.CharacterID != "character_1" {
		t.Fatalf("chat layout = %+v, want chat bound to character_1", page.Layout)
	}
	if def.Opening.CharacterID != "character_1" || def.Opening.Text != "Hello there." {
		t.Fatalf("opening = %+v", def.Opening)
	}
	if len(def.Actions) != 0 || len(def.Variables) != 0 || len(def.Worldbook) != 0 || len(def.Assets) != 0 {
		t.Fatal("initial work should have empty actions, variables, worldbook and assets")
	}
	// The created work is playable immediately: it validates.
	if err := work.Validate(def, nil); err != nil {
		t.Fatalf("created definition does not validate: %v", err)
	}
	// Invalid inputs are rejected before any write.
	for _, in := range []work.CreateWorkInput{
		{Title: "", CharacterName: "A", CharacterPersona: "P", OpeningText: "T"},
		{Title: "T", CharacterName: "", CharacterPersona: "P", OpeningText: "T"},
		{Title: "T", CharacterName: "A", CharacterPersona: "", OpeningText: "T"},
		{Title: "T", CharacterName: "A", CharacterPersona: "P", OpeningText: ""},
	} {
		if _, _, err := svc.CreateWork(ctx, in); repoCode(t, err) != work.CodeInvalidInput {
			t.Fatalf("invalid create input %+v: got %v, want invalid_input", in, err)
		}
	}
	// An approved avatar adds a work-local asset entry the character
	// points to.
	_, avatarRev, err := svc.CreateWork(ctx, work.CreateWorkInput{
		RequestID: "req-avatar", Title: "With Avatar", CharacterName: "Avery",
		CharacterPersona: "A friendly keeper", OpeningText: "Hello.", AvatarCatalogID: "parcel_v1",
	})
	if err != nil {
		t.Fatalf("create work with avatar: %v", err)
	}
	if got := avatarRev.Definition.Assets["avatar"]; got.CatalogID != "parcel_v1" {
		t.Fatalf("avatar asset = %+v, want catalogId parcel_v1", got)
	}
	if got := avatarRev.Definition.Characters["character_1"].AvatarAssetID; got != "avatar" {
		t.Fatalf("character avatarAssetId = %q, want the work-local key avatar", got)
	}
	// An unapproved avatar catalog ID is a candidate-phase asset error.
	if _, _, err := svc.CreateWork(ctx, work.CreateWorkInput{
		Title: "T", CharacterName: "A", CharacterPersona: "P", OpeningText: "T", AvatarCatalogID: "missing_v9",
	}); !hasPhaseCode(t, err, work.PhaseCandidate, work.CodeInvalidAsset) {
		t.Fatalf("unapproved avatar: got %v, want candidate-phase invalid_asset", err)
	}
	// Identical replay returns the original work; a different title
	// under the same request ID conflicts.
	w2, rev2, err := svc.CreateWork(ctx, work.CreateWorkInput{
		RequestID: "req-1", Title: "My Story", CharacterName: "Avery",
		CharacterPersona: "A friendly keeper", OpeningText: "Hello there.",
	})
	if err != nil || w2.ID != w.ID || rev2.ID != rev.ID {
		t.Fatalf("create replay: work %v rev %v err %v, want %s/%s", w2, rev2, err, w.ID, rev.ID)
	}
	if _, _, err := svc.CreateWork(ctx, work.CreateWorkInput{
		RequestID: "req-1", Title: "Other Title", CharacterName: "Avery",
		CharacterPersona: "A friendly keeper", OpeningText: "Hello there.",
	}); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("mismatched create replay: got %v, want idempotency_conflict", err)
	}
}

// TestServiceSaveManual (E-02/E-05/E-09) covers manual save, stale
// base rejection and atomic failure.
func TestServiceSaveManual(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	w, rev, err := svc.CreateWork(ctx, work.CreateWorkInput{
		Title: "T", CharacterName: "A", CharacterPersona: "P", OpeningText: "Hi.",
	})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := svc.SaveManual(ctx, work.SaveManualInput{
		WorkID: w.ID, BaseRevisionID: rev.ID, RequestID: "req-save",
		Operations: []work.Operation{{Op: work.OpSetTitle, Title: "Renamed"}},
	})
	if err != nil {
		t.Fatalf("save manual: %v", err)
	}
	if saved.ParentRevisionID != rev.ID || saved.Definition.Title != "Renamed" {
		t.Fatalf("saved revision = %+v", saved)
	}
	head, err := svc.Work(ctx, w.ID)
	if err != nil || head.HeadRevisionID != saved.ID {
		t.Fatalf("head = %+v err %v, want %s", head, err, saved.ID)
	}
	// A stale base is rejected without a silent rebase.
	if _, err := svc.SaveManual(ctx, work.SaveManualInput{
		WorkID: w.ID, BaseRevisionID: rev.ID,
		Operations: []work.Operation{{Op: work.OpSetTitle, Title: "Stale"}},
	}); repoCode(t, err) != work.CodeStaleRevision {
		t.Fatalf("stale save: got %v, want stale_revision", err)
	}
	// An invalid batch leaves the saved head intact (E-05).
	if _, err := svc.SaveManual(ctx, work.SaveManualInput{
		WorkID: w.ID, BaseRevisionID: saved.ID,
		Operations: []work.Operation{{Op: work.OpSetEntryPage, PageID: "missing_page"}},
	}); err == nil {
		t.Fatal("invalid batch saved, want rejection")
	}
	head, _ = svc.Work(ctx, w.ID)
	if head.HeadRevisionID != saved.ID {
		t.Fatalf("head moved after failed save: %s", head.HeadRevisionID)
	}
	// Saving against a missing work or revision is not found.
	if _, err := svc.SaveManual(ctx, work.SaveManualInput{
		WorkID: "work_missing", BaseRevisionID: rev.ID,
		Operations: []work.Operation{{Op: work.OpSetTitle, Title: "X"}},
	}); repoCode(t, err) != work.CodeRevisionNotFound {
		t.Fatalf("save on missing work: got %v, want revision_not_found", err)
	}
}

// TestServiceRestore (E-13) covers restoring a historical snapshot
// as a new head, never moving the head backwards.
func TestServiceRestore(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	w, rev, err := svc.CreateWork(ctx, work.CreateWorkInput{
		Title: "Original", CharacterName: "A", CharacterPersona: "P", OpeningText: "Hi.",
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.SaveManual(ctx, work.SaveManualInput{
		WorkID: w.ID, BaseRevisionID: rev.ID,
		Operations: []work.Operation{{Op: work.OpSetTitle, Title: "Second"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	restored, err := svc.Restore(ctx, work.RestoreInput{
		WorkID: w.ID, BaseRevisionID: second.ID, SourceRevisionID: rev.ID, RequestID: "req-restore",
	})
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if restored.Definition.Title != "Original" || restored.ParentRevisionID != second.ID || restored.Source != work.ChangeSourceRestore {
		t.Fatalf("restored revision = %+v", restored)
	}
	// The historical snapshot itself is unchanged and still readable.
	old, err := svc.Revision(ctx, w.ID, rev.ID)
	if err != nil || old.Definition.Title != "Original" {
		t.Fatalf("source revision after restore = %+v err %v", old, err)
	}
	// A stale restore base is rejected.
	if _, err := svc.Restore(ctx, work.RestoreInput{
		WorkID: w.ID, BaseRevisionID: rev.ID, SourceRevisionID: rev.ID,
	}); repoCode(t, err) != work.CodeStaleRevision {
		t.Fatalf("stale restore: got %v, want stale_revision", err)
	}
	// A source revision from another work is not found.
	w2, rev2, err := svc.CreateWork(ctx, work.CreateWorkInput{
		Title: "Other", CharacterName: "B", CharacterPersona: "Q", OpeningText: "Yo.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Restore(ctx, work.RestoreInput{
		WorkID: w2.ID, BaseRevisionID: rev2.ID, SourceRevisionID: rev.ID,
	}); repoCode(t, err) != work.CodeRevisionNotFound {
		t.Fatalf("cross-work restore: got %v, want revision_not_found", err)
	}
}

// TestServiceProposal (E-07/E-08/E-10) covers the proposal
// lifecycle through the service.
func TestServiceProposal(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	w, rev, err := svc.CreateWork(ctx, work.CreateWorkInput{
		Title: "T", CharacterName: "A", CharacterPersona: "P", OpeningText: "Hi.",
	})
	if err != nil {
		t.Fatal(err)
	}
	ops := []work.Operation{{Op: work.OpSetTitle, Title: "Proposed"}}
	cand, err := work.ApplyBatch(rev.Definition, ops, nil)
	if err != nil {
		t.Fatal(err)
	}
	// A candidate that does not match its operations is rejected.
	wrong, err := work.ApplyBatch(rev.Definition, []work.Operation{{Op: work.OpSetTitle, Title: "Other"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveProposal(ctx, work.SaveProposalInput{
		WorkID: w.ID, BaseRevisionID: rev.ID, Operations: ops, Candidate: wrong,
		SourceSessionID: "sess-1", SourceRunID: "run-1", RequestID: "req-bad",
	}); repoCode(t, err) != work.CodeInvalidInput {
		t.Fatalf("mismatched candidate: got %v, want invalid_input", err)
	}
	prop, err := svc.SaveProposal(ctx, work.SaveProposalInput{
		WorkID: w.ID, BaseRevisionID: rev.ID, Operations: ops, Candidate: cand,
		SourceSessionID: "sess-1", SourceRunID: "run-1", RequestID: "req-prop",
	})
	if err != nil {
		t.Fatalf("save proposal: %v", err)
	}
	if prop.Status != work.ProposalPending || !prop.Validation.Valid {
		t.Fatalf("proposal = %+v, want pending with a valid report", prop)
	}
	// The head does not move before approval (E-07).
	head, _ := svc.Work(ctx, w.ID)
	if head.HeadRevisionID != rev.ID {
		t.Fatalf("head moved before approval: %s", head.HeadRevisionID)
	}
	// Apply, then replay the apply: the same revision, no duplicate.
	applied, appliedRev, err := svc.ApplyProposal(ctx, prop.ID)
	if err != nil || applied.Status != work.ProposalApplied || appliedRev.Definition.Title != "Proposed" {
		t.Fatalf("apply: %+v %+v err %v", applied, appliedRev, err)
	}
	_, replayedRev, err := svc.ApplyProposal(ctx, prop.ID)
	if err != nil || replayedRev.ID != appliedRev.ID {
		t.Fatalf("applied replay: %+v err %v, want revision %s", replayedRev, err, appliedRev.ID)
	}
	// Reject a second proposal and check rejection leaves the work
	// unchanged (E-08).
	ops2 := []work.Operation{{Op: work.OpSetTitle, Title: "Rejected"}}
	cand2, err := work.ApplyBatch(appliedRev.Definition, ops2, nil)
	if err != nil {
		t.Fatal(err)
	}
	prop2, err := svc.SaveProposal(ctx, work.SaveProposalInput{
		WorkID: w.ID, BaseRevisionID: appliedRev.ID, Operations: ops2, Candidate: cand2,
		SourceSessionID: "sess-2", SourceRunID: "run-2", RequestID: "req-prop-2",
	})
	if err != nil {
		t.Fatal(err)
	}
	rejected, err := svc.RejectProposal(ctx, prop2.ID)
	if err != nil || rejected.Status != work.ProposalRejected {
		t.Fatalf("reject: %+v err %v", rejected, err)
	}
	head, _ = svc.Work(ctx, w.ID)
	if head.HeadRevisionID != appliedRev.ID {
		t.Fatalf("head moved after rejection: %s", head.HeadRevisionID)
	}
	if _, _, err := svc.ApplyProposal(ctx, prop2.ID); repoCode(t, err) != work.CodeProposalTerminal {
		t.Fatalf("apply rejected: got %v, want proposal_terminal", err)
	}
}

// TestFingerprintCanonical verifies that whitespace and JSON key
// order do not change a request fingerprint.
func TestFingerprintCanonical(t *testing.T) {
	a, err := work.Fingerprint([]byte(`{"b": 1, "a": [1, 2, {"x": "y"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	b, err := work.Fingerprint([]byte("{\n  \"a\": [1,2,{\"x\":\"y\"}],\n  \"b\": 1\n}"))
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Fatalf("fingerprints differ: %s vs %s", a, b)
	}
	c, err := work.Fingerprint([]byte(`{"a": 1, "b": 2}`))
	if err != nil {
		t.Fatal(err)
	}
	if a == c {
		t.Fatal("different content fingerprinted identically")
	}
	// Numbers normalize: 1e2 and 100 are the same value.
	d, err := work.Fingerprint([]byte(`{"n": 1e2}`))
	if err != nil {
		t.Fatal(err)
	}
	e, err := work.Fingerprint([]byte(`{"n": 100}`))
	if err != nil {
		t.Fatal(err)
	}
	if d != e {
		t.Fatal("1e2 and 100 fingerprinted differently")
	}
	if _, err := work.Fingerprint([]byte(`{"a": 1} {"b": 2}`)); err == nil {
		t.Fatal("trailing data fingerprinted without error")
	}
	if _, err := work.Fingerprint([]byte(`not json`)); err == nil {
		t.Fatal("invalid JSON fingerprinted without error")
	}
}

// TestServiceLists covers bounded pagination through the service.
func TestServiceLists(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	for i := 0; i < 3; i++ {
		if _, _, err := svc.CreateWork(ctx, work.CreateWorkInput{
			Title: "W", CharacterName: "A", CharacterPersona: "P", OpeningText: "Hi.",
		}); err != nil {
			t.Fatal(err)
		}
	}
	works, next, err := svc.ListWorks(ctx, 2, "")
	if err != nil || len(works) != 2 || next == "" {
		t.Fatalf("first page = %d next %q err %v", len(works), next, err)
	}
	works, next, err = svc.ListWorks(ctx, 2, next)
	if err != nil || len(works) != 1 || next != "" {
		t.Fatalf("second page = %d next %q err %v", len(works), next, err)
	}
}
