package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/rynvaro/loreframe/internal/work"
)

// Compile-time check that Store implements work.Repository.
var _ work.Repository = (*Store)(nil)

// listCursor is the opaque keyset cursor for bounded pagination: the
// rowid after which the next page starts. Rowids are monotonic with
// insertion and rows are never deleted, so the cursor is stable.
type listCursor struct {
	RowID int64 `json:"s"`
}

func encodeCursor(rowID int64) string {
	data, _ := json.Marshal(listCursor{RowID: rowID})
	return base64.RawURLEncoding.EncodeToString(data)
}

func decodeCursor(cursor string) (int64, error) {
	if cursor == "" {
		return 0, nil
	}
	data, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, work.NewRepositoryError(work.CodeInvalidInput, "invalid list cursor")
	}
	var c listCursor
	if err := json.Unmarshal(data, &c); err != nil || c.RowID < 0 {
		return 0, work.NewRepositoryError(work.CodeInvalidInput, "invalid list cursor")
	}
	return c.RowID, nil
}

// listLimit normalizes a caller limit to the bounded page size.
func listLimit(limit int) int {
	if limit <= 0 {
		return work.DefaultListLimit
	}
	if limit > work.MaxListLimit {
		return work.MaxListLimit
	}
	return limit
}

// scanWork maps a works row.
func scanWork(row *sql.Row) (*work.Work, error) {
	var w work.Work
	var created, updated int64
	if err := row.Scan(&w.ID, &w.HeadRevisionID, &created, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, work.NewRepositoryError(work.CodeWorkNotFound, "work not found")
		}
		return nil, storageFailed("read work")
	}
	w.CreatedAt = millisToTime(created)
	w.UpdatedAt = millisToTime(updated)
	return &w, nil
}

// validateStored verifies a decoded snapshot is still a valid
// definition (structural validation; no catalog). A stored snapshot
// that no longer validates — for example an unsupported
// schemaVersion — is a storage integrity failure, failing clearly on
// read (S-13) instead of being silently served.
func validateStored(def *work.WorkDefinition) error {
	if err := work.Validate(def, nil); err != nil {
		return work.NewRepositoryError(work.CodeStorageFailed, "stored definition failed validation")
	}
	return nil
}

// scanRevision maps a work_revisions row. The stored definition is
// strictly decoded; a snapshot that no longer decodes is a storage
// integrity failure, not a validation problem.
func scanRevision(row *sql.Row) (*work.Revision, error) {
	var r work.Revision
	var parent, reqID, reqHash sql.NullString
	var defJSON []byte
	var created int64
	var source string
	if err := row.Scan(&r.ID, &r.WorkID, &parent, &defJSON, &source, &reqID, &reqHash, &created); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, work.NewRepositoryError(work.CodeRevisionNotFound, "revision not found")
		}
		return nil, storageFailed("read revision")
	}
	def, err := work.Decode(defJSON)
	if err != nil {
		return nil, work.NewRepositoryError(work.CodeStorageFailed, "stored revision cannot be decoded")
	}
	if err := validateStored(def); err != nil {
		return nil, err
	}
	r.ParentRevisionID = parent.String
	r.Definition = def
	r.Source = work.ChangeSource(source)
	r.RequestID = reqID.String
	r.RequestHash = reqHash.String
	r.CreatedAt = millisToTime(created)
	return &r, nil
}

// scanProposal maps a change_proposals row. Stored candidate,
// operations, diff and validation JSON are decoded strictly; corrupt
// stored content is a storage failure.
func scanProposal(row *sql.Row) (*work.Proposal, error) {
	var p work.Proposal
	var applied sql.NullString
	var candJSON, opsJSON, diffJSON, valJSON []byte
	var created int64
	var resolvedMs sql.NullInt64
	var status string
	if err := row.Scan(&p.ID, &p.WorkID, &p.BaseRevisionID, &candJSON, &opsJSON, &diffJSON, &valJSON,
		&status, &applied, &p.SourceSessionID, &p.SourceRunID, &p.RequestID, &p.RequestHash,
		&created, &resolvedMs); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, work.NewRepositoryError(work.CodeProposalNotFound, "proposal not found")
		}
		return nil, storageFailed("read proposal")
	}
	cand, err := work.Decode(candJSON)
	if err != nil {
		return nil, work.NewRepositoryError(work.CodeStorageFailed, "stored proposal candidate cannot be decoded")
	}
	if err := validateStored(cand); err != nil {
		return nil, err
	}
	ops, err := work.DecodeOperations(opsJSON)
	if err != nil {
		return nil, work.NewRepositoryError(work.CodeStorageFailed, "stored proposal operations cannot be decoded")
	}
	diff, validation, err := decodeProposalEvidence(diffJSON, valJSON)
	if err != nil {
		return nil, err
	}
	p.Candidate = cand
	p.Operations = ops
	p.Diff = diff
	p.Validation = validation
	p.Status = work.ProposalStatus(status)
	p.AppliedRevisionID = applied.String
	p.CreatedAt = millisToTime(created)
	if resolvedMs.Valid {
		p.ResolvedAt = millisToTime(resolvedMs.Int64)
	}
	return &p, nil
}

