package server

import (
	"encoding/json"
	"math"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/extract"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/views"
)

func TestComplianceEndpointsAndMetrics(t *testing.T) {
	s := newStores(t)
	sample, err := os.ReadFile("../extract/testdata/workloadconfigurationscansummary.json")
	if err != nil {
		t.Fatal(err)
	}
	ingester := hubIngester(t, s)
	s.put(t, ingester, extract.ConfigurationScanSummary{}.Kind(), "hub-e2e-config", "deployment-scanned", string(sample))
	index, err := sqlstore.NewIndex(s.db, sqlstore.RowTables)
	if err != nil {
		t.Fatal(err)
	}
	compliance, err := views.NewCompliance(index, s.registry)
	if err != nil {
		t.Fatal(err)
	}
	vulnerabilities := views.NewVulnerabilities(index, s.registry)
	workloads := views.NewWorkloads(vulnerabilities, compliance)
	handler := NewHandler(Options{
		Registry: s.registry, Objects: ingester, Compliance: compliance,
		Vulnerabilities: vulnerabilities, Workloads: workloads, HubToken: s.tokens,
	})

	rec := call(handler, http.MethodGet,
		"/api/v1/compliance?cluster=prod&namespace=hub-e2e-config&kind=deployment&workload=scanned&container=ignored", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/compliance = %d %s", rec.Code, rec.Body)
	}
	var response struct {
		Items []struct {
			Cluster    string `json:"cluster"`
			Frameworks []struct {
				Name  string  `json:"name"`
				Score float64 `json:"score"`
			} `json:"frameworks"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Cluster != "prod" || len(response.Items[0].Frameworks) != 15 {
		t.Fatalf("compliance body = %s; want one prod cluster with 15 frameworks", rec.Body)
	}
	wantFrameworkScores := map[string]float64{
		"AgentRuntimeHardening": 0, "AllControls": 12.758620689655172, "ArmoBest": 22.5,
		"DevOpsBest": 56, "ISM": 40, "MITRE": 22.22222222222222, "NSA": 26.923076923076923,
		"SOC2": 14.285714285714286, "cis-aks-t1.2.0": 3.8461538461538463, "cis-aks-t1.8.0": 3.5714285714285716,
		"cis-eks-t1.7.0": 4.444444444444445, "cis-eks-t1.8.0": 4.081632653061225,
		"cis-gke-v1.9.0": 7.5, "cis-v1.10.0": 3.87596899224806, "cis-v1.12.0": 3.81679389312977,
	}
	for _, framework := range response.Items[0].Frameworks {
		want, ok := wantFrameworkScores[framework.Name]
		if !ok || math.Abs(framework.Score-want) > 1e-10 {
			t.Errorf("framework %q score = %v, want %v", framework.Name, framework.Score, want)
		}
	}

	rec = call(handler, http.MethodGet, "/api/v1/compliance?framework=nsa&framework=MITRE", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || rec.Code != http.StatusOK ||
		len(response.Items) != 1 || len(response.Items[0].Frameworks) != 2 ||
		response.Items[0].Frameworks[0].Name != "MITRE" || response.Items[0].Frameworks[1].Name != "NSA" {
		t.Errorf("GET /api/v1/compliance?framework=nsa&framework=MITRE = %d %s; want MITRE and NSA", rec.Code, rec.Body)
	}
	rec = call(handler, http.MethodGet, "/api/v1/compliance?namespace=%3Ccluster-wide%3E", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"items":[]}` {
		t.Errorf("GET /api/v1/compliance of cluster-scoped resources = %d %s; want no items", rec.Code, rec.Body)
	}

	rec = call(handler, http.MethodGet, "/api/v1/frameworks", "")
	var frameworks struct {
		Items []struct {
			Name     string   `json:"name"`
			Custom   bool     `json:"custom"`
			Controls []string `json:"controls"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &frameworks); err != nil || rec.Code != http.StatusOK || len(frameworks.Items) != 15 {
		t.Fatalf("GET /api/v1/frameworks = %d %s; want the 15 bundled frameworks", rec.Code, rec.Body)
	}
	for _, framework := range frameworks.Items {
		if framework.Name == "NSA" && (framework.Custom || len(framework.Controls) != 26) {
			t.Errorf("NSA = %+v; want a bundled framework with 26 controls", framework)
		}
	}

	rec = call(handler, http.MethodGet,
		"/api/v1/workloads/scanned?cluster=prod&namespace=hub-e2e-config&kind=deployment", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/workloads/scanned = %d %s", rec.Code, rec.Body)
	}
	var workloadResponse struct {
		Items []struct {
			Cluster         string            `json:"cluster"`
			Namespace       string            `json:"namespace"`
			Kind            string            `json:"kind"`
			Workload        string            `json:"workload"`
			Containers      []json.RawMessage `json:"containers"`
			ComplianceScore *float64          `json:"complianceScore"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &workloadResponse); err != nil {
		t.Fatal(err)
	}
	if len(workloadResponse.Items) != 1 {
		t.Fatalf("workload body = %s; want one instance", rec.Body)
	}
	workload := workloadResponse.Items[0]
	if workload.Cluster != "prod" || workload.Namespace != "hub-e2e-config" || workload.Kind != "deployment" ||
		workload.Workload != "scanned" || len(workload.Containers) != 0 || workload.ComplianceScore == nil ||
		math.Abs(*workload.ComplianceScore-61.666666666666664) > 1e-10 {
		t.Errorf("workload body = %s; want a config-only instance with score 61.666...", rec.Body)
	}

	rec = call(handler, http.MethodGet, "/metrics", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d %s", rec.Code, rec.Body)
	}
	metrics := metricValues(t, rec.Body.String())
	if score, ok := metrics[`kubescape_hub_compliance_score{cluster="prod",framework="NSA"}`]; !ok ||
		math.Abs(score-26.923076923076923) > 1e-10 {
		t.Errorf("NSA metric = %v (present: %v), want 26.923...", score, ok)
	}
}
