// Package postgres opens the hub database on a Postgres server. Several hub processes may share it.
package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
)

// migrationsLock is the advisory lock that one hub process at a time holds while it migrates.
const migrationsLock = 0x6b7368756232

// Options say where the database is. An empty SSLMode leaves the driver's default, prefer.
type Options struct {
	Host     string
	Port     int
	Database string
	User     string
	Password string
	SSLMode  string
}

// Open connects to the database of opts.
func Open(ctx context.Context, opts Options) (*sqlstore.DB, error) {
	address := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(opts.User, opts.Password),
		Host:   net.JoinHostPort(opts.Host, strconv.Itoa(opts.Port)),
		Path:   "/" + opts.Database,
	}
	if opts.SSLMode != "" {
		address.RawQuery = url.Values{"sslmode": {opts.SSLMode}}.Encode()
	}
	config, err := pgx.ParseConfig(address.String())
	if err != nil {
		// The driver's error may quote the address, password included.
		return nil, fmt.Errorf("the Postgres settings of %s:%d are not valid", opts.Host, opts.Port)
	}
	db := stdlib.OpenDB(*config)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("connect to Postgres at %s:%d, database %s: %w", opts.Host, opts.Port, opts.Database, err)
	}
	return &sqlstore.DB{DB: db, Dialect: dialect{}}, nil
}

type dialect struct{}

// ByteOrder makes column sort by its bytes, as SQLite does, and not by the database's locale.
func (dialect) ByteOrder(column string) string {
	return column + ` COLLATE "C"`
}

func (dialect) RowValue(_ *sql.ColumnType, value any) any {
	if value, ok := value.(time.Time); ok {
		return value.UTC()
	}
	return value
}

func (dialect) LockMigrations(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(migrationsLock))
	return err
}
