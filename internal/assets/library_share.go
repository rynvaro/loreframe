package assets

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/rynvaro/loreframe/internal/work"
)

// Share irreversibly promotes an owned asset without rewriting image
// bytes, references, annotations or historical work revisions.
func (l *Library) Share(ctx context.Context, workID, id, requestID string) (Detail, error) {
	if !work.ValidID(workID) || !work.ValidID(requestID) {
		return Detail{}, libraryError("invalid_input")
	}
	frozen, err := json.Marshal([3]string{"share", workID, id})
	if err != nil {
		return Detail{}, libraryError("storage_failed")
	}
	fingerprint := digest(frozen)
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return Detail{}, libraryError("storage_failed")
	}
	defer tx.Rollback()
	rec, err := loadRecord(ctx, tx, workID, id)
	if err != nil {
		if _, ok := l.systemDetail(id); ok {
			return Detail{}, libraryError("asset_scope_conflict")
		}
		return Detail{}, err
	}
	var origin sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT origin_work_id FROM library_assets WHERE catalog_id=?`, id).Scan(&origin); err != nil {
		return Detail{}, libraryError("storage_failed")
	}
	// An already Shared row is visible but only the original owner
	// may replay this particular promotion. No operation record is
	// disclosed by a foreign request.
	if origin.String != workID {
		return Detail{}, libraryError("asset_scope_conflict")
	}
	var kind, oldHash, existing string
	err = tx.QueryRowContext(ctx, `SELECT kind,fingerprint,coalesce(catalog_id,'') FROM library_operations WHERE request_id=?`, requestID).Scan(&kind, &oldHash, &existing)
	if err == nil {
		if kind != "share" || oldHash != fingerprint || existing != id {
			return Detail{}, libraryError("asset_operation_conflict")
		}
		return rec.Detail, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Detail{}, libraryError("storage_failed")
	}
	if rec.Scope.Kind != "story" {
		return Detail{}, libraryError("asset_scope_conflict")
	}
	result, err := tx.ExecContext(ctx, `UPDATE library_assets SET owner_work_id=NULL WHERE catalog_id=? AND owner_work_id=?`, id, workID)
	if err != nil {
		return Detail{}, libraryError("storage_failed")
	}
	changed, err := result.RowsAffected()
	if err != nil || changed != 1 {
		return Detail{}, libraryError("storage_failed")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO library_operations(request_id,kind,fingerprint,catalog_id) VALUES(?,'share',?,?)`, requestID, fingerprint, id); err != nil {
		return Detail{}, libraryError("storage_failed")
	}
	shared, err := loadRecord(ctx, tx, "", id)
	if err != nil {
		return Detail{}, err
	}
	if err := tx.Commit(); err != nil {
		return Detail{}, libraryError("storage_failed")
	}
	return shared.Detail, nil
}
