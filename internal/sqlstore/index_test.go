package sqlstore_test

import (
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/hub/hubtest"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/sqlstoretest"
)

var (
	scanSummaries = hub.Kind{Group: "spdx.softwarecomposition.kubescape.io", Version: "v1beta1", Resource: "workloadconfigurationscansummaries"}
	web           = hub.ObjectKey{Cluster: "a", Kind: scanSummaries, Namespace: "default", Name: "web"}
)

// newIndex adds the row tables t1 and t2, which the contract tests use, to those of the migrations.
func newIndex(t *testing.T, kind sqlstoretest.Kind) (*sqlstore.Index, *sqlstore.DB) {
	t.Helper()
	db := sqlstoretest.Migrated(t, kind)
	for _, table := range []string{"t1", "t2"} {
		mustExec(t, db, `CREATE TABLE `+table+` (
			cluster_id TEXT NOT NULL, api_group TEXT NOT NULL, api_version TEXT NOT NULL,
			resource TEXT NOT NULL, namespace TEXT NOT NULL, name TEXT NOT NULL,
			label TEXT, count BIGINT, ratio DOUBLE PRECISION, enabled BOOLEAN, seen_at TIMESTAMP)`)
	}
	index, err := sqlstore.NewIndex(db, slices.Concat(sqlstore.RowTables, []string{"t1", "t2"}))
	if err != nil {
		t.Fatal(err)
	}
	return index, db
}

func metaOf(key hub.ObjectKey, checksum string) hub.ObjectMeta {
	return hub.ObjectMeta{Key: key, Checksum: checksum, ResourceVersion: "1", SyncedAt: time.UnixMilli(1_797_000_000_000), BlobID: "blob"}
}

func control(id string, scoreFactor float64) hub.Row {
	return hub.Row{Table: "config_scan_controls", Values: map[string]any{
		"control_id": id, "severity": "High", "score_factor": scoreFactor, "status": "failed", "sub_status": "", "info": "",
	}}
}

func TestIndex(t *testing.T) {
	sqlstoretest.Run(t, func(t *testing.T, kind sqlstoretest.Kind) {
		hubtest.Index(t, func(t *testing.T) hub.Index {
			index, _ := newIndex(t, kind)
			return index
		})
	})
}

func TestRowTablesAreThePerKindTables(t *testing.T) {
	others := []string{"catalogue", "clusters", "credentials", "frameworks", "objects", "schema_migrations", "settings"}
	got := slices.DeleteFunc(sqliteTables(t, sqlstoretest.Migrated(t, sqlstoretest.SQLite)), func(table string) bool {
		return slices.Contains(others, table)
	})
	if !slices.Equal(got, sqlstore.RowTables) {
		t.Errorf("per-kind tables = %v, RowTables = %v; the index only deletes the rows of RowTables", got, sqlstore.RowTables)
	}
}

// Lists sort by bytes on both databases, whatever the locale of a Postgres server.
func TestIndexListsInByteOrder(t *testing.T) {
	sqlstoretest.Run(t, func(t *testing.T, kind sqlstoretest.Kind) {
		index, _ := newIndex(t, kind)
		names := []string{"b", "B", "a-2", "a_1", "A", "ä"}
		for _, name := range names {
			key := hub.ObjectKey{Cluster: "a", Kind: scanSummaries, Namespace: "default", Name: name}
			if err := index.Upsert(t.Context(), metaOf(key, "sum"), nil); err != nil {
				t.Fatal(err)
			}
		}
		metas, err := index.List(t.Context(), "a", scanSummaries)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, meta := range metas {
			got = append(got, meta.Key.Name)
		}
		if want := slices.Sorted(slices.Values(names)); !slices.Equal(got, want) {
			t.Errorf("List() names = %q, want %q", got, want)
		}
	})
}

func TestIndexKeepsValueTypes(t *testing.T) {
	sqlstoretest.Run(t, func(t *testing.T, kind sqlstoretest.Kind) {
		index, _ := newIndex(t, kind)
		ctx := t.Context()
		seenAt := time.Date(2026, 12, 12, 10, 0, 0, 123_456_789, time.FixedZone("east", 2*60*60))
		values := map[string]any{"label": "web", "count": int64(3), "ratio": 8.1, "enabled": true, "seen_at": seenAt}
		if err := index.Upsert(ctx, metaOf(web, "sum"), []hub.Row{{Table: "t1", Values: values}, control("C-0004", 8.1)}); err != nil {
			t.Fatal(err)
		}

		rows, err := index.Rows(ctx, "a", "t1")
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 {
			t.Fatalf("Rows(a, t1) = %v, want one row", rows)
		}
		got := rows[0].Values
		gotSeenAt, isTime := got["seen_at"].(time.Time)
		if wantSeenAt := seenAt.Truncate(time.Microsecond); !isTime || !gotSeenAt.Equal(wantSeenAt) || gotSeenAt.Location() != time.UTC {
			t.Errorf("seen_at = %v, want %v in UTC", got["seen_at"], wantSeenAt.UTC())
		}
		delete(got, "seen_at")
		if want := map[string]any{"label": "web", "count": int64(3), "ratio": 8.1, "enabled": true}; !reflect.DeepEqual(got, want) {
			t.Errorf("Rows(a, t1) values = %#v, want %#v", got, want)
		}

		rows, err = index.Rows(ctx, "a", "config_scan_controls")
		if err != nil {
			t.Fatal(err)
		}
		wantControl := control("C-0004", 8.1)
		wantControl.Key = web
		if want := []hub.Row{wantControl}; !reflect.DeepEqual(rows, want) {
			t.Errorf("Rows(a, config_scan_controls) = %v, want %v", rows, want)
		}
	})
}

