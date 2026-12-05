package player

import (
	"context"
	"errors"

	"github.com/rynvaro/loreframe/internal/work"
)

// Revision is one immutable authored revision: an exact work and
// revision pair with its pinned definition. The definition must not
// be mutated after publication; the player service treats it as
// read-only for the lifetime of every session pinned to it.
type Revision struct {
	WorkID     string
	RevisionID string
	Definition *work.WorkDefinition
}

// ErrRevisionNotFound is returned by a RevisionReader when the
// requested work/revision pair does not exist. The service maps it
// to CodeRevisionNotFound.
var ErrRevisionNotFound = errors.New("player: revision not found")

// RevisionReader is the narrow work repository port the player
// service reads pinned revisions through. T04 implements it with
// SQLite; tests use a fake fixture. The reader must return
// immutable revisions: the same work/revision pair always yields
// the same definition, and the definition is never mutated after
// it is returned.
//
// The service enforces the immutable-return contract by
// composition: Start checks that the returned revision carries the
// exact requested work/revision identity, validates the definition
// once, and treats it as read-only from then on. All mutable state
// is staged on copies of the definition's default values, never on
// the definition itself.
type RevisionReader interface {
	// ReadRevision returns the exact work/revision pair, or
	// ErrRevisionNotFound (wrapped or not) when it does not exist.
	ReadRevision(ctx context.Context, workID, revisionID string) (*Revision, error)
}
