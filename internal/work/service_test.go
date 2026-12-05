package work_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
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
		{RequestID: "req-bad-1", Title: "", CharacterName: "A", CharacterPersona: "P", OpeningText: "T"},
		{RequestID: "req-bad-2", Title: "T", CharacterName: "", CharacterPersona: "P", OpeningText: "T"},
		{RequestID: "req-bad-3", Title: "T", CharacterName: "A", CharacterPersona: "", OpeningText: "T"},
		{RequestID: "req-bad-4", Title: "T", CharacterName: "A", CharacterPersona: "P", OpeningText: ""},
	} {
		if _, _, err := svc.CreateWork(ctx, in); repoCode(t, err) != work.CodeInvalidInput {
			t.Fatalf("invalid create input %+v: got %v, want invalid_input", in, err)
		}
	}
	// A missing request ID is rejected: every durable write carries
	// request identity.
	if _, _, err := svc.CreateWork(ctx, work.CreateWorkInput{
		Title: "T", CharacterName: "A", CharacterPersona: "P", OpeningText: "T",
	}); repoCode(t, err) != work.CodeInvalidInput {
		t.Fatalf("missing request ID: got %v, want invalid_input", err)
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
		RequestID: "req-avatar-bad", Title: "T", CharacterName: "A", CharacterPersona: "P", OpeningText: "T", AvatarCatalogID: "missing_v9",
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
		RequestID: "req-manual-create", Title: "T", CharacterName: "A", CharacterPersona: "P", OpeningText: "Hi.",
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
		WorkID: w.ID, BaseRevisionID: rev.ID, RequestID: "req-save-stale",
		Operations: []work.Operation{{Op: work.OpSetTitle, Title: "Stale"}},
	}); repoCode(t, err) != work.CodeStaleRevision {
		t.Fatalf("stale save: got %v, want stale_revision", err)
	}
	// An invalid batch leaves the saved head intact (E-05).
	if _, err := svc.SaveManual(ctx, work.SaveManualInput{
		WorkID: w.ID, BaseRevisionID: saved.ID, RequestID: "req-save-bad",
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
		WorkID: "work_missing", BaseRevisionID: rev.ID, RequestID: "req-save-missing",
		Operations: []work.Operation{{Op: work.OpSetTitle, Title: "X"}},
	}); repoCode(t, err) != work.CodeRevisionNotFound {
		t.Fatalf("save on missing work: got %v, want revision_not_found", err)
	}
	// A missing request ID is rejected.
	if _, err := svc.SaveManual(ctx, work.SaveManualInput{
		WorkID: w.ID, BaseRevisionID: saved.ID,
		Operations: []work.Operation{{Op: work.OpSetTitle, Title: "X"}},
	}); repoCode(t, err) != work.CodeInvalidInput {
		t.Fatalf("missing request ID: got %v, want invalid_input", err)
	}
}

