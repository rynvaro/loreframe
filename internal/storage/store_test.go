package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/work"
)

func testCatalog(t *testing.T) *assets.Catalog {
	t.Helper()
	cat, err := assets.Load(filepath.Join("..", "..", "assets", "catalog.json"))
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	return cat
}

func openTestStore(t *testing.T, opts ...Option) *Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(context.Background(), path, append([]Option{WithCatalog(testCatalog(t))}, opts...)...)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// baseDefinition loads the Quiet Bookshop fixture as a validated base.
func baseDefinition(t *testing.T) *work.WorkDefinition {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "works", "quiet-bookshop", "work.json"))
	if err != nil {
		t.Fatal(err)
	}
	def, err := work.DecodeAndValidate(data, testCatalog(t))
	if err != nil {
		t.Fatalf("decode base fixture: %v", err)
	}
	return def
}

func titleOps(title string) []work.Operation {
	return []work.Operation{{Op: work.OpSetTitle, Title: title}}
}

func mustCreate(t *testing.T, s *Store, reqID string) (*work.Work, *work.Revision) {
	t.Helper()
	def := baseDefinition(t)
	hash := ""
	if reqID != "" {
		h, err := work.Fingerprint(mustJSON(t, map[string]any{"kind": "create", "title": def.Title}))
		if err != nil {
			t.Fatal(err)
		}
		hash = h
	}
	w, r, err := s.CreateWork(context.Background(), work.CreateWorkRequest{Definition: def, RequestID: reqID, RequestHash: hash})
	if err != nil {
		t.Fatalf("create work: %v", err)
	}
	return w, r
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func mustSave(t *testing.T, s *Store, workID, baseID, reqID string, ops []work.Operation) *work.Revision {
	t.Helper()
	base, err := s.Revision(context.Background(), workID, baseID)
	if err != nil {
		t.Fatalf("read base: %v", err)
	}
	cand, err := work.ApplyBatch(base.Definition, ops, testCatalog(t))
	if err != nil {
		t.Fatalf("apply batch: %v", err)
	}
	hash := ""
	if reqID != "" {
		h, err := fingerprintSave(baseID, ops)
		if err != nil {
			t.Fatal(err)
		}
		hash = h
	}
	rev, err := s.CommitRevision(context.Background(), work.CommitRevisionRequest{
		WorkID: workID, BaseRevisionID: baseID, Definition: cand,
		Source: work.ChangeSourceManual, RequestID: reqID, RequestHash: hash,
	})
	if err != nil {
		t.Fatalf("commit revision: %v", err)
	}
	return rev
}

func fingerprintSave(baseID string, ops []work.Operation) (string, error) {
	data, err := json.Marshal(struct {
		Kind           string           `json:"kind"`
		BaseRevisionID string           `json:"baseRevisionId"`
		Operations     []work.Operation `json:"operations"`
	}{"manual", baseID, ops})
	if err != nil {
		return "", err
	}
	return work.Fingerprint(data)
}

// fingerprintProposal computes the service fingerprint for a creator
// proposal request through the shared typed function.
func fingerprintProposal(workID, baseID, input string, sel *work.CreatorSelection) (string, error) {
	return work.CreatorProposalFingerprint(workID, baseID, input, sel)
}

// mustProposal builds a validated proposal input from a base revision
// and saves it through the store.
func mustProposal(t *testing.T, s *Store, workID, baseID, sessionID, runID, reqID, input string, ops []work.Operation) *work.Proposal {
	t.Helper()
	base, err := s.Revision(context.Background(), workID, baseID)
	if err != nil {
		t.Fatalf("read base: %v", err)
	}
	cand, err := work.ApplyBatch(base.Definition, ops, testCatalog(t))
	if err != nil {
		t.Fatalf("apply batch: %v", err)
	}
	diff, err := work.ComputeDiff(base.Definition, cand)
	if err != nil {
		t.Fatalf("compute diff: %v", err)
	}
	hash, err := fingerprintProposal(workID, baseID, input, nil)
	if err != nil {
		t.Fatal(err)
	}
	prop, err := s.SaveProposal(context.Background(), work.SaveProposalRequest{
		WorkID: workID, BaseRevisionID: baseID, Candidate: cand, Operations: ops,
		Diff: diff, Validation: &work.ValidationReport{Valid: true},
		SourceSessionID: sessionID, SourceRunID: runID, RequestID: reqID, RequestHash: hash,
	})
	if err != nil {
		t.Fatalf("save proposal: %v", err)
	}
	return prop
}

func repoCode(t *testing.T, err error) string {
	t.Helper()
	var re *work.RepositoryError
	if !errors.As(err, &re) {
		t.Fatalf("want RepositoryError, got %T (%v)", err, err)
	}
	return re.Code
}

func countRows(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	return n
}

// TestMigrateFreshAndIdempotent opens a fresh database, checks the
// schema version and tables, and reopens it without changes.
func TestMigrateFreshAndIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("open fresh: %v", err)
	}
	var version string
	if err := s.DB().QueryRow("SELECT value FROM schema_meta WHERE key = 'version'").Scan(&version); err != nil {
		t.Fatalf("schema version: %v", err)
	}
	if version != "6" {
		t.Fatalf("schema version = %q, want 6", version)
	}
	for _, table := range []string{"works", "work_revisions", "change_proposals"} {
		if countRows(t, s.DB(), "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table) != 1 {
			t.Fatalf("table %s missing", table)
		}
	}
	_ = s.Close()
	if _, err := Open(context.Background(), path); err != nil {
		t.Fatalf("reopen migrated database: %v", err)
	}
}

