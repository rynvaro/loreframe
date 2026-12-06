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

const draftColumns = "id, version, lifecycle, content_json, created_at, updated_at, coalesce(work_id,''), coalesce(revision_id,'')"

func scanDraft(row interface{ Scan(...any) error }) (storydraft.Draft, error) {
	var d storydraft.Draft
	var content []byte
	var created, updated int64
	err := row.Scan(&d.ID, &d.Version, &d.State, &content, &created, &updated, &d.WorkID, &d.RevisionID)
	if errors.Is(err, sql.ErrNoRows) {
		return d, &storydraft.Error{Code: storydraft.CodeNotFound, Message: "story draft does not exist"}
	}
	if err != nil || json.Unmarshal(content, &d.Content) != nil {
		return storydraft.Draft{}, storageFailed("read story draft")
	}
	d.CreatedAt, d.UpdatedAt = millisToTime(created), millisToTime(updated)
	return d, nil
}

func validDraftID(id string) error {
	if !work.ValidID(id) {
		return work.NewRepositoryError(work.CodeInvalidInput, "invalid draft ID")
	}
	return nil
}

func (s *Store) ReadDraft(ctx context.Context, id string) (storydraft.Draft, error) {
	if err := validDraftID(id); err != nil {
		return storydraft.Draft{}, err
	}
	return scanDraft(s.db.QueryRowContext(ctx, "SELECT "+draftColumns+" FROM story_drafts WHERE id=?", id))
}

func (s *Store) ListDrafts(ctx context.Context) ([]storydraft.Draft, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+draftColumns+" FROM story_drafts WHERE lifecycle='active' ORDER BY updated_at DESC,id LIMIT ?", storydraft.MaxDrafts)
	if err != nil {
		return nil, s.mapError(err)
	}
	defer rows.Close()
	out := make([]storydraft.Draft, 0)
	for rows.Next() {
		d, err := scanDraft(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, s.mapError(err)
	}
	return out, nil
}

type draftCommand struct {
	kind, scope, requestID string
	version                int64
	content                storydraft.Content
}

func (s *Store) CreateDraft(ctx context.Context, requestID string) (storydraft.Draft, error) {
	return s.executeDraft(ctx, draftCommand{kind: "create", requestID: requestID})
}
func (s *Store) SaveDraft(ctx context.Context, id, requestID string, version int64, content storydraft.Content) (storydraft.Draft, error) {
	return s.executeDraft(ctx, draftCommand{kind: "save", scope: id, requestID: requestID, version: version, content: content})
}
func (s *Store) DiscardDraft(ctx context.Context, id, requestID string, version int64) (storydraft.Draft, error) {
	return s.executeDraft(ctx, draftCommand{kind: "discard", scope: id, requestID: requestID, version: version})
}
func (s *Store) ConfirmDraft(ctx context.Context, id, requestID string, version int64) (storydraft.Draft, error) {
	return s.executeDraft(ctx, draftCommand{kind: "confirm", scope: id, requestID: requestID, version: version})
}

// executeDraft checks durable identity before consulting the mutable draft.
// The mutation and its bounded replay receipt commit together.
func (s *Store) executeDraft(ctx context.Context, cmd draftCommand) (storydraft.Draft, error) {
	if !work.ValidID(cmd.requestID) {
		return storydraft.Draft{}, work.NewRepositoryError(work.CodeInvalidInput, "invalid request ID")
	}
	if cmd.kind != "create" {
		if err := validDraftID(cmd.scope); err != nil {
			return storydraft.Draft{}, err
		}
		if cmd.version < 1 {
			return storydraft.Draft{}, work.NewRepositoryError(work.CodeInvalidInput, "expectedVersion must be a positive integer")
		}
	}
	encoded, err := storydraft.EncodeContent(cmd.content)
	if err != nil {
		return storydraft.Draft{}, err
	}
	contentJSON, err := json.Marshal(struct {
		Version int64
		Content json.RawMessage
	}{cmd.version, encoded})
	if err != nil {
		return storydraft.Draft{}, storageFailed("fingerprint draft command")
	}
	sum := sha256.Sum256(contentJSON)
	fingerprint := hex.EncodeToString(sum[:])
	var out storydraft.Draft
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		var hash string
		var receipt []byte
		err := tx.QueryRowContext(ctx, "SELECT fingerprint,result_json FROM story_draft_operations WHERE kind=? AND scope=? AND request_id=?",
			cmd.kind, cmd.scope, cmd.requestID).Scan(&hash, &receipt)
		if err == nil {
			if hash != fingerprint {
				return work.NewRepositoryError(work.CodeIdempotencyConflict, "request ID was already used with different content")
			}
			if json.Unmarshal(receipt, &out) != nil {
				return storageFailed("read draft operation receipt")
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return s.mapError(err)
		}
		if err := s.admitDraftReceipt(ctx, tx, cmd.kind); err != nil {
			return err
		}
		if cmd.kind == "create" {
			out, err = s.insertStoryDraft(ctx, tx)
		} else {
			out, err = s.mutateStoryDraft(ctx, tx, cmd, encoded)
		}
		if err != nil {
			return err
		}
		receipt, err = json.Marshal(out)
		if err != nil || len(receipt) > storydraft.MaxReceiptBytes {
			return storageFailed("encode bounded draft operation receipt")
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO story_draft_operations (kind,scope,request_id,fingerprint,draft_id,result_json) VALUES (?,?,?,?,?,?)",
			cmd.kind, cmd.scope, cmd.requestID, fingerprint, out.ID, string(receipt))
		return s.mapError(err)
	})
	if err != nil {
		return storydraft.Draft{}, err
	}
	return out, nil
}

