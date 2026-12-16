// Package sqlstoretest gives tests fresh hub databases: a SQLite file, and a
// database of their own on the Postgres server of postgres.json.
package sqlstoretest

import (
	"context"
	_ "embed"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/postgres"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/sqlite"
)

//go:embed postgres.json
var postgresFile []byte

// Kind is a kind of database. New creates an empty one for the test and returns
// what opens it, which may be called more than once, as by several hub processes.
type Kind struct {
	Name string
	New  func(t *testing.T) (open func(t *testing.T) *sqlstore.DB)
}

var (
	SQLite   = Kind{Name: "sqlite", New: newSQLite}
	Postgres = Kind{Name: "postgres", New: newPostgres}
	Kinds    = []Kind{SQLite, Postgres}
)

// Run runs test once on every kind of database, each as a subtest.
func Run(t *testing.T, test func(t *testing.T, kind Kind)) {
	for _, kind := range Kinds {
		t.Run(kind.Name, func(t *testing.T) { test(t, kind) })
	}
}

// Migrated returns a new, migrated database of kind.
func Migrated(t *testing.T, kind Kind) *sqlstore.DB {
	t.Helper()
	db := kind.New(t)(t)
	if err := sqlstore.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	return db
}

func newSQLite(t *testing.T) func(t *testing.T) *sqlstore.DB {
	path := filepath.Join(t.TempDir(), "hub.db")
	return func(t *testing.T) *sqlstore.DB {
		t.Helper()
		db, err := sqlite.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
}

// postgresOptions are the settings of postgres.json.
func postgresOptions(t *testing.T) postgres.Options {
	t.Helper()
	var opts postgres.Options
	if err := json.Unmarshal(postgresFile, &opts); err != nil {
		t.Fatalf("postgres.json: %v", err)
	}
	return opts
}

// NewPostgresDatabase creates an empty database on the server of postgres.json
// and returns its settings. The end of the test drops it.
func NewPostgresDatabase(t *testing.T) postgres.Options {
	t.Helper()
	opts := postgresOptions(t)
	server, err := postgres.Open(t.Context(), opts)
	if err != nil {
		t.Fatalf("These tests need the Postgres server of postgres.json; TESTING.md shows how to start one. %v", err)
	}
	t.Cleanup(func() { server.Close() })
	name := "hub_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := server.ExecContext(t.Context(), `CREATE DATABASE `+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// The test's own context is already cancelled during cleanup.
		if _, err := server.ExecContext(context.Background(), `DROP DATABASE `+name+` WITH (FORCE)`); err != nil {
			t.Errorf("drop database %s: %v", name, err)
		}
	})
	opts.Database = name
	return opts
}

func newPostgres(t *testing.T) func(t *testing.T) *sqlstore.DB {
	t.Helper()
	opts := NewPostgresDatabase(t)
	return func(t *testing.T) *sqlstore.DB {
		t.Helper()
		db, err := postgres.Open(t.Context(), opts)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
}
