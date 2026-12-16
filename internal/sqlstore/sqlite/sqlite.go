// Package sqlite opens the hub database in a SQLite file. SQLite allows one hub process only.
package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	_ "modernc.org/sqlite"
)

// Open opens the SQLite database file at path, creating it when missing.
func Open(path string) (*sqlstore.DB, error) {
	pragmas := url.Values{"_pragma": {"busy_timeout(5000)", "journal_mode(WAL)"}}
	db, err := sql.Open("sqlite", "file:"+path+"?"+pragmas.Encode())
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return &sqlstore.DB{DB: db, Dialect: dialect{}}, nil
}

type dialect struct{}

// ByteOrder keeps column as it is: SQLite compares text by its bytes unless told otherwise.
func (dialect) ByteOrder(column string) string {
	return column
}

func (dialect) RowValue(column *sql.ColumnType, value any) any {
	switch value := value.(type) {
	case int64:
		// SQLite keeps a BOOLEAN as 0 or 1.
		if column.DatabaseTypeName() == "BOOLEAN" {
			return value != 0
		}
	case time.Time:
		return value.UTC()
	}
	return value
}

// LockMigrations has nothing to do: a SQLite file has one hub process.
func (dialect) LockMigrations(context.Context, *sql.Tx) error {
	return nil
}