// admitDraftReceipt runs in the write transaction after exact replay lookup.
// The invariant is successful receipts + active drafts <= MaxOperations.
// Creating a draft needs two slots (creation and a future terminal receipt);
// a save needs one. Confirming or discarding an active draft shifts its
// reservation to a receipt in the same transaction.
func (s *Store) admitDraftReceipt(ctx context.Context, tx *sql.Tx, kind string) error {
	var receipts int
	if err := tx.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM story_draft_operations)+(SELECT count(*) FROM story_draft_generations)").Scan(&receipts); err != nil {
		return s.mapError(err)
	}
	required := receipts + 1
	if kind == "create" || kind == "save" || kind == "generate" {
		var active int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM story_drafts WHERE lifecycle='active'").Scan(&active); err != nil {
			return s.mapError(err)
		}
		required += active
		if kind == "create" {
			required++
		}
	}
	if required > storydraft.MaxOperations {
		message := "story draft operation capacity is exhausted"
		if kind == "create" || kind == "save" || kind == "generate" {
			message += "; existing saved drafts can still be confirmed or discarded"
		}
		return &storydraft.Error{Code: storydraft.CodeCapacity, Message: message}
	}
	return nil
}

func (s *Store) insertStoryDraft(ctx context.Context, tx *sql.Tx) (storydraft.Draft, error) {
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM story_drafts").Scan(&count); err != nil {
		return storydraft.Draft{}, s.mapError(err)
	}
	if count >= storydraft.MaxDrafts {
		return storydraft.Draft{}, &storydraft.Error{Code: storydraft.CodeCapacity, Message: "story draft capacity is exhausted"}
	}
	id, err := newID("draft_")
	if err != nil {
		return storydraft.Draft{}, err
	}
	now := s.nowMillis()
	_, err = tx.ExecContext(ctx, "INSERT INTO story_drafts (id,lifecycle,version,content_json,created_at,updated_at) VALUES (?,'active',1,'{}',?,?)", id, now, now)
	if err != nil {
		return storydraft.Draft{}, s.mapError(err)
	}
	return storydraft.Draft{ID: id, State: storydraft.Active, Version: 1, CreatedAt: millisToTime(now), UpdatedAt: millisToTime(now)}, nil
}

func (s *Store) mutateStoryDraft(ctx context.Context, tx *sql.Tx, cmd draftCommand, encoded []byte) (storydraft.Draft, error) {
	d, err := scanDraft(tx.QueryRowContext(ctx, "SELECT "+draftColumns+" FROM story_drafts WHERE id=?", cmd.scope))
	if err != nil {
		return d, err
	}
	if d.State != storydraft.Active {
		return d, &storydraft.Error{Code: storydraft.CodeNotActive, Message: "story draft is no longer active", CurrentVersion: d.Version}
	}
	if d.Version != cmd.version {
		return d, &storydraft.Error{Code: storydraft.CodeVersionConflict, Message: "story draft changed; read the latest version before retrying", CurrentVersion: d.Version}
	}
	now := s.nowMillis()
	switch cmd.kind {
	case "save":
		if cmd.content.AvatarCatalogID != "" {
			catalog := s.transactionCatalog(ctx, tx, "")
			if catalog == nil {
				return d, work.NewRepositoryError(work.CodeInvalidInput, "avatar is not available")
			}
			if item, ok := catalog.Lookup(cmd.content.AvatarCatalogID); !ok || item.Kind != "image" {
				return d, work.NewRepositoryError(work.CodeInvalidInput, "avatar is not available")
			}
		}
		prior, err := storydraft.EncodeContent(d.Content)
		if err != nil {
			return d, storageFailed("encode prior story draft")
		}
		if bytes.Equal(prior, encoded) {
			return d, nil
		}
		d.Content = cmd.content.Clone()
		d.Version++
	case "discard":
		d.State = storydraft.Discarded
	case "confirm":
		def, err := d.Content.InitialDefinition()
		if err != nil {
			return d, err
		}
		data, err := definitionJSON(def)
		if err != nil {
			return d, err
		}
		w, rev, err := s.insertInitialWork(ctx, tx, work.CreateWorkRequest{Definition: def}, data)
		if err != nil {
			return d, err
		}
		if err := s.injectFault(); err != nil {
			return d, err
		}
		d.State, d.WorkID, d.RevisionID = storydraft.Converted, w.ID, rev.ID
	}
	d.UpdatedAt = millisToTime(now)
	data := encoded
	if cmd.kind != "save" {
		data, err = storydraft.EncodeContent(d.Content)
		if err != nil {
			return d, storageFailed("encode story draft")
		}
	}
	res, err := tx.ExecContext(ctx, "UPDATE story_drafts SET lifecycle=?,version=?,content_json=?,updated_at=?,work_id=?,revision_id=? WHERE id=? AND lifecycle='active' AND version=?",
		d.State, d.Version, string(data), now, nullString(d.WorkID), nullString(d.RevisionID), d.ID, cmd.version)
	if err != nil {
		return d, s.mapError(err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return d, storageFailed("update story draft")
	}
	if d.State != storydraft.Active {
		if err := s.cancelPendingDraftGeneration(ctx, tx, d.ID); err != nil {
			return d, err
		}
	}
	return d, nil
}

var _ storydraft.Repository = (*Store)(nil)
