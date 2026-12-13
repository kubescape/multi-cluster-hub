package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

// RowTables are the tables of the migrations that hold rows derived from objects.
var RowTables = []string{"config_scan_controls", "config_scan_summaries", "vuln_summaries"}

const (
	keyColumns = `cluster_id, api_group, api_version, resource, namespace, name`
	whereKey   = `cluster_id = ? AND api_group = ? AND api_version = ? AND resource = ? AND namespace = ? AND name = ?`

	upsertObject = `INSERT INTO objects (` + keyColumns + `, checksum, resource_version, synced_at, blob_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (` + keyColumns + `) DO UPDATE SET
			checksum = excluded.checksum, resource_version = excluded.resource_version,
			synced_at = excluded.synced_at, blob_id = excluded.blob_id`
	selectObjects = `SELECT ` + keyColumns + `, checksum, resource_version, synced_at, blob_id FROM objects`
)

var (
	identifier  = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	isKeyColumn = map[string]bool{
		"cluster_id": true, "api_group": true, "api_version": true, "resource": true, "namespace": true, "name": true,
	}
)

// Index keeps the metadata of objects in the objects table and their rows in the row tables.
// A row table has the key columns of objects, then one column per row value.
type Index struct {
	db        *sql.DB
	rowTables []string
}

var _ hub.Index = (*Index)(nil)

// NewIndex returns an index that keeps rows in rowTables, which must exist.
func NewIndex(db *sql.DB, rowTables []string) (*Index, error) {
	for _, table := range rowTables {
		if !identifier.MatchString(table) {
			return nil, fmt.Errorf("row table %q is not a valid name", table)
		}
	}
	return &Index{db: db, rowTables: slices.Clone(rowTables)}, nil
}

func keyArgs(key hub.ObjectKey) []any {
	return []any{string(key.Cluster), key.Kind.Group, key.Kind.Version, key.Kind.Resource, key.Namespace, key.Name}
}

type statement struct {
	query string
	args  []any
}

func (x *Index) Upsert(ctx context.Context, meta hub.ObjectMeta, rows []hub.Row) error {
	key := keyArgs(meta.Key)
	inserts := make([]statement, len(rows))
	for i, row := range rows {
		insert, err := x.insertRow(key, row)
		if err != nil {
			return err
		}
		inserts[i] = insert
	}

	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	object := append(slices.Clone(key), meta.Checksum, meta.ResourceVersion, meta.SyncedAt.UnixMilli(), meta.BlobID)
	if _, err := tx.ExecContext(ctx, upsertObject, object...); err != nil {
		return err
	}
	if err := x.deleteRows(ctx, tx, whereKey, key); err != nil {
		return err
	}
	for i, insert := range inserts {
		if _, err := tx.ExecContext(ctx, insert.query, insert.args...); err != nil {
			return fmt.Errorf("row of table %s: %w", rows[i].Table, err)
		}
	}
	return tx.Commit()
}

// insertRow builds the insert of one row. Table and column names go into the
// statement as text, so both are checked first.
func (x *Index) insertRow(key []any, row hub.Row) (statement, error) {
	if !slices.Contains(x.rowTables, row.Table) {
		return statement{}, fmt.Errorf("%q is not a row table", row.Table)
	}
	columns := slices.Sorted(maps.Keys(row.Values))
	args := slices.Clone(key)
	for _, column := range columns {
		if !identifier.MatchString(column) || isKeyColumn[column] {
			return statement{}, fmt.Errorf("row of table %s: %q cannot be a value name", row.Table, column)
		}
		switch value := row.Values[column].(type) {
		case string, int64, float64, bool:
			args = append(args, value)
		case time.Time:
			// Postgres keeps microseconds; the cut makes both databases return the same time.
			args = append(args, value.UTC().Truncate(time.Microsecond))
		default:
			return statement{}, fmt.Errorf("row of table %s: value %s has the type %T", row.Table, column, value)
		}
	}
	query := `INSERT INTO ` + row.Table + ` (` + strings.Join(append([]string{keyColumns}, columns...), ", ") + `)
		VALUES (?` + strings.Repeat(", ?", len(args)-1) + `)`
	return statement{query: query, args: args}, nil
}

func (x *Index) deleteRows(ctx context.Context, tx *sql.Tx, where string, args []any) error {
	for _, table := range x.rowTables {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE `+where, args...); err != nil {
			return fmt.Errorf("rows of table %s: %w", table, err)
		}
	}
	return nil
}

// remove deletes the matching objects together with their rows.
func (x *Index) remove(ctx context.Context, where string, args []any) error {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := x.deleteRows(ctx, tx, where, args); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM objects WHERE `+where, args...); err != nil {
		return err
	}
	return tx.Commit()
}