// decodeProposalEvidence decodes and bounds-checks the stored diff
// and validation evidence of one proposal row. Both fields are
// checked against the write-time limits (MaxDiffBytes,
// MaxValidationBytes): a row that violates them is corrupt, because
// the write path rejects such evidence. A missing or JSON null diff
// is corrupt — plain Unmarshal accepts 'null' with a zero value —
// and a validation report that does not say valid is corrupt
// evidence, never review material. Corrupt evidence is a storage
// failure.
func decodeProposalEvidence(diffJSON, valJSON []byte) (*work.Diff, *work.ValidationReport, error) {
	if len(diffJSON) > work.MaxDiffBytes {
		return nil, nil, work.NewRepositoryError(work.CodeStorageFailed, "stored proposal diff is over the byte limit")
	}
	if len(valJSON) > work.MaxValidationBytes {
		return nil, nil, work.NewRepositoryError(work.CodeStorageFailed, "stored proposal validation is over the byte limit")
	}
	if trimmed := bytes.TrimSpace(diffJSON); len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil, work.NewRepositoryError(work.CodeStorageFailed, "stored proposal diff is missing")
	}
	var diff work.Diff
	if err := json.Unmarshal(diffJSON, &diff); err != nil {
		return nil, nil, work.NewRepositoryError(work.CodeStorageFailed, "stored proposal diff cannot be decoded")
	}
	if trimmed := bytes.TrimSpace(valJSON); len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil, work.NewRepositoryError(work.CodeStorageFailed, "stored proposal validation is missing")
	}
	var validation work.ValidationReport
	if err := json.Unmarshal(valJSON, &validation); err != nil {
		return nil, nil, work.NewRepositoryError(work.CodeStorageFailed, "stored proposal validation cannot be decoded")
	}
	if !validation.Valid {
		return nil, nil, work.NewRepositoryError(work.CodeStorageFailed, "stored proposal validation is not valid")
	}
	return &diff, &validation, nil
}

// requireWork fails with work_not_found when id does not exist.
func (s *Store) requireWork(ctx context.Context, tx *sql.Tx, workID string) error {
	var one int
	var err error
	if tx != nil {
		err = tx.QueryRowContext(ctx, "SELECT 1 FROM works WHERE id = ?", workID).Scan(&one)
	} else {
		err = s.db.QueryRowContext(ctx, "SELECT 1 FROM works WHERE id = ?", workID).Scan(&one)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return work.NewRepositoryError(work.CodeWorkNotFound, "work not found")
	}
	if err != nil {
		return storageFailed("read work")
	}
	return nil
}

// headRevisionID reads the current head of a work inside a
// transaction. It fails with work_not_found when the work is absent.
func headRevisionID(ctx context.Context, tx *sql.Tx, workID string) (string, error) {
	var head string
	err := tx.QueryRowContext(ctx, "SELECT head_revision_id FROM works WHERE id = ?", workID).Scan(&head)
	if errors.Is(err, sql.ErrNoRows) {
		return "", work.NewRepositoryError(work.CodeWorkNotFound, "work not found")
	}
	if err != nil {
		return "", storageFailed("read work head")
	}
	return head, nil
}

// revalidate decodes and validates a definition inside the
// transaction, rechecking the exact candidate the service validated
// before the transaction. A validation failure is returned as-is;
// a definition that cannot be decoded is a storage failure.
func (s *Store) revalidate(ctx context.Context, tx *sql.Tx, workID string, def *work.WorkDefinition) error {
	if def == nil {
		return work.NewRepositoryError(work.CodeInvalidInput, "definition is required")
	}
	catalog := s.transactionCatalog(ctx, tx, workID)
	if err := work.Validate(def, catalog); err != nil {
		return err
	}
	return nil
}

func (s *Store) transactionCatalog(ctx context.Context, tx *sql.Tx, workID string) work.Catalog {
	catalog := s.catalog
	if scoped, ok := catalog.(interface {
		CatalogInTransaction(context.Context, *sql.Tx, string) work.Catalog
	}); ok {
		catalog = scoped.CatalogInTransaction(ctx, tx, workID)
	}
	return catalog
}

// CreateWork inserts a work and its first revision in one
// transaction. A repeated create with the same request ID returns the
// original work and revision when the fingerprint matches, and
// idempotency_conflict when it differs.
func (s *Store) CreateWork(ctx context.Context, in work.CreateWorkRequest) (*work.Work, *work.Revision, error) {
	if err := checkRequestID(in.RequestID, in.RequestHash); err != nil {
		return nil, nil, err
	}
	defJSON, err := definitionJSON(in.Definition)
	if err != nil {
		return nil, nil, err
	}
	var outWork *work.Work
	var outRev *work.Revision
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if in.RequestID != "" {
			var revID, hash string
			qerr := tx.QueryRowContext(ctx,
				"SELECT id, request_hash FROM work_revisions WHERE change_source = 'create' AND request_id = ?",
				in.RequestID).Scan(&revID, &hash)
			if qerr != nil && !errors.Is(qerr, sql.ErrNoRows) {
				return storageFailed("replay create")
			}
			if qerr == nil {
				if hash != in.RequestHash {
					return work.NewRepositoryError(work.CodeIdempotencyConflict,
						"request ID was already used with different content")
				}
				rev, rerr := loadRevisionTx(ctx, tx, revID)
				if rerr != nil {
					return rerr
				}
				w, werr := loadWorkTx(ctx, tx, rev.WorkID)
				if werr != nil {
					return werr
				}
				outWork, outRev = w, rev
				return nil
			}
		}
		var err error
		outWork, outRev, err = s.insertInitialWork(ctx, tx, in, defJSON)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	return outWork, outRev, nil
}

// insertInitialWork is shared by direct creation and atomic draft conversion.
func (s *Store) insertInitialWork(ctx context.Context, tx *sql.Tx, in work.CreateWorkRequest, defJSON []byte) (*work.Work, *work.Revision, error) {
	if err := s.revalidate(ctx, tx, "", in.Definition); err != nil {
		return nil, nil, err
	}
	workID, err := newID("work_")
	if err != nil {
		return nil, nil, err
	}
	revID, err := newID("rev_")
	if err != nil {
		return nil, nil, err
	}
	now := s.nowMillis()
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO works (id, head_revision_id, created_at, updated_at) VALUES (?, ?, ?, ?)",
		workID, revID, now, now); err != nil {
		return nil, nil, s.mapError(err)
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO work_revisions (id, work_id, parent_revision_id, definition_json, change_source, request_id, request_hash, created_at) VALUES (?, ?, NULL, ?, 'create', ?, ?, ?)",
		revID, workID, defJSON, nullString(in.RequestID), nullString(in.RequestHash), now); err != nil {
		return nil, nil, s.mapError(err)
	}
	outWork := &work.Work{ID: workID, HeadRevisionID: revID, CreatedAt: millisToTime(now), UpdatedAt: millisToTime(now)}
	outRev := &work.Revision{ID: revID, WorkID: workID, Definition: in.Definition,
		Source: work.ChangeSourceCreate, RequestID: in.RequestID, RequestHash: in.RequestHash, CreatedAt: millisToTime(now)}
	return outWork, outRev, nil
}