func TestMigrationPreservesSharedAssetAndOperation(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"001_init.sql", "002_asset_library.sql"} {
		script, err := migrationFS.ReadFile("migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(script)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO schema_meta(key,value) VALUES('version','2');
		INSERT INTO library_assets(catalog_id,metadata_json,image) VALUES('asset_legacy','{}',x'0102');
		INSERT INTO library_operations(request_id,kind,fingerprint,catalog_id) VALUES('legacy','upload','original','asset_legacy');`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var owner, origin sql.NullString
	var rgba, fingerprint string
	if err := store.DB().QueryRow(`SELECT owner_work_id, origin_work_id, hex(image), fingerprint FROM library_assets
		JOIN library_operations USING(catalog_id) WHERE request_id='legacy'`).Scan(&owner, &origin, &rgba, &fingerprint); err != nil {
		t.Fatal(err)
	}
	if owner.Valid || origin.Valid || rgba != "0102" || fingerprint != "original" {
		t.Fatalf("migration changed legacy Shared asset or replay identity")
	}
}

// TestMigrateNewerSchemaFails (S-13) verifies that a database with a
// newer schema version fails startup clearly.
func TestMigrateNewerSchemaFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(context.Background(), path, WithCatalog(testCatalog(t)))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	_ = s.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("UPDATE schema_meta SET value = '99' WHERE key = 'version'"); err != nil {
		t.Fatalf("bump version: %v", err)
	}
	if _, err := Open(context.Background(), path); err == nil {
		t.Fatal("open with schema version 99 returned nil, want an error")
	} else if !strings.Contains(err.Error(), "newer") {
		t.Fatalf("error %v does not mention a newer schema", err)
	}
}

// TestCreateWorkAtomic (S-01) covers atomic creation, replay and
// fingerprint conflict.
func TestCreateWorkAtomic(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	w, r, err := s.CreateWork(ctx, work.CreateWorkRequest{Definition: baseDefinition(t), RequestID: "req-1", RequestHash: "hash-1"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if w.HeadRevisionID != r.ID {
		t.Fatalf("head = %q, want revision %q", w.HeadRevisionID, r.ID)
	}
	if r.ParentRevisionID != "" || r.Source != work.ChangeSourceCreate {
		t.Fatalf("initial revision = %+v, want no parent and source create", r)
	}
	// Identical replay returns the original identities.
	w2, r2, err := s.CreateWork(ctx, work.CreateWorkRequest{Definition: baseDefinition(t), RequestID: "req-1", RequestHash: "hash-1"})
	if err != nil {
		t.Fatalf("replay create: %v", err)
	}
	if w2.ID != w.ID || r2.ID != r.ID {
		t.Fatalf("replay returned %s/%s, want %s/%s", w2.ID, r2.ID, w.ID, r.ID)
	}
	// Same request ID, different fingerprint conflicts.
	if _, _, err := s.CreateWork(ctx, work.CreateWorkRequest{Definition: baseDefinition(t), RequestID: "req-1", RequestHash: "hash-2"}); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("mismatched replay: got %v, want idempotency_conflict", err)
	}
	// Only one work exists: the conflict created nothing.
	if n := countRows(t, s.DB(), "SELECT COUNT(*) FROM works"); n != 1 {
		t.Fatalf("works = %d, want 1", n)
	}
}

// TestRestartSurvives (S-02) covers close + reopen: saved work,
// revision history and pending proposals remain.
func TestRestartSurvives(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(ctx, path, WithCatalog(testCatalog(t)))
	if err != nil {
		t.Fatal(err)
	}
	w, r1 := mustCreate(t, s, "req-create")
	r2 := mustSave(t, s, w.ID, r1.ID, "req-save", titleOps("Renamed"))
	prop := mustProposal(t, s, w.ID, r2.ID, "sess-1", "run-1", "req-prop", "Rename the title", titleOps("Proposed"))
	_ = s.Close()

	s2, err := Open(ctx, path, WithCatalog(testCatalog(t)))
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	got, err := s2.Work(ctx, w.ID)
	if err != nil || got.HeadRevisionID != r2.ID {
		t.Fatalf("work after restart = %+v err %v, want head %s", got, err, r2.ID)
	}
	if _, err := s2.Revision(ctx, w.ID, r1.ID); err != nil {
		t.Fatalf("initial revision after restart: %v", err)
	}
	gotProp, err := s2.Proposal(ctx, prop.ID)
	if err != nil || gotProp.Status != work.ProposalPending {
		t.Fatalf("proposal after restart = %+v err %v, want pending", gotProp, err)
	}
	revs, next, err := s2.ListRevisions(ctx, w.ID, 10, "")
	if err != nil || len(revs) != 2 || next != "" {
		t.Fatalf("revisions after restart = %d next %q err %v, want 2 and no next page", len(revs), next, err)
	}
}

// TestRevisionByID covers the global-ID revision read: it returns
// the exact revision with its owning work, and revision_not_found
// for an unknown ID or invalid_input for an empty ID.
func TestRevisionByID(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	w, r1 := mustCreate(t, s, "req-create")
	got, err := s.RevisionByID(ctx, r1.ID)
	if err != nil {
		t.Fatalf("RevisionByID: %v", err)
	}
	if got.ID != r1.ID || got.WorkID != w.ID || got.Definition.Title != r1.Definition.Title {
		t.Fatalf("RevisionByID = %+v, want revision %s of work %s", got, r1.ID, w.ID)
	}
	if _, err := s.RevisionByID(ctx, "rev-missing"); repoCode(t, err) != work.CodeRevisionNotFound {
		t.Fatalf("RevisionByID missing = %v, want revision_not_found", err)
	}
	if _, err := s.RevisionByID(ctx, ""); repoCode(t, err) != work.CodeInvalidInput {
		t.Fatalf("RevisionByID empty = %v, want invalid_input", err)
	}
}

// TestRevisionImmutable (S-03) verifies the triggers abort UPDATE and
// DELETE on historical snapshots and that old snapshots stay
// independently readable after later saves.
func TestRevisionImmutable(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	w, r1 := mustCreate(t, s, "req-create")
	r2 := mustSave(t, s, w.ID, r1.ID, "req-save", titleOps("Second"))
	if _, err := s.DB().Exec("UPDATE work_revisions SET definition_json = '{}' WHERE id = ?", r1.ID); err == nil {
		t.Fatal("UPDATE on work_revisions succeeded, want the trigger to abort it")
	}
	if _, err := s.DB().Exec("DELETE FROM work_revisions WHERE id = ?", r1.ID); err == nil {
		t.Fatal("DELETE on work_revisions succeeded, want the trigger to abort it")
	}
	old, err := s.Revision(ctx, w.ID, r1.ID)
	if err != nil || old.Definition.Title != baseDefinition(t).Title {
		t.Fatalf("old revision after later save = %+v err %v", old, err)
	}
	if _, err := s.Revision(ctx, w.ID, r2.ID); err != nil {
		t.Fatalf("head revision unreadable: %v", err)
	}
}

// TestCrossWorkFK (S-04) verifies foreign keys and CHECK constraints
// reject cross-work references and invalid states.
func TestCrossWorkFK(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	w1, r1 := mustCreate(t, s, "req-1")
	w2, _ := mustCreate(t, s, "req-2")
	db := s.DB()
	defJSON, _ := json.Marshal(baseDefinition(t))
	// Cross-work parent.
	if _, err := db.Exec("INSERT INTO work_revisions (id, work_id, parent_revision_id, definition_json, change_source, created_at) VALUES ('rev_x', ?, ?, ?, 'manual', 1)",
		w2.ID, r1.ID, defJSON); err == nil {
		t.Fatal("cross-work parent insert succeeded, want a foreign key failure")
	}
	// Cross-work proposal base.
	if _, err := db.Exec("INSERT INTO change_proposals (id, work_id, base_revision_id, candidate_json, operations_json, diff_json, validation_json, status, source_session_id, source_run_id, request_id, request_hash, created_at) VALUES ('prop_x', ?, ?, ?, '[]', '{}', '{}', 'pending', 's', 'r', 'q', 'h', 1)",
		w2.ID, r1.ID, defJSON); err == nil {
		t.Fatal("cross-work proposal base insert succeeded, want a foreign key failure")
	}
	// Invalid proposal status.
	if _, err := db.Exec("INSERT INTO change_proposals (id, work_id, base_revision_id, candidate_json, operations_json, diff_json, validation_json, status, source_session_id, source_run_id, request_id, request_hash, created_at) VALUES ('prop_y', ?, ?, ?, '[]', '{}', '{}', 'bogus', 's', 'r', 'q', 'h', 1)",
		w1.ID, r1.ID, defJSON); err == nil {
		t.Fatal("bogus proposal status insert succeeded, want a CHECK failure")
	}
	// Applied without an applied revision.
	if _, err := db.Exec("INSERT INTO change_proposals (id, work_id, base_revision_id, candidate_json, operations_json, diff_json, validation_json, status, source_session_id, source_run_id, request_id, request_hash, created_at) VALUES ('prop_z', ?, ?, ?, '[]', '{}', '{}', 'applied', 's', 'r', 'q', 'h', 1)",
		w1.ID, r1.ID, defJSON); err == nil {
		t.Fatal("applied proposal without applied_revision_id succeeded, want a CHECK failure")
	}
	// Resolved timestamp on a pending proposal.
	if _, err := db.Exec("INSERT INTO change_proposals (id, work_id, base_revision_id, candidate_json, operations_json, diff_json, validation_json, status, source_session_id, source_run_id, request_id, request_hash, created_at, resolved_at) VALUES ('prop_w', ?, ?, ?, '[]', '{}', '{}', 'pending', 's', 'r', 'q', 'h', 1, 1)",
		w1.ID, r1.ID, defJSON); err == nil {
		t.Fatal("pending proposal with resolved_at succeeded, want a CHECK failure")
	}
	// Manual revision with a NULL parent.
	if _, err := db.Exec("INSERT INTO work_revisions (id, work_id, parent_revision_id, definition_json, change_source, created_at) VALUES ('rev_y', ?, NULL, ?, 'manual', 1)",
		w1.ID, defJSON); err == nil {
		t.Fatal("manual revision with NULL parent succeeded, want a CHECK failure")
	}
	// Head pointing at a missing revision.
	if _, err := db.Exec("UPDATE works SET head_revision_id = 'rev_missing' WHERE id = ?", w1.ID); err == nil {
		t.Fatal("head update to a missing revision succeeded, want a foreign key failure")
	}
	// Repository-level cross-work base: commit with another work's base
	// reads as not found, not as a stale head.
	if _, err := s.CommitRevision(ctx, work.CommitRevisionRequest{WorkID: w2.ID, BaseRevisionID: r1.ID, Definition: baseDefinition(t), Source: work.ChangeSourceManual}); repoCode(t, err) != work.CodeRevisionNotFound {
		t.Fatalf("cross-work base commit: got %v, want revision_not_found", err)
	}
	// A base that does not exist at all is also not found.
	if _, err := s.CommitRevision(ctx, work.CommitRevisionRequest{WorkID: w1.ID, BaseRevisionID: "rev_missing", Definition: baseDefinition(t), Source: work.ChangeSourceManual}); repoCode(t, err) != work.CodeRevisionNotFound {
		t.Fatalf("missing base commit: got %v, want revision_not_found", err)
	}
}

// TestConcurrentCommitsOneWinner (S-05) runs concurrent expected-head
// commits: exactly one wins and the rest are stale_revision, never a
// lock error.
func TestConcurrentCommitsOneWinner(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	w, r1 := mustCreate(t, s, "req-create")
	const racers = 8
	var wg sync.WaitGroup
	results := make(chan error, racers)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			base, err := s.Revision(ctx, w.ID, r1.ID)
			if err != nil {
				results <- err
				return
			}
			cand, err := work.ApplyBatch(base.Definition, titleOps(fmt.Sprintf("Racer %d", i)), testCatalog(t))
			if err != nil {
				results <- err
				return
			}
			_, err = s.CommitRevision(ctx, work.CommitRevisionRequest{
				WorkID: w.ID, BaseRevisionID: r1.ID, Definition: cand, Source: work.ChangeSourceManual,
			})
			results <- err
		}(i)
	}
	wg.Wait()
	close(results)
	wins, stale := 0, 0
	for err := range results {
		switch {
		case err == nil:
			wins++
		case repoCode(t, err) == work.CodeStaleRevision:
			stale++
		default:
			t.Fatalf("unexpected commit error: %v", err)
		}
	}
	if wins != 1 || stale != racers-1 {
		t.Fatalf("wins = %d stale = %d, want 1 winner and %d stale", wins, stale, racers-1)
	}
	if n := countRows(t, s.DB(), "SELECT COUNT(*) FROM work_revisions WHERE work_id = ?", w.ID); n != 2 {
		t.Fatalf("revisions = %d, want 2", n)
	}
}

// TestLockContentionIsStorageError verifies that SQLite lock
// contention surfaces as storage_failed, not stale_revision.
func TestLockContentionIsStorageError(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(ctx, path, WithCatalog(testCatalog(t)), WithBusyTimeout(50*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	w, r1 := mustCreate(t, s, "req-create")
	base, err := s.Revision(ctx, w.ID, r1.ID)
	if err != nil {
		t.Fatalf("read base: %v", err)
	}
	cand, err := work.ApplyBatch(base.Definition, titleOps("Locked"), testCatalog(t))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	raw.SetMaxOpenConns(1)
	conn, err := raw.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN EXCLUSIVE"); err != nil {
		t.Fatalf("exclusive lock: %v", err)
	}
	defer conn.ExecContext(ctx, "ROLLBACK")
	_, err = s.CommitRevision(ctx, work.CommitRevisionRequest{
		WorkID: w.ID, BaseRevisionID: r1.ID, Definition: cand, Source: work.ChangeSourceManual,
	})
	if repoCode(t, err) != work.CodeStorageFailed {
		t.Fatalf("commit under exclusive lock: got %v, want storage_failed", err)
	}
}

// TestApplyRejectAtomic (S-06) covers atomic apply/reject, concurrent
// approval vs rejection, stale conflict and applied replay.
func TestApplyRejectAtomic(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	w, r1 := mustCreate(t, s, "req-create")
	prop := mustProposal(t, s, w.ID, r1.ID, "sess-1", "run-1", "req-prop", "Rename the title", titleOps("Proposed"))

	// Concurrent apply and reject: exactly one wins.
	var wg sync.WaitGroup
	applyErr := make(chan error, 1)
	rejectErr := make(chan error, 1)
	wg.Add(2)
	go func() { defer wg.Done(); _, _, err := s.ApplyProposal(ctx, prop.ID); applyErr <- err }()
	go func() { defer wg.Done(); _, err := s.RejectProposal(ctx, prop.ID); rejectErr <- err }()
	wg.Wait()
	close(applyErr)
	close(rejectErr)
	aErr, rErr := <-applyErr, <-rejectErr
	wins := 0
	for _, err := range []error{aErr, rErr} {
		if err == nil {
			wins++
		} else if repoCode(t, err) != work.CodeProposalTerminal {
			t.Fatalf("loser error: got %v, want proposal_terminal", err)
		}
	}
	if wins != 1 {
		t.Fatalf("apply/reject race: %d winners, want exactly 1", wins)
	}
	final, err := s.Proposal(ctx, prop.ID)
	if err != nil || !final.IsTerminal() {
		t.Fatalf("proposal after race = %+v err %v, want a terminal status", final, err)
	}

	// Stale apply: proposal based on r1 while the head is now r2.
	w2, r1b := mustCreate(t, s, "req-create-2")
	r2 := mustSave(t, s, w2.ID, r1b.ID, "req-save-2", titleOps("Head moved"))
	stale := mustProposal(t, s, w2.ID, r1b.ID, "sess-2", "run-2", "req-prop-2", "Rename the title", titleOps("Stale"))
	_, _, err = s.ApplyProposal(ctx, stale.ID)
	if repoCode(t, err) != work.CodeStaleRevision {
		t.Fatalf("stale apply: got %v, want stale_revision", err)
	}
	var re *work.RepositoryError
	errors.As(err, &re)
	if re.ProposalStatus != string(work.ProposalConflicted) || re.CurrentHeadRevision != r2.ID {
		t.Fatalf("stale error context = %+v, want conflicted at head %s", re, r2.ID)
	}
	after, err := s.Proposal(ctx, stale.ID)
	if err != nil || after.Status != work.ProposalConflicted || after.ResolvedAt.IsZero() {
		t.Fatalf("stale proposal = %+v err %v, want conflicted with resolved_at", after, err)
	}
	if n := countRows(t, s.DB(), "SELECT COUNT(*) FROM work_revisions WHERE work_id = ?", w2.ID); n != 2 {
		t.Fatalf("revisions after stale apply = %d, want 2 (no new revision)", n)
	}
	// Re-applying a conflicted proposal conflicts; rejecting it too.
	if _, _, err := s.ApplyProposal(ctx, stale.ID); repoCode(t, err) != work.CodeProposalTerminal {
		t.Fatalf("re-apply conflicted: got %v, want proposal_terminal", err)
	}
	if _, err := s.RejectProposal(ctx, stale.ID); repoCode(t, err) != work.CodeProposalTerminal {
		t.Fatalf("reject conflicted: got %v, want proposal_terminal", err)
	}

	// Applied replay returns the original revision even after the
	// head advances.
	w3, r1c := mustCreate(t, s, "req-create-3")
	applied := mustProposal(t, s, w3.ID, r1c.ID, "sess-3", "run-3", "req-prop-3", "Rename the title", titleOps("Applied"))
	p1, rev1, err := s.ApplyProposal(ctx, applied.ID)
	if err != nil || p1.Status != work.ProposalApplied || rev1 == nil {
		t.Fatalf("apply: prop %+v rev %+v err %v", p1, rev1, err)
	}
	if rev1.ParentRevisionID != r1c.ID || rev1.Source != work.ChangeSourceAI {
		t.Fatalf("applied revision = %+v, want parent %s source ai", rev1, r1c.ID)
	}
	mustSave(t, s, w3.ID, rev1.ID, "req-save-3", titleOps("Head advanced"))
	p2, rev2, err := s.ApplyProposal(ctx, applied.ID)
	if err != nil || rev2.ID != rev1.ID || p2.Status != work.ProposalApplied {
		t.Fatalf("applied replay: prop %+v rev %+v err %v, want revision %s", p2, rev2, err, rev1.ID)
	}
	if n := countRows(t, s.DB(), "SELECT COUNT(*) FROM work_revisions WHERE work_id = ?", w3.ID); n != 3 {
		t.Fatalf("revisions after applied replay = %d, want 3", n)
	}
}

// TestRejectIdempotent covers repeated rejection and rejection of a
// missing proposal.
func TestRejectIdempotent(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	w, r1 := mustCreate(t, s, "req-create")
	prop := mustProposal(t, s, w.ID, r1.ID, "sess-1", "run-1", "req-prop", "Rename the title", titleOps("Nope"))
	p1, err := s.RejectProposal(ctx, prop.ID)
	if err != nil || p1.Status != work.ProposalRejected {
		t.Fatalf("reject: %+v err %v", p1, err)
	}
	p2, err := s.RejectProposal(ctx, prop.ID)
	if err != nil || p2.Status != work.ProposalRejected || !p2.ResolvedAt.Equal(p1.ResolvedAt) {
		t.Fatalf("repeated reject: %+v err %v, want the same rejected proposal", p2, err)
	}
	if _, err := s.RejectProposal(ctx, "prop_missing"); repoCode(t, err) != work.CodeProposalNotFound {
		t.Fatalf("reject missing: got %v, want proposal_not_found", err)
	}
	if _, _, err := s.ApplyProposal(ctx, prop.ID); repoCode(t, err) != work.CodeProposalTerminal {
		t.Fatalf("apply rejected: got %v, want proposal_terminal", err)
	}
}

// TestDuplicateReplay (S-07) covers duplicate save/restore/apply and
// mismatched-ID conflicts, plus duplicate proposal save by both
// uniqueness scopes.
func TestDuplicateReplay(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	w, r1 := mustCreate(t, s, "req-create")

	// Duplicate manual save: same request, same ops -> same revision.
	rev1 := mustSave(t, s, w.ID, r1.ID, "req-save", titleOps("Saved"))
	rev1b := mustSave(t, s, w.ID, r1.ID, "req-save", titleOps("Saved"))
	if rev1b.ID != rev1.ID {
		t.Fatalf("duplicate save returned %s, want %s", rev1b.ID, rev1.ID)
	}
	// Same request ID, different ops -> conflict.
	base, _ := s.Revision(ctx, w.ID, r1.ID)
	cand, _ := work.ApplyBatch(base.Definition, titleOps("Different"), testCatalog(t))
	hash, _ := fingerprintSave(r1.ID, titleOps("Different"))
	if _, err := s.CommitRevision(ctx, work.CommitRevisionRequest{WorkID: w.ID, BaseRevisionID: r1.ID, Definition: cand, Source: work.ChangeSourceManual, RequestID: "req-save", RequestHash: hash}); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("mismatched save replay: got %v, want idempotency_conflict", err)
	}

	// Duplicate restore: same request, same source -> same revision.
	restored := mustRestore(t, s, w.ID, rev1.ID, r1.ID, "req-restore")
	restored2 := mustRestore(t, s, w.ID, rev1.ID, r1.ID, "req-restore")
	if restored2.ID != restored.ID {
		t.Fatalf("duplicate restore returned %s, want %s", restored2.ID, restored.ID)
	}
	// Restore with a different source under the same request conflicts.
	if _, err := s.CommitRevision(ctx, work.CommitRevisionRequest{WorkID: w.ID, BaseRevisionID: rev1.ID, Definition: baseDefinition(t), Source: work.ChangeSourceRestore, RequestID: "req-restore", RequestHash: "other-hash"}); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("mismatched restore replay: got %v, want idempotency_conflict", err)
	}

	// Duplicate proposal save by (session, request).
	prop := mustProposal(t, s, w.ID, restored.ID, "sess-9", "run-9", "req-prop-9", "Set the title to P", titleOps("P"))
	prop2 := mustProposal(t, s, w.ID, restored.ID, "sess-9", "run-9", "req-prop-9", "Set the title to P", titleOps("P"))
	if prop2.ID != prop.ID {
		t.Fatalf("duplicate proposal save returned %s, want %s", prop2.ID, prop.ID)
	}
	// Same (session, request), different content -> conflict.
	if _, err := s.SaveProposal(ctx, proposalInput(t, s, w.ID, restored.ID, "sess-9", "run-9", "req-prop-9", "Set the title to Other", titleOps("Other"))); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("mismatched proposal replay: got %v, want idempotency_conflict", err)
	}
	// Same (session, run), different request, same content -> a
	// partial origin match conflicts: a replay requires the exact
	// origin, and returning the old proposal under a new request ID
	// would break a later lookup of that request after restart.
	if _, err := s.SaveProposal(ctx, proposalInput(t, s, w.ID, restored.ID, "sess-9", "run-9", "req-prop-9b", "Set the title to P", titleOps("P"))); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("same-run new-request save: got %v, want idempotency_conflict", err)
	}
	// Same (session, run), different request, different content ->
	// conflict.
	if _, err := s.SaveProposal(ctx, proposalInput(t, s, w.ID, restored.ID, "sess-9", "run-9", "req-prop-9c", "Set the title to Other", titleOps("Other"))); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("same-run different-content save: got %v, want idempotency_conflict", err)
	}
	// Same (session, request) under a new run with the same content
	// also conflicts: the request ID was already used with a
	// different run.
	if _, err := s.SaveProposal(ctx, proposalInput(t, s, w.ID, restored.ID, "sess-9", "run-9x", "req-prop-9", "Set the title to P", titleOps("P"))); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("same-request new-run save: got %v, want idempotency_conflict", err)
	}
	// Mismatched scopes: the request key points at one proposal and
	// the run key at another. Both are looked up before deciding, so
	// this conflicts instead of replaying whichever was found first.
	other := mustProposal(t, s, w.ID, restored.ID, "sess-9", "run-9y", "req-prop-9y", "Set the title to Other", titleOps("Other"))
	if other.ID == prop.ID {
		t.Fatal("second proposal unexpectedly reused the first ID")
	}
	if _, err := s.SaveProposal(ctx, proposalInput(t, s, w.ID, restored.ID, "sess-9", "run-9y", "req-prop-9", "Set the title to P", titleOps("P"))); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("mismatched-scopes save: got %v, want idempotency_conflict", err)
	}
}

// TestProposalByOrigin verifies the authoritative origin lookup:
// only the exact (session, request, run) origin with a matching
// fingerprint replays; any partial or crossed match conflicts.
func TestProposalByOrigin(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	w, r1 := mustCreate(t, s, "req-origin-create")
	prop := mustProposal(t, s, w.ID, r1.ID, "sess-o", "run-o", "req-o", "Rename the title", titleOps("B"))
	hash, err := fingerprintProposal(w.ID, r1.ID, "Rename the title", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Exact origin replays.
	got, err := s.ProposalByOrigin(ctx, "sess-o", "req-o", "run-o", hash)
	if err != nil || got.ID != prop.ID {
		t.Fatalf("exact origin: %+v err %v, want %s", got, err, prop.ID)
	}
	// Same request, different run: conflict.
	if _, err := s.ProposalByOrigin(ctx, "sess-o", "req-o", "run-other", hash); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("same-request new-run lookup: got %v, want idempotency_conflict", err)
	}
	// New request, same run: conflict.
	if _, err := s.ProposalByOrigin(ctx, "sess-o", "req-other", "run-o", hash); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("new-request same-run lookup: got %v, want idempotency_conflict", err)
	}
	// Crossed scopes: request of one proposal, run of another.
	other := mustProposal(t, s, w.ID, r1.ID, "sess-o", "run-o2", "req-o2", "Other title", titleOps("Other"))
	if other.ID == prop.ID {
		t.Fatal("second proposal unexpectedly reused the first ID")
	}
	if _, err := s.ProposalByOrigin(ctx, "sess-o", "req-o", "run-o2", hash); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("crossed scopes lookup: got %v, want idempotency_conflict", err)
	}
	// Different content under the exact origin: conflict.
	otherHash, err := fingerprintProposal(w.ID, r1.ID, "Different input", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProposalByOrigin(ctx, "sess-o", "req-o", "run-o", otherHash); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("mismatched content lookup: got %v, want idempotency_conflict", err)
	}
	// Unknown origin: not found.
	if _, err := s.ProposalByOrigin(ctx, "sess-o", "req-missing", "run-missing", hash); repoCode(t, err) != work.CodeProposalNotFound {
		t.Fatalf("unknown origin lookup: got %v, want proposal_not_found", err)
	}
}

// TestProposalCorruptRead verifies stored proposal evidence is
// integrity-checked on read: a corrupt diff or validation report in
// an existing row fails with storage_failed instead of being served
// as review evidence, both for single reads and lists, and after
// reopen.
func TestProposalCorruptRead(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "corrupt.db")
	s, err := Open(ctx, path, WithCatalog(testCatalog(t)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	w, r1 := mustCreate(t, s, "req-corrupt-create")
	prop := mustProposal(t, s, w.ID, r1.ID, "sess-c", "run-c", "req-c-ok", "Rename the title", titleOps("B"))
	corrupt := func(diff, val string) {
		t.Helper()
		if _, err := s.DB().ExecContext(ctx,
			"UPDATE change_proposals SET diff_json = ?, validation_json = ? WHERE id = ?", diff, val, prop.ID); err != nil {
			t.Fatal(err)
		}
	}
	readFails := func() {
		t.Helper()
		if _, err := s.Proposal(ctx, prop.ID); repoCode(t, err) != work.CodeStorageFailed {
			t.Fatalf("corrupt proposal read: got %v, want storage_failed", err)
		}
		if _, _, err := s.ListProposals(ctx, w.ID, work.ProposalStatus(""), 10, ""); repoCode(t, err) != work.CodeStorageFailed {
			t.Fatalf("corrupt proposal list: got %v, want storage_failed", err)
		}
	}
	// Null diff with an invalid report: the original reproduction.
	corrupt("null", `{"valid":false}`)
	readFails()
	// Empty diff with a null validation report.
	corrupt("", "null")
	readFails()
	// Over-limit diff: otherwise valid content padded past the bound.
	var storedDiff string
	if err := s.DB().QueryRowContext(ctx, "SELECT diff_json FROM change_proposals WHERE id = ?", prop.ID).Scan(&storedDiff); err != nil {
		t.Fatal(err)
	}
	corrupt(storedDiff+strings.Repeat(" ", work.MaxDiffBytes), `{"valid":true}`)
	readFails()
	// Over-limit validation report.
	var storedVal string
	if err := s.DB().QueryRowContext(ctx, "SELECT validation_json FROM change_proposals WHERE id = ?", prop.ID).Scan(&storedVal); err != nil {
		t.Fatal(err)
	}
	corrupt(`{"changes":[]}`, storedVal+strings.Repeat(" ", work.MaxValidationBytes))
	readFails()
	// A valid row still reads after reopen.
	corrupt(`{"changes":[]}`, `{"valid":true}`)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(ctx, path, WithCatalog(testCatalog(t)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if got, err := s.Proposal(ctx, prop.ID); err != nil || got.ID != prop.ID {
		t.Fatalf("proposal after reopen = %+v err %v, want %s", got, err, prop.ID)
	}
}

func mustRestore(t *testing.T, s *Store, workID, baseID, sourceID, reqID string) *work.Revision {
	t.Helper()
	source, err := s.Revision(context.Background(), workID, sourceID)
	if err != nil {
		t.Fatalf("read source: %v", err)
	}
	hash := ""
	if reqID != "" {
		h, err := fingerprintRestore(baseID, sourceID)
		if err != nil {
			t.Fatal(err)
		}
		hash = h
	}
	rev, err := s.CommitRevision(context.Background(), work.CommitRevisionRequest{
		WorkID: workID, BaseRevisionID: baseID, Definition: source.Definition,
		Source: work.ChangeSourceRestore, RequestID: reqID, RequestHash: hash,
	})
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	return rev
}

func fingerprintRestore(baseID, sourceID string) (string, error) {
	data, err := json.Marshal(struct {
		Kind             string `json:"kind"`
		BaseRevisionID   string `json:"baseRevisionId"`
		SourceRevisionID string `json:"sourceRevisionId"`
	}{"restore", baseID, sourceID})
	if err != nil {
		return "", err
	}
	return work.Fingerprint(data)
}

// proposalInput builds a SaveProposalRequest for direct store calls.
func proposalInput(t *testing.T, s *Store, workID, baseID, sessionID, runID, reqID, input string, ops []work.Operation) work.SaveProposalRequest {
	t.Helper()
	base, err := s.Revision(context.Background(), workID, baseID)
	if err != nil {
		t.Fatalf("read base: %v", err)
	}
	cand, err := work.ApplyBatch(base.Definition, ops, testCatalog(t))
	if err != nil {
		t.Fatalf("apply batch: %v", err)
	}
	diff, err := work.ComputeDiff(base.Definition, cand)
	if err != nil {
		t.Fatalf("compute diff: %v", err)
	}
	hash, err := fingerprintProposal(workID, baseID, input, nil)
	if err != nil {
		t.Fatal(err)
	}
	return work.SaveProposalRequest{
		WorkID: workID, BaseRevisionID: baseID, Candidate: cand, Operations: ops,
		Diff: diff, Validation: &work.ValidationReport{Valid: true},
		SourceSessionID: sessionID, SourceRunID: runID, RequestID: reqID, RequestHash: hash,
	}
}

// TestFaultInjectionRollback (S-08) injects a failure after the
// revision insert: the transaction rolls back, the previous head stays
// playable and a later commit succeeds.
func TestFaultInjectionRollback(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	w, r1 := mustCreate(t, s, "req-create")
	base, err := s.Revision(ctx, w.ID, r1.ID)
	if err != nil {
		t.Fatal(err)
	}
	cand, err := work.ApplyBatch(base.Definition, titleOps("Doomed"), testCatalog(t))
	if err != nil {
		t.Fatal(err)
	}
	s.fault = func() error { return fmt.Errorf("injected fault") }
	_, err = s.CommitRevision(ctx, work.CommitRevisionRequest{
		WorkID: w.ID, BaseRevisionID: r1.ID, Definition: cand, Source: work.ChangeSourceManual,
	})
	if err == nil || err.Error() != "injected fault" {
		t.Fatalf("commit with injected fault: got %v, want the injected error", err)
	}
	s.fault = nil
	if n := countRows(t, s.DB(), "SELECT COUNT(*) FROM work_revisions WHERE work_id = ?", w.ID); n != 1 {
		t.Fatalf("revisions after failed commit = %d, want 1", n)
	}
	head, err := s.Work(ctx, w.ID)
	if err != nil || head.HeadRevisionID != r1.ID {
		t.Fatalf("head after failed commit = %+v err %v, want %s", head, err, r1.ID)
	}
	if _, err := s.Revision(ctx, w.ID, r1.ID); err != nil {
		t.Fatalf("previous revision unreadable after rollback: %v", err)
	}
	// The work is still playable: a later commit succeeds.
	mustSave(t, s, w.ID, r1.ID, "req-save-after", titleOps("Recovered"))

	// Same for apply: a fault after the revision insert rolls the
	// whole apply back, leaving the proposal pending.
	w2, r1b := mustCreate(t, s, "req-create-2")
	prop := mustProposal(t, s, w2.ID, r1b.ID, "sess-f", "run-f", "req-prop-f", "Rename the title", titleOps("Apply"))
	s.fault = func() error { return fmt.Errorf("injected fault") }
	if _, _, err := s.ApplyProposal(ctx, prop.ID); err == nil || err.Error() != "injected fault" {
		t.Fatalf("apply with injected fault: got %v, want the injected error", err)
	}
	s.fault = nil
	after, err := s.Proposal(ctx, prop.ID)
	if err != nil || after.Status != work.ProposalPending {
		t.Fatalf("proposal after failed apply = %+v err %v, want pending", after, err)
	}
	if n := countRows(t, s.DB(), "SELECT COUNT(*) FROM work_revisions WHERE work_id = ?", w2.ID); n != 1 {
		t.Fatalf("revisions after failed apply = %d, want 1", n)
	}
	if _, _, err := s.ApplyProposal(ctx, prop.ID); err != nil {
		t.Fatalf("apply after fault cleared: %v", err)
	}
}

// TestPagination pages through works, revisions and proposals with a
// small limit and verifies stable order, no gaps and no duplicates.
func TestPagination(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	var workIDs []string
	for i := 0; i < 5; i++ {
		w, r1 := mustCreate(t, s, fmt.Sprintf("req-create-%d", i))
		workIDs = append(workIDs, w.ID)
		mustSave(t, s, w.ID, r1.ID, fmt.Sprintf("req-save-%d", i), titleOps("Second"))
		mustProposal(t, s, w.ID, r1.ID, fmt.Sprintf("sess-%d", i), fmt.Sprintf("run-%d", i), fmt.Sprintf("req-prop-%d", i), fmt.Sprintf("proposal %d", i), titleOps("P"))
	}
	// Works, limit 2.
	var seen []string
	cursor := ""
	for {
		page, next, err := s.ListWorks(ctx, 2, cursor)
		if err != nil {
			t.Fatalf("list works: %v", err)
		}
		for _, w := range page {
			seen = append(seen, w.ID)
		}
		if next == "" {
			break
		}
		cursor = next
	}
	if fmt.Sprint(seen) != fmt.Sprint(workIDs) {
		t.Fatalf("paged works = %v, want %v", seen, workIDs)
	}
	// Revisions of the first work, limit 1.
	revs, next, err := s.ListRevisions(ctx, workIDs[0], 1, "")
	if err != nil || len(revs) != 1 || next == "" {
		t.Fatalf("first revision page = %d next %q err %v", len(revs), next, err)
	}
	revs2, next2, err := s.ListRevisions(ctx, workIDs[0], 1, next)
	if err != nil || len(revs2) != 1 || next2 != "" {
		t.Fatalf("second revision page = %d next %q err %v", len(revs2), next2, err)
	}
	if revs[0].ID == revs2[0].ID {
		t.Fatal("pagination returned the same revision twice")
	}
	// Proposals filtered by status.
	props, next, err := s.ListProposals(ctx, workIDs[0], work.ProposalPending, 10, "")
	if err != nil || len(props) != 1 || next != "" {
		t.Fatalf("pending proposals = %d next %q err %v, want 1", len(props), next, err)
	}
	applied, _, err := s.ListProposals(ctx, workIDs[0], work.ProposalApplied, 10, "")
	if err != nil || len(applied) != 0 {
		t.Fatalf("applied proposals = %d, want 0", len(applied))
	}
	// Invalid cursor.
	if _, _, err := s.ListWorks(ctx, 10, "!!!not-base64"); repoCode(t, err) != work.CodeInvalidInput {
		t.Fatalf("invalid cursor: got %v, want invalid_input", err)
	}
	// Missing work lists as not found.
	if _, _, err := s.ListRevisions(ctx, "work_missing", 10, ""); repoCode(t, err) != work.CodeWorkNotFound {
		t.Fatalf("list revisions of missing work: got %v, want work_not_found", err)
	}
}

func TestProposalNewestPagination(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	w, base := mustCreate(t, s, "proposal-order")
	var ids []string
	for i := 0; i < 4; i++ {
		key := fmt.Sprintf("order-%d", i)
		p := mustProposal(t, s, w.ID, base.ID, key, key, key, key, titleOps(key))
		ids = append(ids, p.ID)
	}
	asc, older, err := s.ListProposals(ctx, w.ID, "", 1, "")
	if err != nil || len(asc) != 1 || asc[0].ID != ids[0] || older == "" {
		t.Fatalf("default page = %v, cursor %q, err %v", asc, older, err)
	}
	newest, cursor, err := s.ListProposals(ctx, w.ID, "", 2, "", true)
	if err != nil || len(newest) != 2 || newest[0].ID != ids[3] || newest[1].ID != ids[2] || cursor == "" {
		t.Fatalf("newest page = %v, cursor %q, err %v", newest, cursor, err)
	}
	later := mustProposal(t, s, w.ID, base.ID, "later", "later", "later", "later", titleOps("Later"))
	next, end, err := s.ListProposals(ctx, w.ID, "", 2, cursor, true)
	if err != nil || len(next) != 2 || next[0].ID != ids[1] || next[1].ID != ids[0] || end != "" {
		t.Fatalf("second newest page = %v, cursor %q, err %v (new proposal %s)", next, end, err, later.ID)
	}
	if _, _, err = s.ListProposals(ctx, w.ID, "", 2, older, true); repoCode(t, err) != work.CodeInvalidInput {
		t.Fatalf("newest accepted a forward cursor: %v", err)
	}
	if _, _, err = s.ListProposals(ctx, w.ID, "", 2, cursor); repoCode(t, err) != work.CodeInvalidInput {
		t.Fatalf("default accepted a newest cursor: %v", err)
	}
}

// TestUnsupportedWorkSchema (S-13) verifies that a stored revision
// with an unsupported schema version fails clearly on read.
func TestUnsupportedWorkSchema(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	w, r1 := mustCreate(t, s, "req-create")
	bad := `{"schemaVersion":999,"title":"Bad","characters":{},"opening":{"characterId":"x","text":"x"},"entryPageId":"p","variables":{},"pages":{},"actions":{},"worldbook":{},"assets":{}}`
	if _, err := s.DB().Exec("INSERT INTO work_revisions (id, work_id, parent_revision_id, definition_json, change_source, created_at) VALUES ('rev_bad', ?, ?, ?, 'manual', 1)",
		w.ID, r1.ID, bad); err != nil {
		t.Fatalf("insert bad-schema revision: %v", err)
	}
	if _, err := s.Revision(ctx, w.ID, "rev_bad"); repoCode(t, err) != work.CodeStorageFailed {
		t.Fatalf("read bad-schema revision: got %v, want storage_failed", err)
	}
	// The work itself is still playable through its head.
	if _, err := s.Revision(ctx, w.ID, r1.ID); err != nil {
		t.Fatalf("head revision unreadable: %v", err)
	}
}

// validationCode extracts the first detail code from a
// ValidationError, failing the test otherwise.
func validationCode(t *testing.T, err error) string {
	t.Helper()
	var ve *work.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("want ValidationError, got %T (%v)", err, err)
	}
	if len(ve.Details) == 0 {
		t.Fatalf("ValidationError has no details: %v", ve)
	}
	return ve.Details[0].Code
}

// TestProposalBounds verifies the store enforces byte, count and
// strictness bounds on exactly what is persisted: a direct
// SaveProposal call cannot store an empty, oversized or malformed
// batch, an oversized diff or validation report, or an invalid
// report. A stored row is always readable after reopen.
func TestProposalBounds(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "bounds.db")
	s, err := Open(ctx, path, WithCatalog(testCatalog(t)))
	if err != nil {
		t.Fatal(err)
	}
	w, r1 := mustCreate(t, s, "req-bounds-create")
	valid := func(reqID string) work.SaveProposalRequest {
		return proposalInput(t, s, w.ID, r1.ID, "sess-b", "run-b", reqID, "Rename the title", titleOps("B"))
	}
	// Empty operations: storable before the fix, unreadable after.
	in := valid("req-b-empty")
	in.Operations = []work.Operation{}
	if _, err := s.SaveProposal(ctx, in); validationCode(t, err) != work.CodeInvalidInput {
		t.Fatalf("empty operations: got %v, want invalid_input", err)
	}
	// Oversized operations batch.
	in = valid("req-b-bigops")
	in.Operations = []work.Operation{{Op: work.OpSetTitle, Title: strings.Repeat("x", work.MaxOperationBatchBytes)}}
	if _, err := s.SaveProposal(ctx, in); validationCode(t, err) != work.CodeRequestTooLarge {
		t.Fatalf("oversized operations: got %v, want request_too_large", err)
	}
	// Malformed operations: unknown operation name.
	in = valid("req-b-badop")
	in.Operations = []work.Operation{{Op: "bogus_op"}}
	if _, err := s.SaveProposal(ctx, in); validationCode(t, err) != work.CodeInvalidInput {
		t.Fatalf("unknown operation: got %v, want invalid_input", err)
	}
	// Oversized diff.
	in = valid("req-b-bigdiff")
	in.Diff = &work.Diff{Changes: []work.ResourceChange{{
		Kind: work.KindWork, Status: work.ChangeUpdated,
		After: json.RawMessage(`"` + strings.Repeat("x", work.MaxDiffBytes) + `"`),
	}}}
	if _, err := s.SaveProposal(ctx, in); validationCode(t, err) != work.CodeDiffTooLarge {
		t.Fatalf("oversized diff: got %v, want diff_too_large", err)
	}
	// Oversized validation report.
	in = valid("req-b-bigval")
	in.Validation = &work.ValidationReport{Valid: true, Details: []work.FieldError{{
		Path: "x", Code: work.CodeInvalidInput, Message: strings.Repeat("y", work.MaxValidationBytes),
	}}}
	if _, err := s.SaveProposal(ctx, in); validationCode(t, err) != work.CodeCandidateTooLarge {
		t.Fatalf("oversized validation: got %v, want candidate_too_large", err)
	}
	// Invalid report.
	in = valid("req-b-badval")
	in.Validation = &work.ValidationReport{Valid: false}
	if _, err := s.SaveProposal(ctx, in); repoCode(t, err) != work.CodeInvalidInput {
		t.Fatalf("invalid validation: got %v, want invalid_input", err)
	}
	// None of the rejected saves left a row behind.
	if n := countRows(t, s.DB(), "SELECT COUNT(*) FROM change_proposals WHERE work_id = ?", w.ID); n != 0 {
		t.Fatalf("proposals after rejected saves = %d, want 0", n)
	}
	// A valid proposal stores and reads back after reopen.
	prop := mustProposal(t, s, w.ID, r1.ID, "sess-b", "run-b", "req-b-ok", "Rename the title", titleOps("B"))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(ctx, path, WithCatalog(testCatalog(t)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if got, err := s.Proposal(ctx, prop.ID); err != nil || got.ID != prop.ID {
		t.Fatalf("proposal after reopen = %+v err %v, want %s", got, err, prop.ID)
	}
	hash, err := fingerprintProposal(w.ID, r1.ID, "Rename the title", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.ProposalByRequest(ctx, "sess-b", "req-b-ok", hash); err != nil || got.ID != prop.ID {
		t.Fatalf("proposal by request after reopen = %+v err %v, want %s", got, err, prop.ID)
	}
}

// TestTransactionPanicRecovery proves a panic inside a transaction
// does not strand the sole DB connection: the deferred rollback
// releases it and a later operation proceeds.
func TestTransactionPanicRecovery(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	w, r1 := mustCreate(t, s, "req-panic-create")
	base, err := s.Revision(ctx, w.ID, r1.ID)
	if err != nil {
		t.Fatal(err)
	}
	cand, err := work.ApplyBatch(base.Definition, titleOps("Doomed"), testCatalog(t))
	if err != nil {
		t.Fatal(err)
	}
	s.fault = func() error { panic("injected panic") }
	panicked := false
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicked = true
			}
		}()
		_, _ = s.CommitRevision(ctx, work.CommitRevisionRequest{
			WorkID: w.ID, BaseRevisionID: r1.ID, Definition: cand, Source: work.ChangeSourceManual,
		})
	}()
	if !panicked {
		t.Fatal("commit did not panic")
	}
	s.fault = nil
	if n := countRows(t, s.DB(), "SELECT COUNT(*) FROM work_revisions WHERE work_id = ?", w.ID); n != 1 {
		t.Fatalf("revisions after panicked commit = %d, want 1", n)
	}
	// The connection is free again: a later commit proceeds instead
	// of hanging on the pool (bounded by the timeout).
	timeout, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rev, err := s.CommitRevision(timeout, work.CommitRevisionRequest{
		WorkID: w.ID, BaseRevisionID: r1.ID, Definition: cand, Source: work.ChangeSourceManual,
	})
	if err != nil {
		t.Fatalf("commit after panic recovery: %v", err)
	}
	if rev.ParentRevisionID != r1.ID {
		t.Fatalf("recovered revision = %+v", rev)
	}
}

// TestReplayLookups covers the narrow replay and creator-lookup
// ports, including replay after close and reopen.
func TestReplayLookups(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "replay.db")
	s, err := Open(ctx, path, WithCatalog(testCatalog(t)))
	if err != nil {
		t.Fatal(err)
	}
	w, r1 := mustCreate(t, s, "req-lookup-create")
	def := baseDefinition(t)
	createHash, err := work.Fingerprint(mustJSON(t, map[string]any{"kind": "create", "title": def.Title}))
	if err != nil {
		t.Fatal(err)
	}
	// FindCreateReplay: absent, present, mismatch.
	if w2, r2, err := s.FindCreateReplay(ctx, "req-unused", createHash); err != nil || w2 != nil || r2 != nil {
		t.Fatalf("absent create replay = %v %v %v, want nils", w2, r2, err)
	}
	if w2, r2, err := s.FindCreateReplay(ctx, "req-lookup-create", createHash); err != nil || w2.ID != w.ID || r2.ID != r1.ID {
		t.Fatalf("create replay = %v %v %v, want %s/%s", w2, r2, err, w.ID, r1.ID)
	}
	if _, _, err := s.FindCreateReplay(ctx, "req-lookup-create", "wrong-hash"); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("mismatched create replay: got %v, want idempotency_conflict", err)
	}
	// FindCommitReplay: absent, present, mismatch.
	rev2 := mustSave(t, s, w.ID, r1.ID, "req-lookup-save", titleOps("Saved"))
	saveHash, err := fingerprintSave(r1.ID, titleOps("Saved"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.FindCommitReplay(ctx, w.ID, "req-unused", saveHash); err != nil || got != nil {
		t.Fatalf("absent commit replay = %v %v, want nil", got, err)
	}
	if got, err := s.FindCommitReplay(ctx, w.ID, "req-lookup-save", saveHash); err != nil || got.ID != rev2.ID {
		t.Fatalf("commit replay = %v %v, want %s", got, err, rev2.ID)
	}
	if _, err := s.FindCommitReplay(ctx, w.ID, "req-lookup-save", "wrong-hash"); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("mismatched commit replay: got %v, want idempotency_conflict", err)
	}
	// ProposalByRequest: absent, present, mismatch.
	prop := mustProposal(t, s, w.ID, r1.ID, "sess-l", "run-l", "req-lookup-prop", "Rename the title", titleOps("P"))
	propHash, err := fingerprintProposal(w.ID, r1.ID, "Rename the title", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProposalByRequest(ctx, "sess-l", "req-unused", propHash); repoCode(t, err) != work.CodeProposalNotFound {
		t.Fatalf("absent proposal lookup: got %v, want proposal_not_found", err)
	}
	if _, err := s.ProposalByRequest(ctx, "sess-missing", "req-lookup-prop", propHash); repoCode(t, err) != work.CodeProposalNotFound {
		t.Fatalf("absent session lookup: got %v, want proposal_not_found", err)
	}
	if got, err := s.ProposalByRequest(ctx, "sess-l", "req-lookup-prop", propHash); err != nil || got.ID != prop.ID {
		t.Fatalf("proposal lookup = %v %v, want %s", got, err, prop.ID)
	}
	if _, err := s.ProposalByRequest(ctx, "sess-l", "req-lookup-prop", "wrong-hash"); repoCode(t, err) != work.CodeIdempotencyConflict {
		t.Fatalf("mismatched proposal lookup: got %v, want idempotency_conflict", err)
	}
	// Replay survives close and reopen.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(ctx, path, WithCatalog(testCatalog(t)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if w2, r2, err := s.FindCreateReplay(ctx, "req-lookup-create", createHash); err != nil || w2.ID != w.ID || r2.ID != r1.ID {
		t.Fatalf("create replay after reopen = %v %v %v, want %s/%s", w2, r2, err, w.ID, r1.ID)
	}
	if got, err := s.ProposalByRequest(ctx, "sess-l", "req-lookup-prop", propHash); err != nil || got.ID != prop.ID {
		t.Fatalf("proposal lookup after reopen = %v %v, want %s", got, err, prop.ID)
	}
}

// TestListByteBudget verifies revision and proposal lists stop a page
// at the aggregate JSON byte budget instead of materializing up to
// 100 full bodies, and that paging through the cursors still returns
// every row exactly once.
func TestListByteBudget(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	w, r1 := mustCreate(t, s, "req-budget-create")
	// Each revision carries ~100 KiB: 24 worldbook entries of 4 KiB
	// content each, upserted on every save.
	ops := make([]work.Operation, 0, 24)
	for i := 0; i < 24; i++ {
		ops = append(ops, work.Operation{
			Op: work.OpUpsertWorldbookEntry, ID: fmt.Sprintf("entry_%02d", i),
			Entry: &work.WorldbookEntry{Enabled: true, Keywords: []string{"k"}, Content: strings.Repeat("x", 4096)},
		})
	}
	base := r1.ID
	const total = 12
	for i := 0; i < total; i++ {
		rev := mustSave(t, s, w.ID, base, fmt.Sprintf("req-budget-%02d", i), ops)
		base = rev.ID
	}
	// 13 revisions (seed + 12), each ~100 KiB: a limit-100 page must
	// stop at the byte budget, not at the count.
	page1, next, err := s.ListRevisions(ctx, w.ID, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page1) == 0 || len(page1) >= total+1 {
		t.Fatalf("first page = %d rows, want between 1 and %d", len(page1), total)
	}
	if next == "" {
		t.Fatal("first page has no cursor, want the budget to stop the page")
	}
	bytes := 0
	for _, r := range page1 {
		data, err := json.Marshal(r.Definition)
		if err != nil {
			t.Fatal(err)
		}
		bytes += len(data)
	}
	if bytes > work.MaxListPageBytes+work.MaxWorkBytes {
		t.Fatalf("first page materialized %d bytes, over budget + one row", bytes)
	}
	seen := map[string]bool{}
	for _, r := range page1 {
		seen[r.ID] = true
	}
	cursor := next
	for cursor != "" {
		page, next, err := s.ListRevisions(ctx, w.ID, 100, cursor)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			t.Fatal("empty page with a cursor")
		}
		for _, r := range page {
			if seen[r.ID] {
				t.Fatalf("duplicate revision %s across pages", r.ID)
			}
			seen[r.ID] = true
		}
		cursor = next
	}
	if len(seen) != total+1 {
		t.Fatalf("paged revisions = %d, want %d", len(seen), total+1)
	}
	// Proposals share the budget: 12 proposals with ~100 KiB
	// candidates stop the page early too. The base is the big head
	// revision, so each candidate carries the large definition.
	head := base
	for i := 0; i < total; i++ {
		mustProposal(t, s, w.ID, head, fmt.Sprintf("sess-b%d", i), fmt.Sprintf("run-b%d", i),
			fmt.Sprintf("req-budget-prop-%02d", i), fmt.Sprintf("proposal %d", i), titleOps("P"))
	}
	ppage, pnext, err := s.ListProposals(ctx, w.ID, "", 100, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(ppage) == 0 || len(ppage) >= total {
		t.Fatalf("first proposal page = %d rows, want between 1 and %d", len(ppage), total-1)
	}
	if pnext == "" {
		t.Fatal("first proposal page has no cursor, want the budget to stop the page")
	}
}
