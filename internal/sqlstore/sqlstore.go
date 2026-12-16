// Package sqlstore keeps the hub's data in SQL and applies its migrations.
// The packages sqlite and postgres open a database for it.
package sqlstore

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"time"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Dialect is what differs between the databases. Statements use $1-style
// placeholders, which both databases take.
type Dialect interface {
	// ByteOrder returns an ORDER BY term that sorts column by its bytes.
	ByteOrder(column string) string
	// RowValue turns a value read from a row table back into the Go type it was written with.
	RowValue(column *sql.ColumnType, value any) any
	// LockMigrations keeps other hub processes out of the migrations until tx ends.
	LockMigrations(ctx context.Context, tx *sql.Tx) error
}

// DB is a hub database and the dialect of its SQL.
type DB struct {
	*sql.DB
	Dialect Dialect
}

// Migrate applies the migrations that db has not seen yet, in file-name order,
// in one transaction. A file is named <version>_<title>.sql.
func Migrate(ctx context.Context, db *DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := db.Dialect.LockMigrations(ctx, tx); err != nil {
		return fmt.Errorf("lock the migrations: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`CREATE TABLE IF NOT EXISTS schema_migrations (version BIGINT PRIMARY KEY, applied_at BIGINT NOT NULL)`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}
	var current int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}

	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	slices.Sort(names)
	for _, name := range names {
		prefix, _, _ := strings.Cut(strings.TrimPrefix(name, "migrations/"), "_")
		version, err := strconv.ParseInt(prefix, 10, 64)
		if err != nil {
			return fmt.Errorf("migration %s: name must start with a number: %w", name, err)
		}
		if version <= current {
			continue
		}
		if err := apply(ctx, tx, name, version); err != nil {
			return fmt.Errorf("migration %s: %w", name, err)
		}
	}
	return tx.Commit()
}

func apply(ctx context.Context, tx *sql.Tx, name string, version int64) error {
	script, err := migrations.ReadFile(name)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, string(script)); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES ($1, $2)`,
		version, time.Now().UnixMilli())
	return err
}