// loadWorkTx reads a work inside a transaction.
func loadWorkTx(ctx context.Context, tx *sql.Tx, workID string) (*work.Work, error) {
	return scanWork(tx.QueryRowContext(ctx,
		"SELECT id, head_revision_id, created_at, updated_at FROM works WHERE id = ?", workID))
}

// loadWorkDB reads a work outside a transaction.
func (s *Store) loadWorkDB(ctx context.Context, workID string) (*work.Work, error) {
	return scanWork(s.db.QueryRowContext(ctx,
		"SELECT id, head_revision_id, created_at, updated_at FROM works WHERE id = ?", workID))
}

// loadRevisionTx reads a revision by its global ID inside a
// transaction. The caller must already know the revision belongs to
// the expected work; use loadRevisionOfWorkTx when scoping matters.
func loadRevisionTx(ctx context.Context, tx *sql.Tx, revID string) (*work.Revision, error) {
	return scanRevision(tx.QueryRowContext(ctx,
		"SELECT id, work_id, parent_revision_id, definition_json, change_source, request_id, request_hash, created_at FROM work_revisions WHERE id = ?",
		revID))
}

// loadRevisionDB reads a revision by its global ID outside a
// transaction.
func (s *Store) loadRevisionDB(ctx context.Context, revID string) (*work.Revision, error) {
	return scanRevision(s.db.QueryRowContext(ctx,
		"SELECT id, work_id, parent_revision_id, definition_json, change_source, request_id, request_hash, created_at FROM work_revisions WHERE id = ?",
		revID))
}

// loadRevisionOfWorkTx reads a revision scoped to one work inside a
// transaction. A revision of another work reads as not found.
func loadRevisionOfWorkTx(ctx context.Context, tx *sql.Tx, workID, revID string) (*work.Revision, error) {
	rev, err := scanRevision(tx.QueryRowContext(ctx,
		"SELECT id, work_id, parent_revision_id, definition_json, change_source, request_id, request_hash, created_at FROM work_revisions WHERE id = ? AND work_id = ?",
		revID, workID))
	if err != nil {
		return nil, err
	}
	return rev, nil
}

// loadProposalTx reads a proposal inside a transaction.
func loadProposalTx(ctx context.Context, tx *sql.Tx, proposalID string) (*work.Proposal, error) {
	return scanProposal(tx.QueryRowContext(ctx,
		"SELECT id, work_id, base_revision_id, candidate_json, operations_json, diff_json, validation_json, status, applied_revision_id, source_session_id, source_run_id, request_id, request_hash, created_at, resolved_at FROM change_proposals WHERE id = ?",
		proposalID))
}

// loadProposalDB reads a proposal outside a transaction.
func (s *Store) loadProposalDB(ctx context.Context, proposalID string) (*work.Proposal, error) {
	return scanProposal(s.db.QueryRowContext(ctx,
		"SELECT id, work_id, base_revision_id, candidate_json, operations_json, diff_json, validation_json, status, applied_revision_id, source_session_id, source_run_id, request_id, request_hash, created_at, resolved_at FROM change_proposals WHERE id = ?",
		proposalID))
}

// FindCreateReplay returns the original work and revision for a
// repeated global creation request, or nil when no prior create used
// the request ID. A differing fingerprint returns
// idempotency_conflict.
func (s *Store) FindCreateReplay(ctx context.Context, requestID, requestHash string) (*work.Work, *work.Revision, error) {
	if requestID == "" {
		return nil, nil, work.NewRepositoryError(work.CodeInvalidInput, "request ID is required")
	}
	if err := checkRequestID(requestID, requestHash); err != nil {
		return nil, nil, err
	}
	var revID, hash string
	qerr := s.db.QueryRowContext(ctx,
		"SELECT id, request_hash FROM work_revisions WHERE change_source = 'create' AND request_id = ?",
		requestID).Scan(&revID, &hash)
	if errors.Is(qerr, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if qerr != nil {
		return nil, nil, storageFailed("replay create")
	}
	if hash != requestHash {
		return nil, nil, work.NewRepositoryError(work.CodeIdempotencyConflict,
			"request ID was already used with different content")
	}
	rev, err := s.loadRevisionDB(ctx, revID)
	if err != nil {
		return nil, nil, err
	}
	w, err := s.loadWorkDB(ctx, rev.WorkID)
	if err != nil {
		return nil, nil, err
	}
	return w, rev, nil
}

// Work reads one work by ID.
func (s *Store) Work(ctx context.Context, workID string) (*work.Work, error) {
	if workID == "" {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "work ID is required")
	}
	w, err := scanWork(s.db.QueryRowContext(ctx,
		"SELECT id, head_revision_id, created_at, updated_at FROM works WHERE id = ?", workID))
	if err != nil {
		return nil, err
	}
	return w, nil
}

// ListWorks lists works in creation order with bounded pagination.
func (s *Store) ListWorks(ctx context.Context, limit int, cursor string) ([]work.Work, string, error) {
	after, err := decodeCursor(cursor)
	if err != nil {
		return nil, "", err
	}
	n := listLimit(limit)
	rows, err := s.db.QueryContext(ctx,
		"SELECT rowid, id, head_revision_id, created_at, updated_at FROM works WHERE rowid > ? ORDER BY rowid ASC LIMIT ?",
		after, n+1)
	if err != nil {
		return nil, "", storageFailed("list works")
	}
	defer rows.Close()
	var out []work.Work
	var rowids []int64
	for rows.Next() {
		var w work.Work
		var created, updated int64
		var rowid int64
		if err := rows.Scan(&rowid, &w.ID, &w.HeadRevisionID, &created, &updated); err != nil {
			return nil, "", storageFailed("list works")
		}
		w.CreatedAt = millisToTime(created)
		w.UpdatedAt = millisToTime(updated)
		out = append(out, w)
		rowids = append(rowids, rowid)
	}
	if err := rows.Err(); err != nil {
		return nil, "", storageFailed("list works")
	}
	next := ""
	if len(out) > n {
		out = out[:n]
		next = encodeCursor(rowids[n-1])
	}
	if out == nil {
		out = []work.Work{}
	}
	return out, next, nil
}

