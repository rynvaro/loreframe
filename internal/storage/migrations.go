// Package storage is the SQLite implementation of the work
// Repository (D7 section 3). It owns numbered transactional
// migrations, the three business tables and the atomic use-case
// transactions. Domain computation and candidate validation happen in
// internal/work before the short transaction; the transaction rechecks
// the exact validated candidate and all mutable preconditions. No
// model is ever called inside a transaction.
package storage

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// LatestSchemaVersion is the newest migration the code understands.
// A database reporting a newer version fails startup clearly.
const LatestSchemaVersion = 6

// schemaVersionKey is the schema_meta key holding the version.
const schemaVersionKey = "version"

// migration is one numbered script, applied in number order inside
// its own transaction.
type migration struct {
	version int
	name    string
	sql     string
}

// loadMigrations reads the embedded scripts in number order.
func loadMigrations() ([]migration, error) {
	entries, err := migrationFS.ReadDir("migrations")
	if err != nil {
		return nil, fmt.Errorf("storage: read migrations: %w", err)
	}
	var out []migration
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		num, err := strconv.Atoi(strings.SplitN(e.Name(), "_", 2)[0])
		if err != nil {
			return nil, fmt.Errorf("storage: migration %q has no numeric prefix", e.Name())
		}
		data, err := migrationFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			return nil, fmt.Errorf("storage: read migration %q: %w", e.Name(), err)
		}
		out = append(out, migration{version: num, name: e.Name(), sql: string(data)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	for i := 1; i < len(out); i++ {
		if out[i].version == out[i-1].version {
			return nil, fmt.Errorf("storage: duplicate migration version %d", out[i].version)
		}
	}
	if len(out) == 0 || out[len(out)-1].version != LatestSchemaVersion {
		last := 0
		if len(out) > 0 {
			last = out[len(out)-1].version
		}
		return nil, fmt.Errorf("storage: migrations end at version %d, want latest %d",
			last, LatestSchemaVersion)
	}
	return out, nil
}

// currentSchemaVersion reads the recorded version. A missing
// schema_meta table means a fresh database at version 0.
func currentSchemaVersion(ctx context.Context, db *sql.DB) (int, error) {
	var exists int
	if err := db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema_meta'").Scan(&exists); err != nil {
		return 0, fmt.Errorf("storage: check schema metadata: %w", err)
	}
	if exists == 0 {
		return 0, nil
	}
	var value string
	err := db.QueryRowContext(ctx,
		"SELECT value FROM schema_meta WHERE key = ?", schemaVersionKey).Scan(&value)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("storage: read schema version: %w", err)
	}
	v, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("storage: schema version %q is not a number", value)
	}
	return v, nil
}

// Migrate brings db up to LatestSchemaVersion. Each pending script
// runs in its own transaction and records its version; an unknown
// newer schema fails clearly instead of being silently used.
func Migrate(ctx context.Context, db *sql.DB) error {
	current, err := currentSchemaVersion(ctx, db)
	if err != nil {
		return err
	}
	if current > LatestSchemaVersion {
		return fmt.Errorf("storage: database schema version %d is newer than supported %d; upgrade the service",
			current, LatestSchemaVersion)
	}
	if current == LatestSchemaVersion {
		return nil
	}
	migrations, err := loadMigrations()
	if err != nil {
		return err
	}
	for _, m := range migrations {
		if m.version <= current {
			continue
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("storage: begin migration %d: %w", m.version, err)
		}
		if _, err := tx.ExecContext(ctx, m.sql); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("storage: apply migration %d (%s): %w", m.version, m.name, err)
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO schema_meta (key, value) VALUES (?, ?) "+
				"ON CONFLICT(key) DO UPDATE SET value = excluded.value",
			schemaVersionKey, strconv.Itoa(m.version)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("storage: record migration %d: %w", m.version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("storage: commit migration %d: %w", m.version, err)
		}
	}
	return nil
}
