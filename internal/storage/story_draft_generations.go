package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/rynvaro/loreframe/internal/storydraft"
	"github.com/rynvaro/loreframe/internal/work"
)

const generationSelect = "SELECT attempt,fingerprint,include_worldbook,result_json FROM story_draft_generations"
const generationKey = " WHERE draft_id=? AND request_id=?"

func missingGeneration() error {
	return &storydraft.Error{Code: storydraft.CodeGenerationMissing, Message: "story draft generation does not exist"}
}
func generationFingerprint(i storydraft.Intent) (string, error) {
	if err := i.Validate(); err != nil {
		return "", err
	}
	b, err := json.Marshal(i)
	if err != nil {
		return "", storageFailed("encode generation intent")
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
func scanGeneration(row interface{ Scan(...any) error }) (g storydraft.Generation, hash string, include bool, err error) {
	var attempt string
	var data []byte
	if e := row.Scan(&attempt, &hash, &include, &data); e != nil {
		if errors.Is(e, sql.ErrNoRows) {
			err = missingGeneration()
		} else {
			err = storageFailed("read draft generation")
		}
		return
	}
	if json.Unmarshal(data, &g) != nil {
		err = storageFailed("decode draft generation")
		return
	}
	g.Attempt = attempt
	g.IncludeInitialWorldbook = include
	return
}
func isMissingGeneration(err error) bool {
	var e *storydraft.Error
	return errors.As(err, &e) && e.Code == storydraft.CodeGenerationMissing
}
func checkGenerationID(id, rid string) error {
	if err := validDraftID(id); err != nil {
		return err
	}
	if !work.ValidID(rid) {
		return work.NewRepositoryError(work.CodeInvalidInput, "invalid generation request ID")
	}
	return nil
}
func sameGenerationIntent(stored, want string) error {
	if stored != want {
		return work.NewRepositoryError(work.CodeIdempotencyConflict, "request ID was already used with a different generation intent")
	}
	return nil
}
func (s *Store) FindGeneration(ctx context.Context, id, rid string, i storydraft.Intent) (storydraft.Generation, error) {
	if err := checkGenerationID(id, rid); err != nil {
		return storydraft.Generation{}, err
	}
	want, err := generationFingerprint(i)
	if err != nil {
		return storydraft.Generation{}, err
	}
	g, stored, _, err := scanGeneration(s.db.QueryRowContext(ctx, generationSelect+generationKey, id, rid))
	if err == nil {
		err = sameGenerationIntent(stored, want)
	}
	return g, err
}
func (s *Store) ReadGeneration(ctx context.Context, id, rid string) (storydraft.Generation, error) {
	if err := checkGenerationID(id, rid); err != nil {
		return storydraft.Generation{}, err
	}
	g, _, _, err := scanGeneration(s.db.QueryRowContext(ctx, generationSelect+generationKey, id, rid))
	return g, err
}
func (s *Store) LatestGeneration(ctx context.Context, id string) (storydraft.Generation, error) {
	if err := validDraftID(id); err != nil {
		return storydraft.Generation{}, err
	}
	g, _, _, err := scanGeneration(s.db.QueryRowContext(ctx, generationSelect+" WHERE draft_id=? ORDER BY (status='pending') DESC,seq DESC LIMIT 1", id))
	return g, err
}

func (s *Store) BeginGeneration(ctx context.Context, id, rid string, i storydraft.Intent, resume bool) (out storydraft.Generation, start bool, err error) {
	if err = checkGenerationID(id, rid); err != nil {
		return
	}
	hash, e := generationFingerprint(i)
	if e != nil {
		return out, false, e
	}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		prior, stored, _, e := scanGeneration(tx.QueryRowContext(ctx, generationSelect+generationKey, id, rid))
		exists := e == nil
		if !exists && !isMissingGeneration(e) {
			return e
		}
		if exists {
			if err := sameGenerationIntent(stored, hash); err != nil {
				return err
			}
			if prior.Status != storydraft.Pending || !resume {
				out = prior
				return nil
			}
		} else if resume {
			return missingGeneration()
		}
		d, e := scanDraft(tx.QueryRowContext(ctx, "SELECT "+draftColumns+" FROM story_drafts WHERE id=?", id))
		if e != nil {
			return e
		}
		if d.State != storydraft.Active {
			return &storydraft.Error{Code: storydraft.CodeNotActive, Message: "story draft is no longer active", CurrentVersion: d.Version}
		}
		if d.Version != i.ExpectedVersion {
			return &storydraft.Error{Code: storydraft.CodeVersionConflict, Message: "story draft changed before generation", CurrentVersion: d.Version}
		}
		if d.Content.Brief != i.Brief {
			return work.NewRepositoryError(work.CodeInvalidInput, "generation brief must match the saved draft")
		}
		if !exists {
			if _, _, _, e := scanGeneration(tx.QueryRowContext(ctx, generationSelect+" WHERE draft_id=? AND status='pending'", id)); e == nil {
				return &storydraft.Error{Code: storydraft.CodeGenerationBusy, Message: "resolve the existing pending generation first"}
			} else if !isMissingGeneration(e) {
				return e
			}
			if e := s.admitDraftReceipt(ctx, tx, "generate"); e != nil {
				return e
			}
		}
		attempt, e := newID("init_")
		if e != nil {
			return e
		}
		out = storydraft.Generation{DraftID: id, RequestID: rid, ExpectedVersion: i.ExpectedVersion, Status: storydraft.Pending, Attempt: attempt, IncludeInitialWorldbook: i.IncludeInitialWorldbook, ResumeIntent: &i}
		data, e := encodeGeneration(out)
		if e != nil {
			return e
		}
		if exists {
			_, e = tx.ExecContext(ctx, "UPDATE story_draft_generations SET attempt=?,result_json=? WHERE draft_id=? AND request_id=?", attempt, data, id, rid)
		} else {
			_, e = tx.ExecContext(ctx, "INSERT INTO story_draft_generations (draft_id,request_id,fingerprint,expected_version,include_worldbook,attempt,status,result_json) VALUES (?,?,?,?,?,?,'pending',?)", id, rid, hash, i.ExpectedVersion, i.IncludeInitialWorldbook, attempt, data)
		}
		start = e == nil
		return s.mapError(e)
	})
	if err != nil {
		return storydraft.Generation{}, false, err
	}
	return
}
func encodeGeneration(g storydraft.Generation) (string, error) {
	data, err := json.Marshal(g)
	if err != nil || len(data) > storydraft.MaxReceiptBytes {
		return "", storageFailed("encode bounded generation receipt")
	}
	return string(data), nil
}
func (s *Store) saveGeneration(ctx context.Context, tx *sql.Tx, g *storydraft.Generation) error {
	if g.Status != storydraft.Pending {
		g.ResumeIntent = nil
	}
	data, err := encodeGeneration(*g)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, "UPDATE story_draft_generations SET status=?,result_json=? WHERE draft_id=? AND request_id=? AND attempt=? AND status='pending'", g.Status, data, g.DraftID, g.RequestID, g.Attempt)
	if err != nil {
		return s.mapError(err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return storageFailed("update fenced generation")
	}
	return nil
}
func (s *Store) RecordGenerationRun(ctx context.Context, key storydraft.Generation, ref storydraft.RunRef) (ok bool, err error) {
	if !work.ValidID(ref.SessionID) || !work.ValidID(ref.RunID) {
		return false, storageFailed("invalid generation run identity")
	}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		g, _, _, e := scanGeneration(tx.QueryRowContext(ctx, generationSelect+generationKey, key.DraftID, key.RequestID))
		if e != nil {
			return e
		}
		if g.Attempt != key.Attempt || g.Status != storydraft.Pending {
			return nil
		}
		g.RunRef = &ref
		if e = s.saveGeneration(ctx, tx, &g); e != nil {
			return e
		}
		ok = true
		return nil
	})
	return
}
func (s *Store) FinishGeneration(ctx context.Context, key storydraft.Generation, suggestion *storydraft.Content, failure string) (out storydraft.Generation, err error) {
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		g, _, include, e := scanGeneration(tx.QueryRowContext(ctx, generationSelect+generationKey, key.DraftID, key.RequestID))
		if e != nil {
			return e
		}
		out = g
		if g.Attempt != key.Attempt || g.Status != storydraft.Pending {
			return nil
		}
		if suggestion == nil {
			out.Status = storydraft.Failed
			out.ErrorCode = failure
			return s.saveGeneration(ctx, tx, &out)
		}
		invalid := func() error {
			out.Status = storydraft.Failed
			out.ErrorCode = "invalid_suggestion"
			out.Suggestion = nil
			return s.saveGeneration(ctx, tx, &out)
		}
		if e = storydraft.ValidateSuggestion(*suggestion, include); e != nil {
			return invalid()
		}
		if suggestion.AvatarCatalogID != "" {
			catalog := s.transactionCatalog(ctx, tx, "")
			if catalog == nil {
				return invalid()
			}
			if item, ok := catalog.Lookup(suggestion.AvatarCatalogID); !ok || item.Kind != "image" {
				return invalid()
			}
		}
		d, e := scanDraft(tx.QueryRowContext(ctx, "SELECT "+draftColumns+" FROM story_drafts WHERE id=?", key.DraftID))
		if e != nil {
			return e
		}
		if d.State != storydraft.Active {
			out.Status = storydraft.Cancelled
			return s.saveGeneration(ctx, tx, &out)
		}
		if d.Version != g.ExpectedVersion {
			// The stale suggestion contains only generated content, never a copy
			// of the newer manual draft. The latest saved draft stays authoritative.
			out.Status = storydraft.Stale
			copy := suggestion.Clone()
			out.Suggestion = &copy
			return s.saveGeneration(ctx, tx, &out)
		}
		next := suggestion.Clone()
		next.Brief = d.Content.Brief
		if !include {
			next.InitialWorldbook = d.Content.Clone().InitialWorldbook
		}
		encoded, e := storydraft.EncodeContent(next)
		if e != nil {
			return invalid()
		}
		old, e := storydraft.EncodeContent(d.Content)
		if e != nil {
			return e
		}
		if !bytes.Equal(old, encoded) {
			res, e := tx.ExecContext(ctx, "UPDATE story_drafts SET version=version+1, content_json=?, updated_at=? WHERE id=? AND lifecycle='active' AND version=?", string(encoded), s.nowMillis(), d.ID, d.Version)
			if e != nil {
				return s.mapError(e)
			}
			if n, e := res.RowsAffected(); e != nil || n != 1 {
				return storageFailed("publish fenced generation")
			}
			d.Version++
		}
		if err := s.injectFault(); err != nil {
			return err
		}
		out.Status = storydraft.Succeeded
		out.PublishedVersion = d.Version
		copy := suggestion.Clone()
		out.Suggestion = &copy
		return s.saveGeneration(ctx, tx, &out)
	})
	return
}
func (s *Store) CancelGeneration(ctx context.Context, id, rid string) (out storydraft.Generation, err error) {
	if err = checkGenerationID(id, rid); err != nil {
		return
	}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		g, _, _, e := scanGeneration(tx.QueryRowContext(ctx, generationSelect+generationKey, id, rid))
		if e != nil {
			return e
		}
		if g.Status == storydraft.Pending {
			g.Status = storydraft.Cancelled
			if e = s.saveGeneration(ctx, tx, &g); e != nil {
				return e
			}
		}
		out = g
		return nil
	})
	return
}
func (s *Store) cancelPendingDraftGeneration(ctx context.Context, tx *sql.Tx, id string) error {
	g, _, _, err := scanGeneration(tx.QueryRowContext(ctx, generationSelect+" WHERE draft_id=? AND status='pending'", id))
	if isMissingGeneration(err) {
		return nil
	}
	if err != nil {
		return err
	}
	g.Status = storydraft.Cancelled
	return s.saveGeneration(ctx, tx, &g)
}

var _ storydraft.GenerationRepository = (*Store)(nil)
