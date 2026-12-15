package views_test

import (
	"encoding/json"
	"math"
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
	extractor := extract.ConfigurationScanSummary{}
	key := hub.ObjectKey{
		Cluster: f.ids[cluster], Kind: extractor.Kind(), Namespace: "hub-e2e-config", Name: "deployment-scanned",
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

	compliance, err := views.NewCompliance(f.index, f.registry)
	if err != nil {
		t.Fatal(err)
	}
	clusters, err := compliance.Summaries(t.Context(), views.Filter{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(clusters) != 2 || clusters[0].Cluster != "empty" || clusters[1].Cluster != "prod" {
		t.Fatalf("Summaries() clusters = %+v, want empty then prod", clusters)
	}
	if len(clusters[0].Frameworks) != 15 || len(clusters[1].Frameworks) != 15 {
		t.Fatalf("framework counts = %d, %d; want 15 each", len(clusters[0].Frameworks), len(clusters[1].Frameworks))
	}
	wantScores := map[string]float64{
		"AgentRuntimeHardening": 0, "AllControls": 12.758620689655172, "ArmoBest": 22.5,
		"DevOpsBest": 56, "ISM": 40, "MITRE": 22.22222222222222, "NSA": 26.923076923076923,
		"SOC2": 14.285714285714286, "cis-aks-t1.2.0": 3.8461538461538463, "cis-aks-t1.8.0": 3.5714285714285716,
		"cis-eks-t1.7.0": 4.444444444444445, "cis-eks-t1.8.0": 4.081632653061225,
		"cis-gke-v1.9.0": 7.5, "cis-v1.10.0": 3.875968992248062, "cis-v1.12.0": 3.816793893129771,
	}
	for _, framework := range clusters[1].Frameworks {
		want, ok := wantScores[framework.Name]
		if !ok || math.Abs(framework.Score-want) > 1e-10 {
			t.Errorf("framework %q score = %v, want %v", framework.Name, framework.Score, want)
		}
	}
	if got, err := compliance.Summaries(t.Context(), views.Filter{Namespace: "missing"}, nil); err != nil || len(got) != 0 {
		t.Errorf("Summaries() with an unmatched namespace = %+v, %v; want empty", got, err)
	}
	if got, err := compliance.Summaries(t.Context(), views.Filter{Namespace: views.ClusterWide}, nil); err != nil || len(got) != 0 {
		t.Errorf("Summaries() of cluster-scoped resources = %+v, %v; want empty: the sample has a namespace", got, err)
	}
	got, err := compliance.Summaries(t.Context(), views.Filter{Cluster: "prod"}, []string{"nsa", "MITRE", "missing"})
	if err != nil || len(got) != 1 || len(got[0].Frameworks) != 2 ||
		got[0].Frameworks[0].Name != "MITRE" || got[0].Frameworks[1].Name != "NSA" ||
		math.Abs(got[0].Frameworks[1].Score-wantScores["NSA"]) > 1e-10 {
		t.Errorf("Summaries() of MITRE and nsa = %+v, %v; want MITRE and NSA, in that order, with their scores", got, err)
	}
	if got, err := compliance.Summaries(t.Context(), views.Filter{Cluster: "unknown"}, nil); err != nil || len(got) != 0 {
		t.Errorf("Summaries() with an unknown cluster = %+v, %v; want empty", got, err)
	}

	workloads, err := compliance.Workloads(t.Context(), views.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(workloads) != 2 || workloads[0].Score != nil || workloads[1].Score == nil ||
		math.Abs(*workloads[1].Score-61.666666666666664) > 1e-10 {
		t.Fatalf("Workloads() = %+v; want empty score for empty cluster and 61.666... for prod", workloads)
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
