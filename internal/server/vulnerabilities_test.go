package server

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/extract"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/views"
)

// vulnerabilitiesHandler serves the hub's routes with a real summary synced by the
// cluster "prod" and none by the cluster "dev".
func vulnerabilitiesHandler(t *testing.T) http.Handler {
	t.Helper()
	s := newStores(t)
	if _, err := s.registry.Add(t.Context(), "dev"); err != nil {
		t.Fatal(err)
	}
	summary, err := os.ReadFile("../extract/testdata/vulnerabilitymanifestsummary.json")
	if err != nil {
		t.Fatal(err)
	}
	s.put(t, hubIngester(t, s), extract.VulnerabilitySummary{}.Kind(), "hub-e2e-vuln", "deployment-scanned-second", string(summary))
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
	return NewHandler(Options{
		Registry: s.registry, Compliance: compliance, Vulnerabilities: vulnerabilities, Workloads: workloads, HubToken: s.tokens,
	})
}

const (
	sampleCounts = `"critical":{"all":1,"relevant":0},"high":{"all":0,"relevant":0}`
	restOfCounts = `"low":{"all":2,"relevant":0},"medium":{"all":5,"relevant":0}`
	noCounts     = `"negligible":{"all":0,"relevant":0},"unknown":{"all":0,"relevant":0}`
	// A container's body ends with its last counts and the references to its objects, sorted by key.
	containerEnd = `"negligible":{"all":0,"relevant":0},` +
		`"summaryRef":{"group":"spdx.softwarecomposition.kubescape.io","name":"deployment-scanned-second","namespace":"hub-e2e-vuln","resource":"vulnerabilitymanifestsummaries","version":"v1beta1"},` +
		`"unknown":{"all":0,"relevant":0},` +
		`"vulnerabilitiesRef":{"all":{"group":"spdx.softwarecomposition.kubescape.io","name":"docker.io-library-busybox-1.36-b11662","namespace":"kubescape","resource":"vulnerabilitymanifests","version":"v1beta1"},"relevant":null}`
)

func TestVulnerabilityEndpoints(t *testing.T) {
	handler := vulnerabilitiesHandler(t)
	total := `{"items":[{"cluster":"prod",` + sampleCounts + `,` + restOfCounts + `,` + noCounts + `}]}`
	workload := `{"items":[{"cluster":"prod","container":"second",` + sampleCounts +
		`,"image":"docker.io/library/busybox:1.36","kind":"deployment",` + restOfCounts +
		`,"namespace":"hub-e2e-vuln",` + containerEnd + `,"workload":"scanned"}]}`
	instance := `{"items":[{"cluster":"prod","complianceScore":null,"containers":[{"container":"second",` + sampleCounts +
		`,"image":"docker.io/library/busybox:1.36",` + restOfCounts + `,` + containerEnd +
		`}],"kind":"deployment","namespace":"hub-e2e-vuln","workload":"scanned"}]}`
	const none = `{"items":[]}`
	const options = `{"clusters":["prod"],"containers":["second"],"kinds":["deployment"],"namespaces":["hub-e2e-vuln"],"workloads":["scanned"]}`
	tests := []struct {
		path string
		want string
	}{
		{"/api/v1/vulnerabilities", total},
		{"/api/v1/vulnerabilities?cluster=prod", total},
		{"/api/v1/vulnerabilities?cluster=dev", none},
		{"/api/v1/vulnerabilities?cluster=unknown", none},
		{"/api/v1/vulnerabilities?namespace=hub-e2e-vuln&kind=deployment&workload=scanned&container=second", total},
		{"/api/v1/vulnerabilities?container=first", none},
		{"/api/v1/vulnerabilities/workloads", workload},
		{"/api/v1/vulnerabilities/workloads?cluster=prod&namespace=hub-e2e-vuln&severity=medium", workload},
		{"/api/v1/vulnerabilities/workloads?cluster=dev", none},
		{"/api/v1/vulnerabilities/workloads?namespace=default", none},
		{"/api/v1/vulnerabilities/workloads?severity=high", none},
		{"/api/v1/vulnerabilities/workloads?kind=deployment&workload=scanned&container=second", workload},
		{"/api/v1/vulnerabilities/workloads?kind=statefulset", none},
		{"/api/v1/workloads/scanned", instance},
		{"/api/v1/workloads/scanned?cluster=prod&namespace=hub-e2e-vuln&kind=deployment&container=second", instance},
		{"/api/v1/workloads/scanned?cluster=dev", none},
		{"/api/v1/workloads/scanned?container=first", none},
		{"/api/v1/filters", options},
		{"/api/v1/filters?cluster=prod&namespace=hub-e2e-vuln&kind=deployment&workload=scanned&container=second", options},
		{"/api/v1/filters?cluster=dev", `{"clusters":["prod"],"containers":[],"kinds":[],"namespaces":[],"workloads":[]}`},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rec := call(handler, http.MethodGet, tt.path, "")
			if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusOK || got != tt.want {
				t.Errorf("GET = %d %s\nwant 200 %s", rec.Code, got, tt.want)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("content type = %q", got)
			}
		})
	}

	rec := call(handler, http.MethodGet, "/api/v1/vulnerabilities/workloads?severity=severe", "")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "critical, high, medium, low, negligible, unknown") {
		t.Errorf("unknown severity: GET = %d %s, want 400 that names the severities", rec.Code, rec.Body)
	}
	rec = call(handler, http.MethodGet, "/api/v1/workloads/second", "")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "no such workload") {
		t.Errorf("unknown workload: GET = %d %s, want 404", rec.Code, rec.Body)
	}
}