// TestServiceRestore (E-13) covers restoring a historical snapshot
// as a new head, never moving the head backwards.
func TestServiceRestore(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	w, rev, err := svc.CreateWork(ctx, work.CreateWorkInput{
		RequestID: "req-restore-create", Title: "Original", CharacterName: "A", CharacterPersona: "P", OpeningText: "Hi.",
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.SaveManual(ctx, work.SaveManualInput{
		WorkID: w.ID, BaseRevisionID: rev.ID, RequestID: "req-restore-save",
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
		WorkID: w.ID, BaseRevisionID: rev.ID, SourceRevisionID: rev.ID, RequestID: "req-restore-stale",
	}); repoCode(t, err) != work.CodeStaleRevision {
		t.Fatalf("stale restore: got %v, want stale_revision", err)
	}
	// A source revision from another work is not found.
	w2, rev2, err := svc.CreateWork(ctx, work.CreateWorkInput{
		RequestID: "req-restore-create-2", Title: "Other", CharacterName: "B", CharacterPersona: "Q", OpeningText: "Yo.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Restore(ctx, work.RestoreInput{
		WorkID: w2.ID, BaseRevisionID: rev2.ID, SourceRevisionID: rev.ID, RequestID: "req-restore-cross",
	}); repoCode(t, err) != work.CodeRevisionNotFound {
		t.Fatalf("cross-work restore: got %v, want revision_not_found", err)
	}
	// A missing request ID is rejected.
	if _, err := svc.Restore(ctx, work.RestoreInput{
		WorkID: w.ID, BaseRevisionID: restored.ID, SourceRevisionID: rev.ID,
	}); repoCode(t, err) != work.CodeInvalidInput {
		t.Fatalf("missing request ID: got %v, want invalid_input", err)
	}
}

// TestServiceProposal (E-07/E-08/E-10) covers the proposal
// lifecycle through the service.
func TestServiceProposal(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	w, rev, err := svc.CreateWork(ctx, work.CreateWorkInput{
		RequestID: "req-prop-create", Title: "T", CharacterName: "A", CharacterPersona: "P", OpeningText: "Hi.",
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
		CreatorInput: "Rename the title to Proposed", SourceSessionID: "sess-1", SourceRunID: "run-1", RequestID: "req-bad",
	}); repoCode(t, err) != work.CodeInvalidInput {
		t.Fatalf("mismatched candidate: got %v, want invalid_input", err)
	}
	prop, err := svc.SaveProposal(ctx, work.SaveProposalInput{
		WorkID: w.ID, BaseRevisionID: rev.ID, Operations: ops, Candidate: cand,
		CreatorInput: "Rename the title to Proposed", SourceSessionID: "sess-1", SourceRunID: "run-1", RequestID: "req-prop",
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
		CreatorInput: "Rename the title to Rejected", SourceSessionID: "sess-2", SourceRunID: "run-2", RequestID: "req-prop-2",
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
	// Numbers keep their literal form: 1e2 and 100 are distinct
	// inputs, and integers outside the float64 safe range never
	// collide.
	d, err := work.Fingerprint([]byte(`{"n": 1e2}`))
	if err != nil {
		t.Fatal(err)
	}
	e, err := work.Fingerprint([]byte(`{"n": 100}`))
	if err != nil {
		t.Fatal(err)
	}
	if d == e {
		t.Fatal("1e2 and 100 fingerprinted identically")
	}
	big1, err := work.Fingerprint([]byte(`{"n": 9007199254740993}`))
	if err != nil {
		t.Fatal(err)
	}
	big2, err := work.Fingerprint([]byte(`{"n": 9007199254740992}`))
	if err != nil {
		t.Fatal(err)
	}
	if big1 == big2 {
		t.Fatal("9007199254740993 and 9007199254740992 fingerprinted identically")
	}
	// Duplicate keys are rejected.
	if _, err := work.Fingerprint([]byte(`{"a": 1, "a": 2}`)); err == nil {
		t.Fatal("duplicate keys fingerprinted without error")
	}
	// A trailing closing delimiter is rejected, not silently ignored.
	if _, err := work.Fingerprint([]byte(`{"a": 1}}`)); err == nil {
		t.Fatal("trailing brace fingerprinted without error")
	}
	if _, err := work.Fingerprint([]byte(`[1, 2]]`)); err == nil {
		t.Fatal("trailing bracket fingerprinted without error")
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
	for _, reqID := range []string{"req-list-1", "req-list-2", "req-list-3"} {
		if _, _, err := svc.CreateWork(ctx, work.CreateWorkInput{
			RequestID: reqID, Title: "W", CharacterName: "A", CharacterPersona: "P", OpeningText: "Hi.",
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

// TestServiceReplayPrecedence verifies the replay pre-check runs
// before mutable preconditions: a reused request ID with different
// content conflicts even when the base is missing or the source does
// not exist, and a successful retry returns its stored identity
// without re-running validation.
func TestServiceReplayPrecedence(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	w, rev, err := svc.CreateWork(ctx, work.CreateWorkInput{
		RequestID: "req-prec-create", Title: "T", CharacterName: "A", CharacterPersona: "P", OpeningText: "Hi.",
	})
	if err != nil {
		t.Fatal(err)
	}
	ops := []work.Operation{{Op: work.OpSetTitle, Title: "Saved"}}
	saved, err := svc.SaveManual(ctx, work.SaveManualInput{
		WorkID: w.ID, BaseRevisionID: rev.ID, RequestID: "req-prec-save", Operations: ops,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Changed base with the same request ID: conflict, not
	// revision_not_found, even though the new base does not exist.
	if _, err := svc.SaveManual(ctx, work.SaveManualInput{
		WorkID: w.ID, BaseRevisionID: "rev_missing", RequestID: "req-prec-save", Operations: ops,
	}); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("changed base replay: got %v, want idempotency_conflict", err)
	}
	// Cross-kind reuse with a missing source: the same request ID
	// was used for a manual save, so a restore under it conflicts
	// instead of reporting the missing source.
	if _, err := svc.Restore(ctx, work.RestoreInput{
		WorkID: w.ID, BaseRevisionID: saved.ID, SourceRevisionID: "rev_missing", RequestID: "req-prec-save",
	}); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("cross-kind replay: got %v, want idempotency_conflict", err)
	}
	// Replay after the head advances: the identical retry returns
	// the original revision without touching the new head.
	advanced, err := svc.SaveManual(ctx, work.SaveManualInput{
		WorkID: w.ID, BaseRevisionID: saved.ID, RequestID: "req-prec-advance",
		Operations: []work.Operation{{Op: work.OpSetTitle, Title: "Advanced"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := svc.SaveManual(ctx, work.SaveManualInput{
		WorkID: w.ID, BaseRevisionID: rev.ID, RequestID: "req-prec-save", Operations: ops,
	})
	if err != nil || replayed.ID != saved.ID {
		t.Fatalf("replay after head advance: %+v err %v, want %s", replayed, err, saved.ID)
	}
	head, _ := svc.Work(ctx, w.ID)
	if head.HeadRevisionID != advanced.ID {
		t.Fatalf("head moved by replay: %s", head.HeadRevisionID)
	}
	// A successful create retry returns the stored identity even
	// though the input would now be validated again.
	w2, rev2, err := svc.CreateWork(ctx, work.CreateWorkInput{
		RequestID: "req-prec-create", Title: "T", CharacterName: "A", CharacterPersona: "P", OpeningText: "Hi.",
	})
	if err != nil || w2.ID != w.ID || rev2.ID != rev.ID {
		t.Fatalf("create replay: %v %v err %v, want %s/%s", w2, rev2, err, w.ID, rev.ID)
	}
}

// TestServiceProposalCreatorIdentity verifies the durable proposal
// identity is the admitted creator request, not the model-generated
// operations.
func TestServiceProposalCreatorIdentity(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	w, rev, err := svc.CreateWork(ctx, work.CreateWorkInput{
		RequestID: "req-creator-create", Title: "T", CharacterName: "A", CharacterPersona: "P", OpeningText: "Hi.",
	})
	if err != nil {
		t.Fatal(err)
	}
	ops := []work.Operation{{Op: work.OpSetTitle, Title: "Proposed"}}
	cand, err := work.ApplyBatch(rev.Definition, ops, nil)
	if err != nil {
		t.Fatal(err)
	}
	prop, err := svc.SaveProposal(ctx, work.SaveProposalInput{
		WorkID: w.ID, BaseRevisionID: rev.ID, Operations: ops, Candidate: cand,
		CreatorInput: "Rename the title", SourceSessionID: "sess-c", SourceRunID: "run-c", RequestID: "req-creator",
	})
	if err != nil {
		t.Fatalf("save proposal: %v", err)
	}
	// The same prompt with different operations replays the original
	// proposal: the model output is not the request identity.
	ops2 := []work.Operation{{Op: work.OpSetTitle, Title: "Different Title"}}
	cand2, err := work.ApplyBatch(rev.Definition, ops2, nil)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := svc.SaveProposal(ctx, work.SaveProposalInput{
		WorkID: w.ID, BaseRevisionID: rev.ID, Operations: ops2, Candidate: cand2,
		CreatorInput: "Rename the title", SourceSessionID: "sess-c", SourceRunID: "run-c", RequestID: "req-creator",
	})
	if err != nil || replayed.ID != prop.ID {
		t.Fatalf("same-prompt replay: %+v err %v, want %s", replayed, err, prop.ID)
	}
	// A different prompt with the same operations conflicts: two
	// different prompts are never the same request.
	if _, err := svc.SaveProposal(ctx, work.SaveProposalInput{
		WorkID: w.ID, BaseRevisionID: rev.ID, Operations: ops, Candidate: cand,
		CreatorInput: "Rename the title, please", SourceSessionID: "sess-c", SourceRunID: "run-c", RequestID: "req-creator",
	}); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("different-prompt replay: got %v, want idempotency_conflict", err)
	}
	// The same prompt with a different selection conflicts.
	if _, err := svc.SaveProposal(ctx, work.SaveProposalInput{
		WorkID: w.ID, BaseRevisionID: rev.ID, Operations: ops, Candidate: cand,
		CreatorInput: "Rename the title", CreatorSelection: &work.CreatorSelection{Kind: "page", ID: "shop"},
		SourceSessionID: "sess-c", SourceRunID: "run-c", RequestID: "req-creator",
	}); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("different-selection replay: got %v, want idempotency_conflict", err)
	}
	// Missing or overlong creator input is rejected.
	if _, err := svc.SaveProposal(ctx, work.SaveProposalInput{
		WorkID: w.ID, BaseRevisionID: rev.ID, Operations: ops, Candidate: cand,
		SourceSessionID: "sess-c", SourceRunID: "run-c", RequestID: "req-creator-bad",
	}); repoCode(t, err) != work.CodeInvalidInput {
		t.Fatalf("missing creator input: got %v, want invalid_input", err)
	}
	long := make([]byte, work.MaxCreatorInputBytes+1)
	for i := range long {
		long[i] = 'x'
	}
	if _, err := svc.SaveProposal(ctx, work.SaveProposalInput{
		WorkID: w.ID, BaseRevisionID: rev.ID, Operations: ops, Candidate: cand,
		CreatorInput: string(long), SourceSessionID: "sess-c", SourceRunID: "run-c", RequestID: "req-creator-long",
	}); repoCode(t, err) != work.CodeInvalidInput {
		t.Fatalf("overlong creator input: got %v, want invalid_input", err)
	}
	// Replay after the head advances returns the original proposal
	// even though its base is now stale.
	if _, _, err := svc.ApplyProposal(ctx, prop.ID); err != nil {
		t.Fatal(err)
	}
	replayed, err = svc.SaveProposal(ctx, work.SaveProposalInput{
		WorkID: w.ID, BaseRevisionID: rev.ID, Operations: ops, Candidate: cand,
		CreatorInput: "Rename the title", SourceSessionID: "sess-c", SourceRunID: "run-c", RequestID: "req-creator",
	})
	if err != nil || replayed.ID != prop.ID {
		t.Fatalf("replay after head advance: %+v err %v, want %s", replayed, err, prop.ID)
	}
}

// TestServiceProposalExactOrigin verifies the proposal replay
// pre-check requires the exact origin: the same request under a
// different run and a new request under an already used run both
// conflict, while the exact origin replays.
func TestServiceProposalExactOrigin(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	w, rev, err := svc.CreateWork(ctx, work.CreateWorkInput{
		RequestID: "req-origin-create", Title: "T", CharacterName: "A", CharacterPersona: "P", OpeningText: "Hi.",
	})
	if err != nil {
		t.Fatal(err)
	}
	save := func(input, reqID, runID string, ops []work.Operation) (*work.Proposal, error) {
		base, err := svc.Revision(ctx, w.ID, rev.ID)
		if err != nil {
			t.Fatal(err)
		}
		cand, err := work.ApplyBatch(base.Definition, ops, nil)
		if err != nil {
			t.Fatal(err)
		}
		return svc.SaveProposal(ctx, work.SaveProposalInput{
			WorkID: w.ID, BaseRevisionID: rev.ID, Operations: ops, Candidate: cand,
			CreatorInput: input, SourceSessionID: "sess-o", SourceRunID: runID, RequestID: reqID,
		})
	}
	ops := []work.Operation{{Op: work.OpSetTitle, Title: "Proposed"}}
	p1, err := save("first prompt", "r-1", "u-1", ops)
	if err != nil {
		t.Fatalf("P1: %v", err)
	}
	ops2 := []work.Operation{{Op: work.OpSetTitle, Title: "Second"}}
	if _, err := save("second prompt", "r-2", "u-2", ops2); err != nil {
		t.Fatalf("P2: %v", err)
	}
	// Crossed scopes: requestA's input with runB conflicts.
	if _, err := save("first prompt", "r-1", "u-2", ops); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("crossed scopes: got %v, want idempotency_conflict", err)
	}
	// A new request ID with an already used run conflicts instead of
	// returning the old proposal under the new ID.
	if _, err := save("first prompt", "r-3", "u-1", ops); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("new request used run: got %v, want idempotency_conflict", err)
	}
	// The exact origin replays, even with different operations: the
	// identity is the creator request, not the model output.
	replayed, err := save("first prompt", "r-1", "u-1", ops2)
	if err != nil || replayed.ID != p1.ID {
		t.Fatalf("exact origin replay: %+v err %v, want %s", replayed, err, p1.ID)
	}
}

// TestServiceConcurrentIdenticalProposalSaves pins the origin
// lookup's single-snapshot behavior: N identical concurrent saves
// create exactly one durable proposal and every caller succeeds or
// replays it. Two separate origin reads could straddle a concurrent
// commit and falsely report idempotency_conflict; one query cannot.
func TestServiceConcurrentIdenticalProposalSaves(t *testing.T) {
	ctx := context.Background()
	for iter := 0; iter < 5; iter++ {
		svc := testService(t)
		w, rev, err := svc.CreateWork(ctx, work.CreateWorkInput{
			RequestID: "req-concurrent-create", Title: "T", CharacterName: "A", CharacterPersona: "P", OpeningText: "Hi.",
		})
		if err != nil {
			t.Fatal(err)
		}
		save := func() (*work.Proposal, error) {
			ops := []work.Operation{{Op: work.OpSetTitle, Title: "same title"}}
			base, err := svc.Revision(ctx, w.ID, rev.ID)
			if err != nil {
				t.Fatal(err)
			}
			cand, err := work.ApplyBatch(base.Definition, ops, nil)
			if err != nil {
				t.Fatal(err)
			}
			return svc.SaveProposal(ctx, work.SaveProposalInput{
				WorkID: w.ID, BaseRevisionID: rev.ID, Operations: ops, Candidate: cand,
				CreatorInput: "same prompt", SourceSessionID: "sess-5", SourceRunID: "u-5", RequestID: "r-5",
			})
		}
		const n = 32
		var wg sync.WaitGroup
		ids := make([]string, n)
		errs := make([]error, n)
		start := make(chan struct{})
		for i := range n {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				p, err := save()
				if err == nil {
					ids[i] = p.ID
				}
				errs[i] = err
			}(i)
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("iter %d racer %d: %v, want a replay of the one proposal", iter, i, err)
			}
		}
		for i := 1; i < n; i++ {
			if ids[i] != ids[0] {
				t.Fatalf("iter %d: racer %d got proposal %s, want %s", iter, i, ids[i], ids[0])
			}
		}
		props, _, err := svc.ListProposals(ctx, w.ID, work.ProposalStatus(""), 10, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(props) != 1 {
			t.Fatalf("iter %d: proposals = %d, want 1", iter, len(props))
		}
	}
}

// TestServiceManualReplayNumericLiteral pins the fingerprint literal
// contract at the service boundary: the same manual operation batch
// replays, while the same values written with a different numeric
// literal form conflict instead of replaying.
func TestServiceManualReplayNumericLiteral(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	w, rev, err := svc.CreateWork(ctx, work.CreateWorkInput{
		RequestID: "req-literal-create", Title: "T", CharacterName: "A", CharacterPersona: "P", OpeningText: "Hi.",
	})
	if err != nil {
		t.Fatal(err)
	}
	variableOp := func(literal string) []work.Operation {
		return []work.Operation{{Op: work.OpUpsertVariable, ID: "score",
			Variable: &work.Variable{Type: work.VarInteger, Default: json.RawMessage(literal)}}}
	}
	ops := variableOp("100")
	saved, err := svc.SaveManual(ctx, work.SaveManualInput{
		WorkID: w.ID, BaseRevisionID: rev.ID, Operations: ops, RequestID: "req-literal-save",
	})
	if err != nil {
		t.Fatalf("save manual: %v", err)
	}
	// Identical bytes replay to the same revision.
	replayed, err := svc.SaveManual(ctx, work.SaveManualInput{
		WorkID: w.ID, BaseRevisionID: rev.ID, Operations: variableOp("100"), RequestID: "req-literal-save",
	})
	if err != nil || replayed.ID != saved.ID {
		t.Fatalf("identical retry: %+v err %v, want %s", replayed, err, saved.ID)
	}
	// The same value as 1e2 is a different literal form, so the
	// same request ID conflicts instead of replaying.
	if _, err := svc.SaveManual(ctx, work.SaveManualInput{
		WorkID: w.ID, BaseRevisionID: rev.ID, Operations: variableOp("1e2"), RequestID: "req-literal-save",
	}); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("1e2 retry: got %v, want idempotency_conflict", err)
	}
}