// Revision reads one exact immutable snapshot.
func (s *Store) Revision(ctx context.Context, workID, revisionID string) (*work.Revision, error) {
	if workID == "" || revisionID == "" {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "work ID and revision ID are required")
	}
	rev, err := scanRevision(s.db.QueryRowContext(ctx,
		"SELECT id, work_id, parent_revision_id, definition_json, change_source, request_id, request_hash, created_at FROM work_revisions WHERE id = ? AND work_id = ?",
		revisionID, workID))
	if err != nil {
		return nil, err
	}
	return rev, nil
}

// RevisionByID reads one exact immutable snapshot by its global
// revision ID. Revision IDs are globally unique, so the owning work
// is unambiguous.
func (s *Store) RevisionByID(ctx context.Context, revisionID string) (*work.Revision, error) {
	if revisionID == "" {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "revision ID is required")
	}
	return s.loadRevisionDB(ctx, revisionID)
}

// ListRevisions lists a work's revisions in creation order with
// bounded pagination.
func (s *Store) ListRevisions(ctx context.Context, workID string, limit int, cursor string) ([]work.Revision, string, error) {
	if err := s.requireWork(ctx, nil, workID); err != nil {
		return nil, "", err
	}
	after, err := decodeCursor(cursor)
	if err != nil {
		return nil, "", err
	}
	n := listLimit(limit)
	rows, err := s.db.QueryContext(ctx,
		"SELECT rowid, id, work_id, parent_revision_id, definition_json, change_source, request_id, request_hash, created_at FROM work_revisions WHERE work_id = ? AND rowid > ? ORDER BY rowid ASC LIMIT ?",
		workID, after, n+1)
	if err != nil {
		return nil, "", storageFailed("list revisions")
	}
	defer rows.Close()
	var out []work.Revision
	var rowids []int64
	var pageBytes int
	next := ""
	for rows.Next() {
		var r work.Revision
		var parent, reqID, reqHash sql.NullString
		var defJSON []byte
		var created int64
		var source string
		var rowid int64
		if err := rows.Scan(&rowid, &r.ID, &r.WorkID, &parent, &defJSON, &source, &reqID, &reqHash, &created); err != nil {
			return nil, "", storageFailed("list revisions")
		}
		// A page stops before the row that would exceed the aggregate
		// byte budget; a single row is always returned even if it
		// alone exceeds the budget.
		if len(out) > 0 && pageBytes+len(defJSON) > work.MaxListPageBytes {
			next = encodeCursor(rowids[len(rowids)-1])
			break
		}
		def, derr := work.Decode(defJSON)
		if derr != nil {
			return nil, "", work.NewRepositoryError(work.CodeStorageFailed, "stored revision cannot be decoded")
		}
		if err := validateStored(def); err != nil {
			return nil, "", err
		}
		r.ParentRevisionID = parent.String
		r.Definition = def
		r.Source = work.ChangeSource(source)
		r.RequestID = reqID.String
		r.RequestHash = reqHash.String
		r.CreatedAt = millisToTime(created)
		out = append(out, r)
		rowids = append(rowids, rowid)
		pageBytes += len(defJSON)
	}
	if err := rows.Err(); err != nil {
		return nil, "", storageFailed("list revisions")
	}
	if next == "" && len(out) > n {
		out = out[:n]
		next = encodeCursor(rowids[n-1])
	}
	if out == nil {
		out = []work.Revision{}
	}
	return out, next, nil
}

// CommitRevision inserts a revision and compare-and-sets the work
// head in one transaction. A repeated commit with the same request ID
// returns the original revision when the fingerprint matches, and
// idempotency_conflict when it differs. A moved head rejects the
// commit as stale_revision with no silent rebase.
func (s *Store) CommitRevision(ctx context.Context, in work.CommitRevisionRequest) (*work.Revision, error) {
	if in.WorkID == "" || in.BaseRevisionID == "" {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "work ID and base revision ID are required")
	}
	if in.Source != work.ChangeSourceManual && in.Source != work.ChangeSourceRestore {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "commit source must be manual or restore")
	}
	if err := checkRequestID(in.RequestID, in.RequestHash); err != nil {
		return nil, err
	}
	defJSON, err := definitionJSON(in.Definition)
	if err != nil {
		return nil, err
	}
	var out *work.Revision
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if in.RequestID != "" {
			var revID, hash string
			qerr := tx.QueryRowContext(ctx,
				"SELECT id, request_hash FROM work_revisions WHERE work_id = ? AND request_id = ? AND change_source IN ('manual', 'restore')",
				in.WorkID, in.RequestID).Scan(&revID, &hash)
			if qerr != nil && !errors.Is(qerr, sql.ErrNoRows) {
				return storageFailed("replay commit")
			}
			if qerr == nil {
				if hash != in.RequestHash {
					return work.NewRepositoryError(work.CodeIdempotencyConflict,
						"request ID was already used with different content")
				}
				rev, rerr := loadRevisionOfWorkTx(ctx, tx, in.WorkID, revID)
				if rerr != nil {
					return rerr
				}
				out = rev
				return nil
			}
		}
		head, err := headRevisionID(ctx, tx, in.WorkID)
		if err != nil {
			return err
		}
		if _, err := loadRevisionOfWorkTx(ctx, tx, in.WorkID, in.BaseRevisionID); err != nil {
			return err
		}
		if err := s.revalidate(ctx, tx, in.WorkID, in.Definition); err != nil {
			return err
		}
		if head != in.BaseRevisionID {
			return &work.RepositoryError{Code: work.CodeStaleRevision,
				Message:             "base revision is not the current head",
				WorkID:              in.WorkID,
				CurrentHeadRevision: head}
		}
		revID, err := newID("rev_")
		if err != nil {
			return err
		}
		now := s.nowMillis()
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO work_revisions (id, work_id, parent_revision_id, definition_json, change_source, request_id, request_hash, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
			revID, in.WorkID, in.BaseRevisionID, defJSON, string(in.Source), nullString(in.RequestID), nullString(in.RequestHash), now); err != nil {
			return s.mapError(err)
		}
		if err := s.injectFault(); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx,
			"UPDATE works SET head_revision_id = ?, updated_at = ? WHERE id = ? AND head_revision_id = ?",
			revID, now, in.WorkID, in.BaseRevisionID)
		if err != nil {
			return s.mapError(err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return storageFailed("compare-and-set work head")
		}
		if affected != 1 {
			return &work.RepositoryError{Code: work.CodeStaleRevision,
				Message:             "base revision is not the current head",
				WorkID:              in.WorkID,
				CurrentHeadRevision: head}
		}
		out = &work.Revision{ID: revID, WorkID: in.WorkID, ParentRevisionID: in.BaseRevisionID,
			Definition: in.Definition, Source: in.Source, RequestID: in.RequestID,
			RequestHash: in.RequestHash, CreatedAt: millisToTime(now)}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// FindCommitReplay returns the original revision for a repeated
// manual save or restore in one work, or nil when no prior commit
// used the request ID. A differing fingerprint returns
// idempotency_conflict.
func (s *Store) FindCommitReplay(ctx context.Context, workID, requestID, requestHash string) (*work.Revision, error) {
	if workID == "" || requestID == "" {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "work ID and request ID are required")
	}
	if err := checkRequestID(requestID, requestHash); err != nil {
		return nil, err
	}
	var revID, hash string
	qerr := s.db.QueryRowContext(ctx,
		"SELECT id, request_hash FROM work_revisions WHERE work_id = ? AND request_id = ? AND change_source IN ('manual', 'restore')",
		workID, requestID).Scan(&revID, &hash)
	if errors.Is(qerr, sql.ErrNoRows) {
		return nil, nil
	}
	if qerr != nil {
		return nil, storageFailed("replay commit")
	}
	if hash != requestHash {
		return nil, work.NewRepositoryError(work.CodeIdempotencyConflict,
			"request ID was already used with different content")
	}
	rev, err := s.loadRevisionDB(ctx, revID)
	if err != nil {
		return nil, err
	}
	if rev.WorkID != workID {
		return nil, storageFailed("stored revision work mismatch")
	}
	return rev, nil
}

