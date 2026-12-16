package views_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/extract"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/views"
)

func (f *fleet) configurationSummary(cluster string, object []byte) {
	f.t.Helper()
	f.namedConfigurationSummary(cluster, "deployment-scanned", object)
}

func (f *fleet) namedConfigurationSummary(cluster, name string, object []byte) {
	f.t.Helper()
	extractor := extract.ConfigurationScanSummary{}
	key := hub.ObjectKey{
		Cluster: f.ids[cluster], Kind: extractor.Kind(), Namespace: "hub-e2e-config", Name: name,
	}
	rows, err := extractor.Extract(key, object)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.index.Upsert(f.t.Context(), hub.ObjectMeta{
		Key: key, Checksum: "sum", ResourceVersion: "1", BlobID: "blob",
	}, rows); err != nil {
		f.t.Fatal(err)
	}
}

func TestComplianceIncludesConfigurationOnlyWorkloads(t *testing.T) {
	f := newFleet(t, "prod", "empty")
	sample, err := os.ReadFile(filepath.Join("..", "extract", "testdata", "workloadconfigurationscansummary.json"))
	if err != nil {
		t.Fatal(err)
	}
	f.configurationSummary("prod", sample)

	var object map[string]any
	if err := json.Unmarshal(sample, &object); err != nil {
		t.Fatal(err)
	}
	object["spec"].(map[string]any)["controls"] = map[string]any{}
	noControls, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	f.configurationSummary("empty", noControls)

	compliance := views.NewCompliance(f.index, f.registry, f.frameworks)
	clusters, err := compliance.Summaries(t.Context(), views.Filter{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The fixture's NSA: C-0001 skipped, C-0002 not scanned, C-0004 failed, C-0012 passed.
	// The cluster empty scanned nothing, so every control passed, as in the Kubescape CLI.
	want := []views.ClusterCompliance{
		{Cluster: "empty", Frameworks: []views.FrameworkScore{{Name: "MITRE", Score: 100}, {Name: "NSA", Score: 100}, {Name: "cis-v1.12.0", Score: 100}}},
		{Cluster: "prod", Frameworks: []views.FrameworkScore{{Name: "MITRE", Score: 100}, {Name: "NSA", Score: 50}, {Name: "cis-v1.12.0", Score: 50}}},
	}
	if !reflect.DeepEqual(clusters, want) {
		t.Fatalf("Summaries() = %+v, want %+v", clusters, want)
	}
	if got, err := compliance.Summaries(t.Context(), views.Filter{Namespace: "missing"}, nil); err != nil || len(got) != 0 {
		t.Errorf("Summaries() with an unmatched namespace = %+v, %v; want empty", got, err)
	}
	if got, err := compliance.Summaries(t.Context(), views.Filter{Namespace: views.ClusterWide}, nil); err != nil || len(got) != 0 {
		t.Errorf("Summaries() of cluster-scoped resources = %+v, %v; want empty: the sample has a namespace", got, err)
	}
	got, err := compliance.Summaries(t.Context(), views.Filter{Cluster: "prod"}, []string{"nsa", "MITRE", "missing"})
	if wantFiltered := []views.ClusterCompliance{{Cluster: "prod", Frameworks: want[1].Frameworks[:2]}}; err != nil || !reflect.DeepEqual(got, wantFiltered) {
		t.Errorf("Summaries() of MITRE and nsa = %+v, %v; want %+v", got, err, wantFiltered)
	}
	if got, err := compliance.Summaries(t.Context(), views.Filter{Cluster: "unknown"}, nil); err != nil || len(got) != 0 {
		t.Errorf("Summaries() with an unknown cluster = %+v, %v; want empty", got, err)
	}

	workloads, err := compliance.Workloads(t.Context(), views.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	// Over the bundled controls with passed or failed rows: C-0004 and C-0013 failed, C-0012, C-0014, and C-0038 passed.
	if len(workloads) != 2 || workloads[0].Score != nil || workloads[1].Score == nil || *workloads[1].Score != 60 {
		t.Fatalf("Workloads() = %+v; want no score for the cluster empty and 60 for prod", workloads)
	}

	workloadsView := views.NewWorkloads(views.NewVulnerabilities(f.index, f.registry), compliance)
	options, err := workloadsView.Options(t.Context(), views.Filter{})
	wantOptions := views.FilterOptions{
		Clusters: []string{"empty", "prod"}, Namespaces: []string{"hub-e2e-config"},
		Kinds: []string{"deployment"}, Workloads: []string{"scanned"}, Containers: []string{},
	}
	if err != nil || !reflect.DeepEqual(options, wantOptions) {
		t.Errorf("Options() = %+v, %v; want %+v", options, err, wantOptions)
	}
	instance, err := workloadsView.Workload(t.Context(), "scanned", views.Filter{Container: "does-not-apply"})
	wantInstance := []views.WorkloadInstance{
		{Cluster: "empty", Namespace: "hub-e2e-config", Kind: "deployment", Workload: "scanned", Containers: []views.Container{}},
		{Cluster: "prod", Namespace: "hub-e2e-config", Kind: "deployment", Workload: "scanned",
			Containers: []views.Container{}, ComplianceScore: workloads[1].Score},
	}
	if err != nil || !reflect.DeepEqual(instance, wantInstance) {
		t.Errorf("Workload() = %+v, %v; want %+v", instance, err, wantInstance)
	}
}

// sampleWith returns the sample summary with the status of some of its controls changed.
func sampleWith(t *testing.T, statuses map[string]string) []byte {
	t.Helper()
	sample, err := os.ReadFile(filepath.Join("..", "extract", "testdata", "workloadconfigurationscansummary.json"))
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	if err := json.Unmarshal(sample, &object); err != nil {
		t.Fatal(err)
	}
	controls := object["spec"].(map[string]any)["controls"].(map[string]any)
	for id, status := range statuses {
		controls[id].(map[string]any)["status"].(map[string]any)["status"] = status
	}
	changed, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	return changed
}

// Once a control failed or was skipped somewhere, Kubescape scores it passed resources / all resources.
func TestFrameworkScoreCountsEveryResource(t *testing.T) {
	f := newFleet(t, "prod")
	f.namedConfigurationSummary("prod", "deployment-scanned", sampleWith(t, nil))
	f.namedConfigurationSummary("prod", "deployment-other", sampleWith(t, map[string]string{"C-0001": "passed", "C-0004": "passed"}))

	got, err := views.NewCompliance(f.index, f.registry, f.frameworks).Summaries(t.Context(), views.Filter{}, []string{"NSA"})
	// C-0001 skipped and passed: 50. C-0002 not scanned: 100. C-0004 failed and passed: 50. C-0012 passed twice: 100.
	want := []views.ClusterCompliance{{Cluster: "prod", Frameworks: []views.FrameworkScore{{Name: "NSA", Score: 75}}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Summaries() = %+v, %v; want %+v", got, err, want)
	}
}

// A framework made after the scans scores at once, and so does a change to it.
func TestCustomFrameworkScoresWithoutRescan(t *testing.T) {
	f := newFleet(t, "prod")
	f.configurationSummary("prod", sampleWith(t, nil))
	compliance, ctx := views.NewCompliance(f.index, f.registry, f.frameworks), t.Context()

	// C-0004 failed, C-0012 passed, and no member knows X-404.
	if _, err := f.frameworks.Create(ctx, "Baseline", "", []string{"C-0004", "C-0012", "X-404"}); err != nil {
		t.Fatal(err)
	}
	got, err := compliance.Summaries(ctx, views.Filter{}, []string{"baseline"})
	want := []views.ClusterCompliance{{Cluster: "prod", Frameworks: []views.FrameworkScore{{Name: "Baseline", Custom: true, Score: 200.0 / 3}}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Summaries() of a new framework = %+v, %v; want %+v", got, err, want)
	}
	all, err := compliance.Summaries(ctx, views.Filter{}, nil)
	if err != nil || len(all) != 1 || len(all[0].Frameworks) != 4 || all[0].Frameworks[0].Name != "Baseline" {
		t.Errorf("Summaries() of every framework = %+v, %v; want Baseline among the bundled ones", all, err)
	}

	if _, err := f.frameworks.Replace(ctx, "Baseline", "", []string{"C-0012"}); err != nil {
		t.Fatal(err)
	}
	got, err = compliance.Summaries(ctx, views.Filter{}, []string{"Baseline"})
	want[0].Frameworks[0].Score = 100
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Summaries() after a change = %+v, %v; want %+v", got, err, want)
	}

	if err := f.frameworks.Delete(ctx, "Baseline"); err != nil {
		t.Fatal(err)
	}
	if got, err = compliance.Summaries(ctx, views.Filter{}, []string{"Baseline"}); err != nil || len(got) != 1 || len(got[0].Frameworks) != 0 {
		t.Errorf("Summaries() after the delete = %+v, %v; want no framework", got, err)
	}
}
