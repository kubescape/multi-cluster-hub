package views_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/extract"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/views"
)

// fleet is a real registry and index on a fresh SQLite file.
type fleet struct {
	t        *testing.T
	registry *sqlstore.Registry
	index    *sqlstore.Index
	ids      map[string]hub.ClusterID
}

func newFleet(t *testing.T, clusters ...string) *fleet {
	t.Helper()
	db, err := sqlstore.OpenSQLite(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := sqlstore.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	f := &fleet{t: t, ids: map[string]hub.ClusterID{}}
	if f.registry, err = sqlstore.NewRegistry(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if f.index, err = sqlstore.NewIndex(db, sqlstore.RowTables); err != nil {
		t.Fatal(err)
	}
	for _, name := range clusters {
		cluster, err := f.registry.Add(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		f.ids[name] = cluster.ID
	}
	return f
}

// summary indexes a vulnerability summary of a workload container, with the rows the
// hub's extractor derives from it. counts are critical, high and relevant high.
func (f *fleet) summary(cluster, namespace, workload, container string, critical, high, relevantHigh int) {
	f.t.Helper()
	object := fmt.Sprintf(`{"metadata":{"labels":{"kubescape.io/workload-namespace":%q,"kubescape.io/workload-kind":"deployment",
		"kubescape.io/workload-name":%q,"kubescape.io/workload-container-name":%q},"annotations":{"kubescape.io/image-tag":%q}},
		"spec":{"severities":{"critical":{"all":%d},"high":{"all":%d,"relevant":%d},"medium":{"all":1},"low":{"all":0},"negligible":{"all":0},"unknown":{"all":0}}}}`,
		namespace, workload, container, container+":1", critical, high, relevantHigh)
	extractor := extract.VulnerabilitySummary{}
	key := hub.ObjectKey{Cluster: f.ids[cluster], Kind: extractor.Kind(), Namespace: namespace, Name: "deployment-" + workload + "-" + container}
	rows, err := extractor.Extract(key, []byte(object))
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.index.Upsert(f.t.Context(), hub.ObjectMeta{Key: key, Checksum: "sum", ResourceVersion: "1", BlobID: "blob"}, rows); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fleet) vulnerabilities() *views.Vulnerabilities {
	return views.NewVulnerabilities(f.index, f.registry)
}

// twoClusters has summaries in prod and dev, and none in the cluster empty.
func twoClusters(t *testing.T) *fleet {
	f := newFleet(t, "prod", "empty", "dev")
	f.summary("prod", "web", "shop", "nginx", 2, 3, 1)
	f.summary("prod", "web", "shop", "cache", 0, 4, 0)
	f.summary("prod", "data", "db", "postgres", 0, 0, 0)
	f.summary("dev", "web", "shop", "nginx", 1, 0, 0)
	return f
}

func counts(critical, high, relevantHigh, medium int64) views.SeverityCounts {
	return views.SeverityCounts{
		"critical": {All: critical}, "high": {All: high, Relevant: relevantHigh}, "medium": {All: medium},
		"low": {}, "negligible": {}, "unknown": {},
	}
}

func TestTotals(t *testing.T) {
	vulnerabilities := twoClusters(t).vulnerabilities()
	dev := views.ClusterVulnerabilities{Cluster: "dev", Counts: counts(1, 0, 0, 1)}
	prod := views.ClusterVulnerabilities{Cluster: "prod", Counts: counts(2, 7, 1, 3)}
	tests := []struct {
		cluster string
		want    []views.ClusterVulnerabilities
	}{
		{"", []views.ClusterVulnerabilities{dev, prod}},
		{"prod", []views.ClusterVulnerabilities{prod}},
		{"empty", nil},
		{"unknown", nil},
	}
	for _, tt := range tests {
		got, err := vulnerabilities.Totals(t.Context(), tt.cluster)
		if err != nil || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Totals(%q) = %+v, %v, want %+v", tt.cluster, got, err, tt.want)
		}
	}
}

func TestWorkloads(t *testing.T) {
	vulnerabilities := twoClusters(t).vulnerabilities()
	tests := []struct {
		name   string
		filter views.WorkloadFilter
		want   []string
	}{
		{"all, ordered", views.WorkloadFilter{}, []string{"dev/web/shop/nginx", "prod/data/db/postgres", "prod/web/shop/cache", "prod/web/shop/nginx"}},
		{"one cluster", views.WorkloadFilter{Cluster: "dev"}, []string{"dev/web/shop/nginx"}},
		{"one namespace", views.WorkloadFilter{Namespace: "web"}, []string{"dev/web/shop/nginx", "prod/web/shop/cache", "prod/web/shop/nginx"}},
		{"one severity", views.WorkloadFilter{Severity: "critical"}, []string{"dev/web/shop/nginx", "prod/web/shop/nginx"}},
		{"a severity nothing has", views.WorkloadFilter{Severity: "low"}, nil},
		{"all filters", views.WorkloadFilter{Cluster: "prod", Namespace: "web", Severity: "high"}, []string{"prod/web/shop/cache", "prod/web/shop/nginx"}},
		{"unknown cluster", views.WorkloadFilter{Cluster: "unknown"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workloads, err := vulnerabilities.Workloads(t.Context(), tt.filter)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, w := range workloads {
				got = append(got, w.Cluster+"/"+w.Namespace+"/"+w.Workload+"/"+w.Container)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Workloads() = %v, want %v", got, tt.want)
			}
		})
	}

	workloads, err := vulnerabilities.Workloads(t.Context(), views.WorkloadFilter{Cluster: "prod", Severity: "critical"})
	want := []views.WorkloadVulnerabilities{{
		Cluster: "prod", Namespace: "web", Kind: "deployment", Workload: "shop", Container: "nginx", Image: "nginx:1",
		Counts: counts(2, 3, 1, 1),
	}}
	if err != nil || !reflect.DeepEqual(workloads, want) {
		t.Errorf("Workloads() = %+v, %v, want %+v", workloads, err, want)
	}

	if _, err := vulnerabilities.Workloads(t.Context(), views.WorkloadFilter{Severity: "severe"}); !errors.Is(err, views.ErrUnknownSeverity) {
		t.Errorf("Workloads() with an unknown severity: error = %v, want ErrUnknownSeverity", err)
	}
}