// SaveProposal persists a validated proposal as pending. A repeated
// save with the exact origin (source_session_id, request_id,
// source_run_id) returns the original proposal when the fingerprint
// matches, and idempotency_conflict when it differs or when only
// part of the origin matches: the same request under a new run, or a
// new request under an already used run, is never a replay. The base
// revision must exist but need not be the current head; a stale base
// may stay pending for review.
//
// Trusted boundary (validated evidence only): the service derives
// Candidate, Operations, Diff and Validation together — the candidate
// equals ApplyBatch(base, operations) and the diff equals
// ComputeDiff(base, candidate) — and the store trusts that mutual
// consistency. The store enforces byte, count and strictness bounds
// on exactly what is persisted, validates the candidate and rejects
// oversized or malformed evidence with a typed limit error, never
// truncated, but it does not recompute the diff or verify the
// candidate against the operations: direct repository callers must
// supply mutually consistent evidence, and inconsistent evidence
// from a direct caller is a caller bug the store does not detect.
func (s *Store) SaveProposal(ctx context.Context, in work.SaveProposalRequest) (*work.Proposal, error) {
	if in.WorkID == "" || in.BaseRevisionID == "" {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "work ID and base revision ID are required")
	}
	if in.RequestID == "" {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "request ID is required for a proposal")
	}
	if err := checkRequestID(in.RequestID, in.RequestHash); err != nil {
		return nil, err
	}
	if in.SourceSessionID == "" || in.SourceRunID == "" {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "proposal source session and run IDs are required")
	}
	if in.Candidate == nil || in.Diff == nil || in.Validation == nil {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "proposal candidate, diff and validation are required")
	}
	if !in.Validation.Valid {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "only a valid candidate can be saved as a proposal")
	}
	candJSON, err := definitionJSON(in.Candidate)
	if err != nil {
		return nil, err
	}
	opsJSON, err := json.Marshal(in.Operations)
	if err != nil {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "proposal operations cannot be serialized")
	}
	// Strictly decode the marshaled batch: a direct repository call
	// must not store an empty, oversized or malformed batch that no
	// read can decode back.
	if _, err := work.DecodeOperations(opsJSON); err != nil {
		return nil, err
	}
	diffJSON, err := json.Marshal(in.Diff)
	if err != nil {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "proposal diff cannot be serialized")
	}
	if len(diffJSON) > work.MaxDiffBytes {
		return nil, &work.ValidationError{Phase: work.PhaseCandidate, Details: []work.FieldError{{
			Path:    "diff",
			Code:    work.CodeDiffTooLarge,
			Message: fmt.Sprintf("diff is %d bytes, over the %d byte limit", len(diffJSON), work.MaxDiffBytes),
		}}}
	}
	valJSON, err := json.Marshal(in.Validation)
	if err != nil {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "proposal validation cannot be serialized")
	}
	if len(valJSON) > work.MaxValidationBytes {
		return nil, &work.ValidationError{Phase: work.PhaseCandidate, Details: []work.FieldError{{
			Path:    "validation",
			Code:    work.CodeCandidateTooLarge,
			Message: fmt.Sprintf("validation is %d bytes, over the %d byte limit", len(valJSON), work.MaxValidationBytes),
		}}}
	}
	var out *work.Proposal
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		// One consistent snapshot for both identities: the
		// shared lookup decides replay/conflict from a single
		// query, so a concurrent identical save can never be
		// observed half-committed. This is the same decision
		// as the service pre-check, repeated here inside the
		// transaction as the race guard.
		propID, rerr := lookupProposalOrigin(ctx, tx, in.SourceSessionID, in.RequestID, in.SourceRunID, in.RequestHash)
		if rerr != nil {
			if isProposalNotFound(rerr) {
				// Neither scope matched: fall through to insert.
			} else {
				return rerr
			}
		} else {
			prop, perr := loadProposalTx(ctx, tx, propID)
			if perr != nil {
				return perr
			}
			out = prop
			return nil
		}
		if err := s.requireWork(ctx, tx, in.WorkID); err != nil {
			return err
		}
		if _, err := loadRevisionOfWorkTx(ctx, tx, in.WorkID, in.BaseRevisionID); err != nil {
			return err
		}
		if err := s.revalidate(ctx, tx, in.WorkID, in.Candidate); err != nil {
			return err
		}
		propID, err := newID("prop_")
		if err != nil {
			return err
		}
		now := s.nowMillis()
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO change_proposals (id, work_id, base_revision_id, candidate_json, operations_json, diff_json, validation_json, status, applied_revision_id, source_session_id, source_run_id, request_id, request_hash, created_at, resolved_at) VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', NULL, ?, ?, ?, ?, ?, NULL)",
			propID, in.WorkID, in.BaseRevisionID, candJSON, opsJSON, diffJSON, valJSON,
			in.SourceSessionID, in.SourceRunID, in.RequestID, in.RequestHash, now); err != nil {
			return s.mapError(err)
		}
		out = &work.Proposal{ID: propID, WorkID: in.WorkID, BaseRevisionID: in.BaseRevisionID,
			Candidate: in.Candidate, Operations: in.Operations, Diff: in.Diff, Validation: in.Validation,
			Status: work.ProposalPending, SourceSessionID: in.SourceSessionID, SourceRunID: in.SourceRunID,
			RequestID: in.RequestID, RequestHash: in.RequestHash, CreatedAt: millisToTime(now)}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Proposal reads one proposal by ID.
