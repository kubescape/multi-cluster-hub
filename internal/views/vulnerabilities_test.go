package views_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/extract"
	"github.com/kubescape/multi-cluster-hub/internal/frameworks"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/views"
)

// fleet is a real registry, index, and framework service on a fresh SQLite file.
type fleet struct {
	t          *testing.T
	registry   *sqlstore.Registry
	index      *sqlstore.Index
	frameworks *frameworks.Service
	ids        map[string]hub.ClusterID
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
	catalogue, err := os.ReadFile(filepath.Join("..", "frameworks", "testdata", "regolibrary.json"))
	if err != nil {
		t.Fatal(err)
	}
	if f.frameworks, err = frameworks.New(sqlstore.NewFrameworkStore(db), catalogue); err != nil {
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
	f.summaryOf("deployment", cluster, namespace, workload, container, critical, high, relevantHigh)
}

func (f *fleet) summaryOf(kind, cluster, namespace, workload, container string, critical, high, relevantHigh int) {
	f.t.Helper()
	object := fmt.Sprintf(`{"metadata":{"labels":{"kubescape.io/workload-namespace":%q,"kubescape.io/workload-kind":%q,
		"kubescape.io/workload-name":%q,"kubescape.io/workload-container-name":%q},"annotations":{"kubescape.io/image-tag":%q}},
		"spec":{"severities":{"critical":{"all":%d},"high":{"all":%d,"relevant":%d},"medium":{"all":1},"low":{"all":0},"negligible":{"all":0},"unknown":{"all":0}},
		"vulnerabilitiesRef":{"all":{"kind":"vulnerabilitymanifests","namespace":"kubescape","name":%q},"relevant":{"kind":"","namespace":"","name":""}}}}`,
		namespace, kind, workload, container, container+":1", critical, high, relevantHigh, container+"-1")
	extractor := extract.VulnerabilitySummary{}
	key := hub.ObjectKey{Cluster: f.ids[cluster], Kind: extractor.Kind(), Namespace: namespace, Name: kind + "-" + workload + "-" + container}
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

func (f *fleet) workloadViews() *views.Workloads {
	return views.NewWorkloads(f.vulnerabilities(), views.NewCompliance(f.index, f.registry, f.frameworks))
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

// sources are the objects behind a container that fleet.summary indexed in the namespace web.
func sources(summary, list string) views.Sources {
	kind := extract.VulnerabilitySummary{}.Kind()
	return views.Sources{
		Summary: views.ObjectRef{Group: kind.Group, Version: kind.Version, Resource: kind.Resource, Namespace: "web", Name: summary},
		All:     &views.ObjectRef{Group: kind.Group, Version: kind.Version, Resource: "vulnerabilitymanifests", Namespace: "kubescape", Name: list},
	}
}

func TestTotals(t *testing.T) {
	vulnerabilities := twoClusters(t).vulnerabilities()
	dev := views.ClusterVulnerabilities{Cluster: "dev", Counts: counts(1, 0, 0, 1)}
	prod := views.ClusterVulnerabilities{Cluster: "prod", Counts: counts(2, 7, 1, 3)}
	tests := []struct {
		filter views.Filter
		want   []views.ClusterVulnerabilities
	}{
		{views.Filter{}, []views.ClusterVulnerabilities{dev, prod}},
		{views.Filter{Cluster: "prod"}, []views.ClusterVulnerabilities{prod}},
		{views.Filter{Cluster: "empty"}, nil},
		{views.Filter{Cluster: "unknown"}, nil},
		{views.Filter{Namespace: "web"}, []views.ClusterVulnerabilities{dev, {Cluster: "prod", Counts: counts(2, 7, 1, 2)}}},
		{views.Filter{Kind: "statefulset"}, nil},
		{views.Filter{Workload: "db"}, []views.ClusterVulnerabilities{{Cluster: "prod", Counts: counts(0, 0, 0, 1)}}},
		{views.Filter{Container: "nginx"}, []views.ClusterVulnerabilities{dev, {Cluster: "prod", Counts: counts(2, 3, 1, 1)}}},
	}
	for _, tt := range tests {
		got, err := vulnerabilities.Totals(t.Context(), tt.filter)
		if err != nil || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Totals(%+v) = %+v, %v, want %+v", tt.filter, got, err, tt.want)
		}
	}
}

func TestWorkloads(t *testing.T) {
	vulnerabilities := twoClusters(t).vulnerabilities()
	tests := []struct {
		name     string
		filter   views.Filter
		severity string
		want     []string
	}{
		{"all, ordered", views.Filter{}, "", []string{"dev/web/shop/nginx", "prod/data/db/postgres", "prod/web/shop/cache", "prod/web/shop/nginx"}},
		{"one cluster", views.Filter{Cluster: "dev"}, "", []string{"dev/web/shop/nginx"}},
		{"one namespace", views.Filter{Namespace: "web"}, "", []string{"dev/web/shop/nginx", "prod/web/shop/cache", "prod/web/shop/nginx"}},
		{"one kind", views.Filter{Kind: "deployment"}, "", []string{"dev/web/shop/nginx", "prod/data/db/postgres", "prod/web/shop/cache", "prod/web/shop/nginx"}},
		{"a kind nothing has", views.Filter{Kind: "statefulset"}, "", nil},
		{"one workload", views.Filter{Workload: "db"}, "", []string{"prod/data/db/postgres"}},
		{"one container", views.Filter{Container: "nginx"}, "", []string{"dev/web/shop/nginx", "prod/web/shop/nginx"}},
		{"one severity", views.Filter{}, "critical", []string{"dev/web/shop/nginx", "prod/web/shop/nginx"}},
		{"a severity nothing has", views.Filter{}, "low", nil},
		{"all filters", views.Filter{Cluster: "prod", Namespace: "web", Kind: "deployment", Workload: "shop", Container: "cache"}, "high", []string{"prod/web/shop/cache"}},
		{"unknown cluster", views.Filter{Cluster: "unknown"}, "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workloads, err := vulnerabilities.Workloads(t.Context(), tt.filter, tt.severity)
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

	workloads, err := vulnerabilities.Workloads(t.Context(), views.Filter{Cluster: "prod"}, "critical")
	want := []views.WorkloadVulnerabilities{{
		Cluster: "prod", Namespace: "web", Kind: "deployment", Workload: "shop", Container: "nginx", Image: "nginx:1",
		Counts: counts(2, 3, 1, 1), Sources: sources("deployment-shop-nginx", "nginx-1"),
	}}
	if err != nil || !reflect.DeepEqual(workloads, want) {
		t.Errorf("Workloads() = %+v, %v, want %+v", workloads, err, want)
	}

	if _, err := vulnerabilities.Workloads(t.Context(), views.Filter{}, "severe"); !errors.Is(err, views.ErrUnknownSeverity) {
		t.Errorf("Workloads() with an unknown severity: error = %v, want ErrUnknownSeverity", err)
	}
}

func TestOptions(t *testing.T) {
	f := twoClusters(t)
	f.summaryOf("statefulset", "dev", "data", "db", "postgres", 0, 0, 0)
	workloads := f.workloadViews()
	none := []string{}
	tests := []struct {
		name   string
		filter views.Filter
		want   views.FilterOptions
	}{
		{"no filter: every value, sorted", views.Filter{}, views.FilterOptions{
			Clusters: []string{"dev", "prod"}, Namespaces: []string{"data", "web"}, Kinds: []string{"deployment", "statefulset"},
			Workloads: []string{"db", "shop"}, Containers: []string{"cache", "nginx", "postgres"},
		}},
		{"a filter narrows the other lists, not its own", views.Filter{Kind: "statefulset"}, views.FilterOptions{
			Clusters: []string{"dev"}, Namespaces: []string{"data"}, Kinds: []string{"deployment", "statefulset"},
			Workloads: []string{"db"}, Containers: []string{"postgres"},
		}},
		{"two filters", views.Filter{Cluster: "prod", Namespace: "web"}, views.FilterOptions{
			Clusters: []string{"dev", "prod"}, Namespaces: []string{"data", "web"}, Kinds: []string{"deployment"},
			Workloads: []string{"shop"}, Containers: []string{"cache", "nginx"},
		}},
		{"filters that match nothing together", views.Filter{Cluster: "dev", Container: "cache"}, views.FilterOptions{
			Clusters: []string{"prod"}, Namespaces: none, Kinds: none, Workloads: none, Containers: []string{"nginx", "postgres"},
		}},
		{"unknown cluster", views.Filter{Cluster: "unknown"}, views.FilterOptions{
			Clusters: []string{"dev", "prod"}, Namespaces: none, Kinds: none, Workloads: none, Containers: none,
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := workloads.Options(t.Context(), tt.filter)
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Options(%+v) = %+v, %v, want %+v", tt.filter, got, err, tt.want)
			}
		})
	}
}

func TestWorkload(t *testing.T) {
	f := twoClusters(t)
	f.summaryOf("statefulset", "prod", "web", "shop", "nginx", 0, 0, 0)
	workloads := f.workloadViews()
	tests := []struct {
		title  string
		name   string
		filter views.Filter
		want   []string
	}{
		{"everywhere, ordered", "shop", views.Filter{}, []string{"dev/web/deployment: nginx", "prod/web/deployment: cache nginx", "prod/web/statefulset: nginx"}},
		{"one cluster", "shop", views.Filter{Cluster: "dev"}, []string{"dev/web/deployment: nginx"}},
		{"one namespace", "db", views.Filter{Namespace: "data"}, []string{"prod/data/deployment: postgres"}},
		{"one kind", "shop", views.Filter{Kind: "statefulset"}, []string{"prod/web/statefulset: nginx"}},
		{"one container", "shop", views.Filter{Container: "cache"}, []string{"prod/web/deployment: cache"}},
		{"the name wins over a workload filter", "shop", views.Filter{Workload: "db", Cluster: "dev"}, []string{"dev/web/deployment: nginx"}},
		{"a namespace without it", "shop", views.Filter{Namespace: "data"}, nil},
		{"a cluster without it", "db", views.Filter{Cluster: "dev"}, nil},
		{"unknown cluster", "shop", views.Filter{Cluster: "unknown"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.title, func(t *testing.T) {
			instances, err := workloads.Workload(t.Context(), tt.name, tt.filter)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, instance := range instances {
				line := instance.Cluster + "/" + instance.Namespace + "/" + instance.Kind + ":"
				for _, container := range instance.Containers {
					line += " " + container.Container
				}
				got = append(got, line)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Workload() = %v, want %v", got, tt.want)
			}
		})
	}

	instances, err := workloads.Workload(t.Context(), "shop", views.Filter{Cluster: "dev", Namespace: "web"})
	want := []views.WorkloadInstance{{
		Cluster: "dev", Namespace: "web", Kind: "deployment", Workload: "shop",
		Containers: []views.Container{{
			Container: "nginx", Image: "nginx:1", Counts: counts(1, 0, 0, 1), Sources: sources("deployment-shop-nginx", "nginx-1"),
		}},
	}}
	if err != nil || !reflect.DeepEqual(instances, want) {
		t.Errorf("Workload() = %+v, %v, want %+v", instances, err, want)
	}

	if _, err := workloads.Workload(t.Context(), "nginx", views.Filter{}); !errors.Is(err, hub.ErrNotFound) {
		t.Errorf("Workload() with a name no workload has: error = %v, want ErrNotFound", err)
	}
}