func TestIndexKeepsSeveralRowsOfAnObject(t *testing.T) {
	sqlstoretest.Run(t, func(t *testing.T, kind sqlstoretest.Kind) {
		index, db := newIndex(t, kind)
		ctx := t.Context()
		summary := hub.Row{Table: "config_scan_summaries", Values: map[string]any{
			"workload_api_group": "apps", "workload_api_version": "v1", "workload_namespace": "default",
			"workload_kind": "Deployment", "workload_name": "web",
			"critical": int64(0), "high": int64(2), "medium": int64(0), "low": int64(0), "unknown": int64(0),
		}}
		rows := []hub.Row{summary, control("C-0004", 8), control("C-0017", 6)}
		if err := index.Upsert(ctx, metaOf(web, "sum"), rows); err != nil {
			t.Fatal(err)
		}
		if got := count(t, db, "config_scan_controls"); got != 2 {
			t.Errorf("config_scan_controls has %d rows, want 2", got)
		}

		if err := index.Delete(ctx, web); err != nil {
			t.Fatal(err)
		}
		for _, table := range []string{"objects", "config_scan_summaries", "config_scan_controls"} {
			if got := count(t, db, table); got != 0 {
				t.Errorf("%s has %d rows after delete, want 0", table, got)
			}
		}
	})
}

func TestIndexRejectsBadRows(t *testing.T) {
	sqlstoretest.Run(t, testIndexRejectsBadRows)
	if _, err := sqlstore.NewIndex(nil, []string{"t1; DROP TABLE objects"}); err == nil {
		t.Error("NewIndex() with a bad table name: error = nil")
	}
}

func testIndexRejectsBadRows(t *testing.T, kind sqlstoretest.Kind) {
	index, _ := newIndex(t, kind)
	ctx := t.Context()
	good := hub.Row{Table: "t1", Values: map[string]any{"label": "kept"}}
	if err := index.Upsert(ctx, metaOf(web, "before"), []hub.Row{good}); err != nil {
		t.Fatal(err)
	}
	good.Key = web

	tests := map[string]hub.Row{
		"unknown table":               {Table: "objects", Values: map[string]any{"checksum": "x"}},
		"table name with a statement": {Table: "t1; DROP TABLE objects", Values: map[string]any{"label": "x"}},
		"value named like a key":      {Table: "t1", Values: map[string]any{"name": "x"}},
		"value name with a statement": {Table: "t1", Values: map[string]any{"label) VALUES (1); --": "x"}},
		"value of another type":       {Table: "t1", Values: map[string]any{"count": 3}},
		"value without a type":        {Table: "t1", Values: map[string]any{"label": nil}},
		"value without a column":      {Table: "t1", Values: map[string]any{"missing": "x"}},
		"required column left out":    {Table: "config_scan_controls", Values: map[string]any{"control_id": "C-0004"}},
	}
	for name, bad := range tests {
		t.Run(name, func(t *testing.T) {
			if err := index.Upsert(ctx, metaOf(web, "after"), []hub.Row{{Table: "t2", Values: map[string]any{"label": "new"}}, bad}); err == nil {
				t.Fatal("Upsert() error = nil")
			}
			if meta, err := index.Get(ctx, web); err != nil || meta.Checksum != "before" {
				t.Errorf("Get() = %+v, %v, want the checksum from before", meta, err)
			}
			if rows, err := index.Rows(ctx, "a", "t1"); err != nil || !reflect.DeepEqual(rows, []hub.Row{good}) {
				t.Errorf("Rows(a, t1) = %v, %v, want %v", rows, err, good)
			}
			if rows, err := index.Rows(ctx, "a", "t2"); err != nil || len(rows) != 0 {
				t.Errorf("Rows(a, t2) = %v, %v, want empty", rows, err)
			}
		})
	}

	if _, err := index.Rows(ctx, "a", "objects"); err == nil {
		t.Error("Rows() of a table that is not a row table: error = nil")
	}
}

func TestIndexTakesConcurrentWrites(t *testing.T) {
	sqlstoretest.Run(t, func(t *testing.T, kind sqlstoretest.Kind) {
		index, db := newIndex(t, kind)
		ctx := t.Context()
		const writers, objects = 8, 25
		errs := make(chan error, writers)
		var wg sync.WaitGroup
		for w := range writers {
			wg.Go(func() {
				for i := range objects {
					key := hub.ObjectKey{Cluster: hub.ClusterID(fmt.Sprint("c", w)), Kind: scanSummaries, Namespace: "default", Name: fmt.Sprint("o", i)}
					if err := index.Upsert(ctx, metaOf(key, "sum"), []hub.Row{control("C-0004", 8)}); err != nil {
						errs <- err
						return
					}
				}
			})
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Error(err)
		}
		if got := count(t, db, "objects"); got != writers*objects {
			t.Errorf("objects has %d rows, want %d", got, writers*objects)
		}
		if got := count(t, db, "config_scan_controls"); got != writers*objects {
			t.Errorf("config_scan_controls has %d rows, want %d", got, writers*objects)
		}
	})
}