func (s *Store) Proposal(ctx context.Context, proposalID string) (*work.Proposal, error) {
	if proposalID == "" {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "proposal ID is required")
	}
	prop, err := scanProposal(s.db.QueryRowContext(ctx,
		"SELECT id, work_id, base_revision_id, candidate_json, operations_json, diff_json, validation_json, status, applied_revision_id, source_session_id, source_run_id, request_id, request_hash, created_at, resolved_at FROM change_proposals WHERE id = ?",
		proposalID))
	if err != nil {
		return nil, err
	}
	return prop, nil
}

// ProposalByRequest looks up a proposal by its original creator
// session and request ID, verifying the stored fingerprint. Absent
// returns proposal_not_found; a differing fingerprint returns
// idempotency_conflict.
func (s *Store) ProposalByRequest(ctx context.Context, sourceSessionID, requestID, requestHash string) (*work.Proposal, error) {
	if sourceSessionID == "" || requestID == "" {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "source session ID and request ID are required")
	}
	if err := checkRequestID(requestID, requestHash); err != nil {
		return nil, err
	}
	var propID, hash string
	qerr := s.db.QueryRowContext(ctx,
		"SELECT id, request_hash FROM change_proposals WHERE source_session_id = ? AND request_id = ?",
		sourceSessionID, requestID).Scan(&propID, &hash)
	if errors.Is(qerr, sql.ErrNoRows) {
		return nil, work.NewRepositoryError(work.CodeProposalNotFound, "proposal not found")
	}
	if qerr != nil {
		return nil, storageFailed("lookup proposal by request")
	}
	if hash != requestHash {
		return nil, work.NewRepositoryError(work.CodeIdempotencyConflict,
			"request ID was already used with different content")
	}
	return s.loadProposalDB(ctx, propID)
}

// isProposalNotFound reports whether err is a proposal_not_found
// RepositoryError.
func isProposalNotFound(err error) bool {
	var re *work.RepositoryError
	return errors.As(err, &re) && re.Code == work.CodeProposalNotFound
}

// originQuerier is satisfied by *sql.DB and *sql.Tx: the proposal
// origin lookup runs unchanged against either.
type originQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// originRow is one row of the proposal origin lookup.
type originRow struct {
	id, reqID, runID, hash string
}

// lookupProposalOrigin decides a replay lookup from one consistent
// snapshot query for both identities. A single statement sees one
// snapshot, so a concurrent identical save can never be observed
// half-committed (request scope missing, run scope present) and
// falsely reported as a partial match. The request and run keys are
// each unique within a session, so the query returns at most two
// rows. One row that matches both keys and the fingerprint is a
// replay; anything else is proposal_not_found (no rows) or
// idempotency_conflict (a partial or crossed match). One decision
// serves both the service pre-check (ProposalByOrigin) and the
// in-transaction race guard in SaveProposal, so a race cannot admit
// what the pre-check rejects.
func lookupProposalOrigin(ctx context.Context, q originQuerier, sourceSessionID, requestID, sourceRunID, requestHash string) (string, error) {
	rows, err := q.QueryContext(ctx,
		"SELECT id, request_id, source_run_id, request_hash FROM change_proposals WHERE source_session_id = ? AND (request_id = ? OR source_run_id = ?)",
		sourceSessionID, requestID, sourceRunID)
	if err != nil {
		return "", storageFailed("lookup proposal by origin")
	}
	defer rows.Close()
	var found []originRow
	for rows.Next() {
		var r originRow
		if err := rows.Scan(&r.id, &r.reqID, &r.runID, &r.hash); err != nil {
			return "", storageFailed("lookup proposal by origin")
		}
		found = append(found, r)
	}
	if err := rows.Err(); err != nil {
		return "", storageFailed("lookup proposal by origin")
	}
	if len(found) == 0 {
		return "", work.NewRepositoryError(work.CodeProposalNotFound, "proposal not found")
	}
	if len(found) == 1 && found[0].reqID == requestID && found[0].runID == sourceRunID && found[0].hash == requestHash {
		return found[0].id, nil
	}
	return "", work.NewRepositoryError(work.CodeIdempotencyConflict,
		"proposal origin was already used with a different request or run")
}

