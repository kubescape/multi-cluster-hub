package extract_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/extract"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/hub/hubtest"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
)

// realSummary is a summary as a hub received it from a member cluster.
func realSummary(t *testing.T) []byte {
	t.Helper()
	object, err := os.ReadFile(filepath.Join("testdata", "vulnerabilitymanifestsummary.json"))
	if err != nil {
		t.Fatal(err)
	}
	return object
}

func summaryKey() hub.ObjectKey {
	return hub.ObjectKey{Cluster: "a", Kind: extract.VulnerabilitySummary{}.Kind(), Namespace: "hub-e2e-vuln", Name: "deployment-scanned-second"}
}

// wantRow is the row of realSummary.
func wantRow() hub.Row {
	return hub.Row{Table: "vuln_summaries", Values: map[string]any{
		"workload_kind": "deployment", "workload_name": "scanned", "container": "second",
		"image":        "docker.io/library/busybox:1.36",
		"critical_all": int64(1), "critical_relevant": int64(0),
		"high_all": int64(0), "high_relevant": int64(0),
		"medium_all": int64(5), "medium_relevant": int64(0),
		"low_all": int64(2), "low_relevant": int64(0),
		"negligible_all": int64(0), "negligible_relevant": int64(0),
		"unknown_all": int64(0), "unknown_relevant": int64(0),
	}}
}

func TestVulnerabilitySummaryContract(t *testing.T) {
	hubtest.Extractor(t, extract.VulnerabilitySummary{}, realSummary(t))
}

func TestVulnerabilitySummaryOfARealObject(t *testing.T) {
	rows, err := extract.VulnerabilitySummary{}.Extract(summaryKey(), realSummary(t))
	if err != nil {
		t.Fatal(err)
	}
	if want := []hub.Row{wantRow()}; !reflect.DeepEqual(rows, want) {
		t.Errorf("Extract() = %v, want %v", rows, want)
	}
}

// The real object has no relevant counts: the cluster had not learned yet which code runs.
func TestVulnerabilitySummaryWithRelevantCounts(t *testing.T) {
	object := strings.Replace(string(realSummary(t)), `"critical": {
        "all": 1
      }`, `"critical": {"all": 1, "relevant": 1}`, 1)
	object = strings.Replace(object, `"medium": {
        "all": 5
      }`, `"medium": {"all": 5, "relevant": 3}`, 1)
	rows, err := extract.VulnerabilitySummary{}.Extract(summaryKey(), []byte(object))
	if err != nil {
		t.Fatal(err)
	}
	want := wantRow()
	want.Values["critical_relevant"], want.Values["medium_relevant"] = int64(1), int64(3)
	if !reflect.DeepEqual(rows, []hub.Row{want}) {
		t.Errorf("Extract() = %v, want %v", rows, want)
	}
}

func TestVulnerabilitySummaryRejects(t *testing.T) {
	tests := map[string]string{
		"no workload kind":  `"kubescape.io/workload-kind": "deployment",`,
		"no workload name":  `"kubescape.io/workload-name": "scanned",`,
		"no container name": `"kubescape.io/workload-container-name": "second",`,
	}
	for name, line := range tests {
		t.Run(name, func(t *testing.T) {
			object := strings.Replace(string(realSummary(t)), line, "", 1)
			if object == string(realSummary(t)) {
				t.Fatalf("the sample has no line %s", line)
			}
			if rows, err := (extract.VulnerabilitySummary{}).Extract(summaryKey(), []byte(object)); err == nil {
				t.Errorf("Extract() = %v, want an error", rows)
			}
		})
	}
	if rows, err := (extract.VulnerabilitySummary{}).Extract(summaryKey(), []byte(`{"metadata":{"name":"x"}}`)); err == nil {
		t.Errorf("Extract() of an object without labels = %v, want an error", rows)
	}
}

// The row fits the table of the migrations, and comes back as it went in.
func TestVulnerabilitySummaryRowFitsItsTable(t *testing.T) {
	db, err := sqlstore.OpenSQLite(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := sqlstore.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	index, err := sqlstore.NewIndex(db, sqlstore.RowTables)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := extract.VulnerabilitySummary{}.Extract(summaryKey(), realSummary(t))
	if err != nil {
		t.Fatal(err)
	}
	meta := hub.ObjectMeta{Key: summaryKey(), Checksum: "sum", ResourceVersion: "2", BlobID: "blob"}
	if err := index.Upsert(t.Context(), meta, rows); err != nil {
		t.Fatal(err)
	}
	stored, err := index.Rows(t.Context(), "a", "vuln_summaries")
	if err != nil {
		t.Fatal(err)
	}
	if want := []hub.Row{wantRow()}; !reflect.DeepEqual(stored, want) {
		t.Errorf("Rows() = %v, want %v", stored, want)
	}
}

func TestAllHasOneExtractorPerKind(t *testing.T) {
	seen := map[hub.Kind]bool{}
	for _, extractor := range extract.All() {
		if seen[extractor.Kind()] {
			t.Errorf("two extractors for the kind %s", extractor.Kind())
		}
		seen[extractor.Kind()] = true
	}
	if !seen[extract.VulnerabilitySummary{}.Kind()] {
		t.Error("All() lacks the extractor of the vulnerability summaries")
	}
}
