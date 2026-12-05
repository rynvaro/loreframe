package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/rynvaro/loreframe/internal/work"

	sqlite "modernc.org/sqlite"
)

// SQLite primary result codes (low byte of the extended code). Used
// to distinguish lock contention from semantic conflicts without
// importing the driver's internal library package.
const (
	sqliteBusy       = 5
	sqliteLocked     = 6
	sqliteConstraint = 19
)

// DefaultBusyTimeout is the bounded time SQLite waits on a locked
// database before reporting busy (D7 section 3).
const DefaultBusyTimeout = 5 * time.Second

// Store is a SQLite-backed work.Repository. It holds a single
// serialized writer path: one connection, foreign keys on, WAL for
// file-backed databases and a bounded busy timeout. All writes go
// through short transactions; domain computation happens before the
// transaction in internal/work.
//
// Catalog is optional: when set, the transaction revalidates the exact
// candidate against the approved catalog; when nil, revalidation is
// structural only. Durable acceptance in production must always use
// the real catalog (the WorkService validates fully before the
// transaction either way).
type Store struct {
	db      *sql.DB
	catalog work.Catalog
	now     func() time.Time
	busyMs  int
	fault   func() error
}

// Option configures a Store.
type Option func(*Store)

// WithCatalog sets the approved catalog used for in-transaction
// candidate revalidation.
func WithCatalog(c work.Catalog) Option {
	return func(s *Store) { s.catalog = c }
}

// WithBusyTimeout overrides the SQLite busy timeout.
func WithBusyTimeout(d time.Duration) Option {
	return func(s *Store) { s.busyMs = int(d.Milliseconds()) }
}

// WithClock overrides the clock (tests only).
func WithClock(clock func() time.Time) Option {
	return func(s *Store) { s.now = clock }
}

// dsn builds the SQLite DSN for path with the pragmas D7 requires on
// every connection: foreign keys, WAL for file-backed databases and a
// bounded busy timeout. The path is made absolute first: a relative
// path in a file: URI is rejected by SQLite's URI parser.
func dsn(path string, busyMs int) string {
	if path == ":memory:" {
		return fmt.Sprintf("file::memory:?_pragma=foreign_keys(1)&_pragma=busy_timeout(%d)", busyMs)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	u := &url.URL{Scheme: "file", Path: abs}
	q := u.Query()
	q.Set("_pragma", "foreign_keys(1)")
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyMs))
	q.Add("_pragma", "journal_mode(WAL)")
	u.RawQuery = q.Encode()
	return u.String()
}

// Open opens (creating parent directories as needed) and migrates the
// SQLite database at path, then returns a Store. An unknown newer
// schema fails clearly.
func Open(ctx context.Context, path string, opts ...Option) (*Store, error) {
	s := &Store{now: time.Now, busyMs: int(DefaultBusyTimeout.Milliseconds())}
	for _, o := range opts {
		o(s)
	}
	if dir := filepath.Dir(path); path != ":memory:" && dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("storage: create database directory: %w", err)
		}
	}
	db, err := sql.Open("sqlite", dsn(path, s.busyMs))
	if err != nil {
		return nil, fmt.Errorf("storage: open database: %w", err)
	}
	// One connection is enough for the single-user loopback service
	// and keeps SQLite locking behavior simple: transactions serialize
	// through the pool instead of deadlocking on nested queries.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("storage: ping database: %w", err)
	}
	if err := Migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	s.db = db
	return s, nil
}

// Close closes the database. In-flight transactions finish first.
func (s *Store) Close() error {
	return s.db.Close()
}

// Ping reports whether the database still answers.
func (s *Store) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}

// DB exposes the underlying handle for the health endpoint. Callers
// must not run writes against it; all durable operations go through
// the Repository methods.
func (s *Store) DB() *sql.DB {
	return s.db
}

// newID allocates a host-generated opaque ID with a kind prefix.
func newID(prefix string) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("storage: random ID: %w", err)
	}
	return prefix + hex.EncodeToString(b[:]), nil
}

// nowMillis returns the current UTC Unix millisecond timestamp.
func (s *Store) nowMillis() int64 {
	return s.now().UTC().UnixMilli()
}

// millisToTime converts a stored Unix millisecond timestamp.
func millisToTime(ms int64) time.Time {
	return time.UnixMilli(ms).UTC()
}

// nullString maps an empty request ID to SQL NULL so the partial
// unique indexes only apply where request metadata is present.
func nullString(v string) sql.NullString {
	if v == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: v, Valid: true}
}

// inTx runs fn in a transaction, rolling back on any error or panic.
// The deferred rollback runs unconditionally: a panic inside fn must
// not strand the sole pooled connection. The rollback after a
// successful commit reports ErrTxDone and is ignored. The function
// must use only tx for queries: the single connection is held by the
// transaction, so a nested s.db query would deadlock.
func (s *Store) inTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return s.mapError(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return s.mapError(err)
	}
	return nil
}

// injectFault is the test-only fault injection point, called inside
// write transactions after the revision insert and before the head
// compare-and-set. Production code leaves fault nil.
func (s *Store) injectFault() error {
	if s.fault != nil {
		return s.fault()
	}
	return nil
}

// isBusy reports whether err is SQLite lock contention (busy or
// locked). Busy is a storage failure, never a semantic conflict.
func isBusy(err error) bool {
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() & 0xFF {
		case sqliteBusy, sqliteLocked:
			return true
		}
	}
	return false
}

// isConstraint reports whether err is a SQLite constraint violation.
func isConstraint(err error) bool {
	var se *sqlite.Error
	if errors.As(err, &se) {
		return se.Code()&0xFF == sqliteConstraint
	}
	return false
}

// mapError converts a driver error to a RepositoryError. Lock
// contention and constraint violations are storage failures; a
// context error is passed through unchanged.
func (s *Store) mapError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if isBusy(err) {
		return work.NewRepositoryError(work.CodeStorageFailed, "database is busy")
	}
	if isConstraint(err) {
		return work.NewRepositoryError(work.CodeStorageFailed, "database constraint violated")
	}
	var re *work.RepositoryError
	if errors.As(err, &re) {
		return re
	}
	var ve *work.ValidationError
	if errors.As(err, &ve) {
		return ve
	}
	return work.NewRepositoryError(work.CodeStorageFailed, "database operation failed")
}

// storageFailed wraps an unexpected failure as storage_failed without
// leaking driver internals.
func storageFailed(op string) *work.RepositoryError {
	return work.NewRepositoryError(work.CodeStorageFailed, op+" failed")
}

// checkRequestID validates request metadata at the repository
// boundary. An empty ID means no idempotency record: the low-level
// repository permits it for direct use, but the WorkService requires
// a nonempty bounded request ID for every durable write, so
// service-level callers always carry identity.
func checkRequestID(requestID, requestHash string) error {
	if len(requestID) > work.MaxRequestIDLength {
		return work.NewRepositoryError(work.CodeInvalidInput, "request ID is too long")
	}
	if (requestID == "") != (requestHash == "") {
		return work.NewRepositoryError(work.CodeInvalidInput, "request ID and hash must be present together")
	}
	return nil
}

// definitionJSON returns the canonical JSON of a definition for
// storage. The definition must already be validated.
func definitionJSON(def *work.WorkDefinition) ([]byte, error) {
	if def == nil {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "definition is required")
	}
	data, err := json.Marshal(def)
	if err != nil {
		return nil, work.NewRepositoryError(work.CodeInvalidWork, "definition cannot be serialized")
	}
	return data, nil
}