// ProposalByOrigin is the authoritative replay lookup for a proposal
// save: it resolves both the request scope and the run scope in the
// creator session from one consistent snapshot query and returns the
// stored proposal only when both keys agree on the same proposal
// with a matching fingerprint. Absent returns proposal_not_found;
// any partial match returns idempotency_conflict.
func (s *Store) ProposalByOrigin(ctx context.Context, sourceSessionID, requestID, sourceRunID, requestHash string) (*work.Proposal, error) {
	if sourceSessionID == "" || requestID == "" || sourceRunID == "" {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "source session, request and run IDs are required")
	}
	if err := checkRequestID(requestID, requestHash); err != nil {
		return nil, err
	}
	propID, err := lookupProposalOrigin(ctx, s.db, sourceSessionID, requestID, sourceRunID, requestHash)
	if err != nil {
		return nil, err
	}
	return s.loadProposalDB(ctx, propID)
}

// ListProposals lists a work's proposals in creation order with
// bounded pagination, optionally filtered by lifecycle status.
func (s *Store) ListProposals(ctx context.Context, workID string, status work.ProposalStatus, limit int, cursor string, newestFirst ...bool) ([]work.Proposal, string, error) {
	if err := s.requireWork(ctx, nil, workID); err != nil {
		return nil, "", err
	}
	if status != "" && status != work.ProposalPending && status != work.ProposalApplied &&
		status != work.ProposalRejected && status != work.ProposalConflicted {
		return nil, "", work.NewRepositoryError(work.CodeInvalidInput, "unknown proposal status")
	}
	newest := len(newestFirst) > 0 && newestFirst[0]
	const reverseCursor = "newest."
	if cursor != "" && strings.HasPrefix(cursor, reverseCursor) != newest {
		return nil, "", work.NewRepositoryError(work.CodeInvalidInput, "proposal cursor does not match the requested order")
	}
	if newest && cursor == reverseCursor {
		return nil, "", work.NewRepositoryError(work.CodeInvalidInput, "invalid list cursor")
	}
	after, err := decodeCursor(strings.TrimPrefix(cursor, reverseCursor))
	if err != nil {
		return nil, "", err
	}
	n := listLimit(limit)
	query := "SELECT rowid, id, work_id, base_revision_id, candidate_json, operations_json, diff_json, validation_json, status, applied_revision_id, source_session_id, source_run_id, request_id, request_hash, created_at, resolved_at FROM change_proposals WHERE work_id = ?"
	args := []any{workID}
	if !newest {
		query += " AND rowid > ?"
		args = append(args, after)
	} else if cursor != "" {
		query += " AND rowid < ?"
		args = append(args, after)
	}
	if status != "" {
		query += " AND status = ?"
		args = append(args, string(status))
	}
	if newest {
		query += " ORDER BY rowid DESC LIMIT ?"
	} else {
		query += " ORDER BY rowid ASC LIMIT ?"
	}
	args = append(args, n+1)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", storageFailed("list proposals")
	}
	defer rows.Close()
	var out []work.Proposal
	var rowids []int64
	var pageBytes int
	next := ""
	for rows.Next() {
		var rowid int64
		var p work.Proposal
		var applied sql.NullString
		var candJSON, opsJSON, diffJSON, valJSON []byte
		var created int64
		var resolvedMs sql.NullInt64
		var st string
		if err := rows.Scan(&rowid, &p.ID, &p.WorkID, &p.BaseRevisionID, &candJSON, &opsJSON, &diffJSON, &valJSON,
			&st, &applied, &p.SourceSessionID, &p.SourceRunID, &p.RequestID, &p.RequestHash,
			&created, &resolvedMs); err != nil {
			return nil, "", storageFailed("list proposals")
		}
		// A page stops before the row that would exceed the aggregate
		// byte budget; a single row is always returned even if it
		// alone exceeds the budget.
		rowBytes := len(candJSON) + len(opsJSON) + len(diffJSON) + len(valJSON)
		if len(out) > 0 && pageBytes+rowBytes > work.MaxListPageBytes {
			next = encodeCursor(rowids[len(rowids)-1])
			break
		}
		cand, cerr := work.Decode(candJSON)
		if cerr != nil {
			return nil, "", work.NewRepositoryError(work.CodeStorageFailed, "stored proposal candidate cannot be decoded")
		}
		if err := validateStored(cand); err != nil {
			return nil, "", err
		}
		ops, oerr := work.DecodeOperations(opsJSON)
		if oerr != nil {
			return nil, "", work.NewRepositoryError(work.CodeStorageFailed, "stored proposal operations cannot be decoded")
		}
		diff, validation, derr := decodeProposalEvidence(diffJSON, valJSON)
		if derr != nil {
			return nil, "", derr
		}
		p.Candidate = cand
		p.Operations = ops
		p.Diff = diff
		p.Validation = validation
		p.Status = work.ProposalStatus(st)
		p.AppliedRevisionID = applied.String
		p.CreatedAt = millisToTime(created)
		if resolvedMs.Valid {
			p.ResolvedAt = millisToTime(resolvedMs.Int64)
		}
		out = append(out, p)
		rowids = append(rowids, rowid)
		pageBytes += rowBytes
	}
	if err := rows.Err(); err != nil {
		return nil, "", storageFailed("list proposals")
	}
	if next == "" && len(out) > n {
		out = out[:n]
		next = encodeCursor(rowids[n-1])
	}
	if newest && next != "" {
		next = reverseCursor + next
	}
	if out == nil {
		out = []work.Proposal{}
	}
	return out, next, nil
}

// terminalReplay returns the stored outcome for a proposal that
// already reached a terminal status: the applied revision for an
// applied proposal, or proposal_terminal for rejected/conflicted.
func terminalReplay(ctx context.Context, tx *sql.Tx, prop *work.Proposal) (*work.Proposal, *work.Revision, error) {
	switch prop.Status {
	case work.ProposalApplied:
		rev, err := loadRevisionTx(ctx, tx, prop.AppliedRevisionID)
		if err != nil {
			return nil, nil, err
		}
		return prop, rev, nil
	case work.ProposalRejected, work.ProposalConflicted:
		return nil, nil, &work.RepositoryError{Code: work.CodeProposalTerminal,
			Message:        "proposal already reached a terminal status",
			ProposalID:     prop.ID,
			ProposalStatus: string(prop.Status),
			WorkID:         prop.WorkID}
	default:
		return nil, nil, work.NewRepositoryError(work.CodeStorageFailed, "unknown proposal status")
	}
}

