package sqlstore

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
)

func openMigrated(t *testing.T) *sql.DB {
	t.Helper()
	db, err := OpenSQLite(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	return db
}

func mustExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func count(t *testing.T, db *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestMigrateCreatesTheSchema(t *testing.T) {
	db := openMigrated(t)

	rows, err := db.QueryContext(t.Context(), `SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		got = append(got, name)
	}
	want := []string{
		"clusters", "config_scan_controls", "config_scan_summaries", "credentials",
		"frameworks", "objects", "schema_migrations", "settings", "vuln_summaries",
	}
	if !slices.Equal(got, want) {
		t.Errorf("tables = %v, want %v", got, want)
	}
}

func TestMigrateIsRepeatable(t *testing.T) {
	db := openMigrated(t)
	if err := Migrate(t.Context(), db); err != nil {
		t.Fatalf("second Migrate(): %v", err)
	}
	if got := count(t, db, "schema_migrations"); got != 1 {
		t.Errorf("schema_migrations has %d rows, want 1", got)
	}
}

func TestClusterNamesAreUnique(t *testing.T) {
	db := openMigrated(t)
	mustExec(t, db, `INSERT INTO clusters (id, name, created_at) VALUES ('1', 'prod', 0)`)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO clusters (id, name, created_at) VALUES ('2', 'prod', 0)`); err == nil {
		t.Error("a second cluster with the same name was accepted")
	}
}

func TestPerKindTablesAcceptRows(t *testing.T) {
	db := openMigrated(t)
	const key = `'c1', 'spdx.softwarecomposition.kubescape.io', 'v1beta1', 'summaries', 'default', 'web'`
	const keyColumns = `cluster_id, api_group, api_version, resource, namespace, name`

	inserts := map[string]string{
		"objects": `INSERT INTO objects (` + keyColumns + `, checksum, resource_version, synced_at, blob_id)
			VALUES (` + key + `, 'abc', '7', 0, 'b-1')`,
		"vuln_summaries": `INSERT INTO vuln_summaries (` + keyColumns + `, workload_namespace, workload_kind, workload_name, container, image,
			all_ref_namespace, all_ref_name, relevant_ref_namespace, relevant_ref_name,
			critical_all, critical_relevant, high_all, high_relevant, medium_all, medium_relevant,
			low_all, low_relevant, negligible_all, negligible_relevant, unknown_all, unknown_relevant)
			VALUES (` + key + `, 'default', 'Deployment', 'web', 'nginx', 'nginx:1.25', 'kubescape', 'nginx-1.25', '', '', 1, 0, 2, 1, 3, 0, 4, 0, 5, 0, 6, 0)`,
		"config_scan_summaries": `INSERT INTO config_scan_summaries (` + keyColumns + `,
			workload_api_group, workload_api_version, workload_namespace, workload_kind, workload_name,
			critical, high, medium, low, unknown)
			VALUES (` + key + `, 'apps', 'v1', 'default', 'Deployment', 'web', 0, 3, 11, 2, 0)`,
		"config_scan_controls": `INSERT INTO config_scan_controls (` + keyColumns + `,
			control_id, severity, score_factor, status, sub_status, info)
			VALUES (` + key + `, 'C-0004', 'High', 8, 'passed', '', '')`,
	}

	for table, insert := range inserts {
		mustExec(t, db, insert)
		if _, err := db.ExecContext(t.Context(), insert); err == nil {
			t.Errorf("%s accepted the same key twice", table)
		}
		if got := count(t, db, table); got != 1 {
			t.Errorf("%s has %d rows, want 1", table, got)
		}
	}
}