func (x *Index) Delete(ctx context.Context, key hub.ObjectKey) error {
	return x.remove(ctx, whereKey, keyArgs(key))
}

func (x *Index) Purge(ctx context.Context, cluster hub.ClusterID) error {
	return x.remove(ctx, `cluster_id = ?`, []any{string(cluster)})
}

func scanMeta(row interface{ Scan(...any) error }) (hub.ObjectMeta, error) {
	var (
		meta     hub.ObjectMeta
		syncedAt int64
	)
	key := &meta.Key
	err := row.Scan(&key.Cluster, &key.Kind.Group, &key.Kind.Version, &key.Kind.Resource, &key.Namespace, &key.Name,
		&meta.Checksum, &meta.ResourceVersion, &syncedAt, &meta.BlobID)
	meta.SyncedAt = time.UnixMilli(syncedAt)
	return meta, err
}

func (x *Index) Get(ctx context.Context, key hub.ObjectKey) (hub.ObjectMeta, error) {
	meta, err := scanMeta(x.db.QueryRowContext(ctx, selectObjects+` WHERE `+whereKey, keyArgs(key)...))
	if errors.Is(err, sql.ErrNoRows) {
		return hub.ObjectMeta{}, hub.ErrNotFound
	}
	return meta, err
}

func (x *Index) List(ctx context.Context, cluster hub.ClusterID, kind hub.Kind) ([]hub.ObjectMeta, error) {
	rows, err := x.db.QueryContext(ctx,
		selectObjects+` WHERE cluster_id = ? AND api_group = ? AND api_version = ? AND resource = ? ORDER BY namespace, name`,
		string(cluster), kind.Group, kind.Version, kind.Resource)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var metas []hub.ObjectMeta
	for rows.Next() {
		meta, err := scanMeta(rows)
		if err != nil {
			return nil, err
		}
		metas = append(metas, meta)
	}
	return metas, rows.Err()
}

func (x *Index) Counts(ctx context.Context, cluster hub.ClusterID) (map[hub.Kind]int, error) {
	rows, err := x.db.QueryContext(ctx,
		`SELECT api_group, api_version, resource, COUNT(*) FROM objects WHERE cluster_id = ?
		GROUP BY api_group, api_version, resource`, string(cluster))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[hub.Kind]int{}
	for rows.Next() {
		var (
			kind  hub.Kind
			count int
		)
		if err := rows.Scan(&kind.Group, &kind.Version, &kind.Resource, &count); err != nil {
			return nil, err
		}
		counts[kind] = count
	}
	return counts, rows.Err()
}

func (x *Index) NewestSync(ctx context.Context, cluster hub.ClusterID) (time.Time, error) {
	var newest sql.NullInt64
	err := x.db.QueryRowContext(ctx, `SELECT MAX(synced_at) FROM objects WHERE cluster_id = ?`, string(cluster)).Scan(&newest)
	if err != nil || !newest.Valid {
		return time.Time{}, err
	}
	return time.UnixMilli(newest.Int64), nil
}

func (x *Index) Rows(ctx context.Context, cluster hub.ClusterID, table string) ([]hub.Row, error) {
	if !slices.Contains(x.rowTables, table) {
		return nil, fmt.Errorf("%q is not a row table", table)
	}
	rows, err := x.db.QueryContext(ctx, `SELECT * FROM `+table+` WHERE cluster_id = ?`, string(cluster))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.ColumnTypes()
	if err != nil {
		return nil, err
	}
	values := make([]any, len(columns))
	targets := make([]any, len(columns))
	for i := range values {
		targets[i] = &values[i]
	}
	var result []hub.Row
	for rows.Next() {
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		row := hub.Row{Table: table, Values: map[string]any{}}
		for i, column := range columns {
			if isKeyColumn[column.Name()] {
				text, _ := values[i].(string)
				switch column.Name() {
				case "cluster_id":
					row.Key.Cluster = hub.ClusterID(text)
				case "api_group":
					row.Key.Kind.Group = text
				case "api_version":
					row.Key.Kind.Version = text
				case "resource":
					row.Key.Kind.Resource = text
				case "namespace":
					row.Key.Namespace = text
				case "name":
					row.Key.Name = text
				}
				continue
			}
			if values[i] == nil {
				continue
			}
			row.Values[column.Name()] = rowValue(column.DatabaseTypeName(), values[i])
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

// rowValue turns a value read from a row table back into the Go type it was written with.
func rowValue(columnType string, value any) any {
	switch value := value.(type) {
	case int64:
		// SQLite keeps a BOOLEAN as 0 or 1.
		if columnType == "BOOLEAN" {
			return value != 0
		}
	case time.Time:
		return value.UTC()
	}
	return value
}