// ApplyProposal applies a pending proposal in one transaction: it
// revalidates the immutable candidate, inserts a revision,
// compare-and-sets the head and marks the proposal applied. A stale
// head commits only pending -> conflicted with no new revision.
// Replaying an applied proposal returns its existing revision even
// after the head advances.
func (s *Store) ApplyProposal(ctx context.Context, proposalID string) (*work.Proposal, *work.Revision, error) {
	if proposalID == "" {
		return nil, nil, work.NewRepositoryError(work.CodeInvalidInput, "proposal ID is required")
	}
	var outProp *work.Proposal
	var outRev *work.Revision
	// staleErr is set by the stale-head branch: the pending ->
	// conflicted update must commit, and the stale_revision error is
	// reported only after the commit succeeds. Returning it from the
	// transaction function would roll the marking back.
	var staleErr error
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		prop, err := loadProposalTx(ctx, tx, proposalID)
		if err != nil {
			return err
		}
		if prop.IsTerminal() {
			p, r, err := terminalReplay(ctx, tx, prop)
			if err != nil {
				return err
			}
			outProp, outRev = p, r
			return nil
		}
		head, err := headRevisionID(ctx, tx, prop.WorkID)
		if err != nil {
			return err
		}
		if err := s.revalidate(ctx, tx, prop.WorkID, prop.Candidate); err != nil {
			return err
		}
		now := s.nowMillis()
		if head != prop.BaseRevisionID {
			res, err := tx.ExecContext(ctx,
				"UPDATE change_proposals SET status = 'conflicted', resolved_at = ? WHERE id = ? AND status = 'pending'",
				now, prop.ID)
			if err != nil {
				return s.mapError(err)
			}
			affected, err := res.RowsAffected()
			if err != nil {
				return storageFailed("mark proposal conflicted")
			}
			if affected != 1 {
				return work.NewRepositoryError(work.CodeProposalTerminal, "proposal changed concurrently")
			}
			prop.Status = work.ProposalConflicted
			prop.ResolvedAt = millisToTime(now)
			outProp = prop
			staleErr = &work.RepositoryError{Code: work.CodeStaleRevision,
				Message:             "proposal base is not the current head",
				ProposalID:          prop.ID,
				ProposalStatus:      string(work.ProposalConflicted),
				WorkID:              prop.WorkID,
				CurrentHeadRevision: head}
			return nil
		}
		revID, err := newID("rev_")
		if err != nil {
			return err
		}
		candJSON, err := definitionJSON(prop.Candidate)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO work_revisions (id, work_id, parent_revision_id, definition_json, change_source, request_id, request_hash, created_at) VALUES (?, ?, ?, ?, 'ai', NULL, NULL, ?)",
			revID, prop.WorkID, prop.BaseRevisionID, candJSON, now); err != nil {
			return s.mapError(err)
		}
		if err := s.injectFault(); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx,
			"UPDATE works SET head_revision_id = ?, updated_at = ? WHERE id = ? AND head_revision_id = ?",
			revID, now, prop.WorkID, prop.BaseRevisionID)
		if err != nil {
			return s.mapError(err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return storageFailed("compare-and-set work head")
		}
		if affected != 1 {
			// The head moved after the check: roll back, leaving
			// the proposal pending and the old head intact. A retry
			// takes the stale path above and marks it conflicted.
			return &work.RepositoryError{Code: work.CodeStaleRevision,
				Message:             "proposal base is not the current head",
				ProposalID:          prop.ID,
				ProposalStatus:      string(work.ProposalPending),
				WorkID:              prop.WorkID,
				CurrentHeadRevision: head}
		}
		res, err = tx.ExecContext(ctx,
			"UPDATE change_proposals SET status = 'applied', applied_revision_id = ?, resolved_at = ? WHERE id = ? AND status = 'pending'",
			revID, now, prop.ID)
		if err != nil {
			return s.mapError(err)
		}
		affected, err = res.RowsAffected()
		if err != nil {
			return storageFailed("mark proposal applied")
		}
		if affected != 1 {
			return work.NewRepositoryError(work.CodeProposalTerminal, "proposal changed concurrently")
		}
		prop.Status = work.ProposalApplied
		prop.AppliedRevisionID = revID
		prop.ResolvedAt = millisToTime(now)
		outProp = prop
		outRev = &work.Revision{ID: revID, WorkID: prop.WorkID, ParentRevisionID: prop.BaseRevisionID,
			Definition: prop.Candidate, Source: work.ChangeSourceAI, CreatedAt: millisToTime(now)}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if staleErr != nil {
		return nil, nil, staleErr
	}
	return outProp, outRev, nil
}

// RejectProposal marks a pending proposal rejected. Repeated rejection
// is idempotent; other terminal statuses conflict.
func (s *Store) RejectProposal(ctx context.Context, proposalID string) (*work.Proposal, error) {
	if proposalID == "" {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "proposal ID is required")
	}
	var out *work.Proposal
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		prop, err := loadProposalTx(ctx, tx, proposalID)
		if err != nil {
			return err
		}
		if prop.Status == work.ProposalRejected {
			out = prop
			return nil
		}
		if prop.IsTerminal() {
			return &work.RepositoryError{Code: work.CodeProposalTerminal,
				Message:        "proposal already reached a terminal status",
				ProposalID:     prop.ID,
				ProposalStatus: string(prop.Status),
				WorkID:         prop.WorkID}
		}
		now := s.nowMillis()
		res, err := tx.ExecContext(ctx,
			"UPDATE change_proposals SET status = 'rejected', resolved_at = ? WHERE id = ? AND status = 'pending'",
			now, prop.ID)
		if err != nil {
			return s.mapError(err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return storageFailed("mark proposal rejected")
		}
		if affected != 1 {
			return work.NewRepositoryError(work.CodeProposalTerminal, "proposal changed concurrently")
		}
		prop.Status = work.ProposalRejected
		prop.ResolvedAt = millisToTime(now)
		out = prop
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
