package server

import (
	"encoding/json"
	"math"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/extract"
	"github.com/kubescape/multi-cluster-hub/internal/frameworks"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/views"
)

// frameworkService is the framework service on the test catalogue of internal/frameworks.
func (s testStores) frameworkService(t *testing.T) *frameworks.Service {
	t.Helper()
	catalogue, err := os.ReadFile("../frameworks/testdata/regolibrary.json")
	if err != nil {
		t.Fatal(err)
	}
	service, err := frameworks.New(sqlstore.NewFrameworkStore(s.db), catalogue)
	if err != nil {
		t.Fatal(err)
	}
	return service
}

// complianceHandler serves a hub whose cluster prod synced the sample configuration summary.
func complianceHandler(t *testing.T) http.Handler {
	t.Helper()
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
	service := s.frameworkService(t)
	compliance := views.NewCompliance(index, s.registry, service)
	vulnerabilities := views.NewVulnerabilities(index, s.registry)
	return NewHandler(Options{
		Registry: s.registry, Objects: ingester, Compliance: compliance, Frameworks: service,
		Vulnerabilities: vulnerabilities, Workloads: views.NewWorkloads(vulnerabilities, compliance), HubToken: s.tokens,
	})
}

type complianceResponse struct {
	Items []struct {
		Cluster    string `json:"cluster"`
		Frameworks []struct {
			Name   string  `json:"name"`
			Custom bool    `json:"custom"`
			Score  float64 `json:"score"`
		} `json:"frameworks"`
	} `json:"items"`
}

func TestComplianceEndpointsAndMetrics(t *testing.T) {
	handler := complianceHandler(t)

	rec := call(handler, http.MethodGet,
		"/api/v1/compliance?cluster=prod&namespace=hub-e2e-config&kind=deployment&workload=scanned&container=ignored", "")
	want := `{"items":[{"cluster":"prod","frameworks":[{"custom":false,"name":"MITRE","score":100},` +
		`{"custom":false,"name":"NSA","score":50},{"custom":false,"name":"cis-v1.12.0","score":50}]}]}`
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("GET /api/v1/compliance = %d %s, want %s", rec.Code, rec.Body, want)
	}

	var response complianceResponse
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
		*workload.ComplianceScore != 60 {
		t.Errorf("workload body = %s; want a config-only instance with score 60", rec.Body)
	}

	rec = call(handler, http.MethodGet, "/metrics", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d %s", rec.Code, rec.Body)
	}
	metrics := metricValues(t, rec.Body.String())
	if score, ok := metrics[`kubescape_hub_compliance_score{cluster="prod",framework="NSA"}`]; !ok || score != 50 {
		t.Errorf("NSA metric = %v (present: %v), want 50", score, ok)
	}
}

type frameworkResponse struct {
	Name            string   `json:"name"`
	Description     string   `json:"description"`
	Custom          bool     `json:"custom"`
	Controls        []string `json:"controls"`
	UnknownControls []string `json:"unknownControls"`
}

func decodeFramework(t *testing.T, body string) frameworkResponse {
	t.Helper()
	var framework frameworkResponse
	if err := json.Unmarshal([]byte(body), &framework); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return framework
}

func TestFrameworkEndpoints(t *testing.T) {
	handler := complianceHandler(t)

	rec := call(handler, http.MethodGet, "/api/v1/frameworks", "")
	var list struct {
		Items []frameworkResponse `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != http.StatusOK || len(list.Items) != 3 {
		t.Fatalf("GET /api/v1/frameworks = %d %s; want the 3 bundled frameworks of the test catalogue", rec.Code, rec.Body)
	}
	wantNSA := frameworkResponse{
		Name: "NSA", Description: "Implement NSA security advices for K8s",
		Controls: []string{"C-0001", "C-0002", "C-0004", "C-0012"}, UnknownControls: []string{},
	}
	if !reflect.DeepEqual(list.Items[1], wantNSA) {
		t.Errorf("NSA = %+v, want %+v", list.Items[1], wantNSA)
	}
	if rec := call(handler, http.MethodGet, "/api/v1/frameworks/nsa", ""); rec.Code != http.StatusOK || !reflect.DeepEqual(decodeFramework(t, rec.Body.String()), wantNSA) {
		t.Errorf("GET /api/v1/frameworks/nsa = %d %s, want NSA", rec.Code, rec.Body)
	}

	// Made after the scans: C-0004 failed, C-0012 passed, and no member knows X-404.
	rec = call(handler, http.MethodPost, "/api/v1/frameworks",
		`{"name":"Our Baseline","description":"<img src=x onerror=alert(1)>","controls":["C-0012","X-404","C-0004","C-0012"]}`)
	wantBaseline := frameworkResponse{
		Name: "Our Baseline", Description: "<img src=x onerror=alert(1)>", Custom: true,
		Controls: []string{"C-0004", "C-0012", "X-404"}, UnknownControls: []string{"X-404"},
	}
	if rec.Code != http.StatusCreated || !reflect.DeepEqual(decodeFramework(t, rec.Body.String()), wantBaseline) {
		t.Fatalf("POST /api/v1/frameworks = %d %s, want 201 and %+v", rec.Code, rec.Body, wantBaseline)
	}
	var response complianceResponse
	rec = call(handler, http.MethodGet, "/api/v1/compliance?framework=our%20baseline", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || len(response.Items) != 1 ||
		len(response.Items[0].Frameworks) != 1 || !response.Items[0].Frameworks[0].Custom ||
		math.Abs(response.Items[0].Frameworks[0].Score-200.0/3) > 1e-10 {
		t.Errorf("GET /api/v1/compliance of the new framework = %d %s; want a custom score of 66.67", rec.Code, rec.Body)
	}
	rec = call(handler, http.MethodGet, "/metrics", "")
	if score, ok := metricValues(t, rec.Body.String())[`kubescape_hub_compliance_score{cluster="prod",framework="Our Baseline"}`]; !ok ||
		math.Abs(score-200.0/3) > 1e-10 {
		t.Errorf("the metric of the new framework = %v (present: %v), want 66.67", score, ok)
	}

	rec = call(handler, http.MethodPut, "/api/v1/frameworks/OUR%20BASELINE", `{"description":"changed","controls":["C-0012"]}`)
	wantBaseline.Description, wantBaseline.Controls, wantBaseline.UnknownControls = "changed", []string{"C-0012"}, []string{}
	if rec.Code != http.StatusOK || !reflect.DeepEqual(decodeFramework(t, rec.Body.String()), wantBaseline) {
		t.Errorf("PUT /api/v1/frameworks/OUR%%20BASELINE = %d %s, want %+v", rec.Code, rec.Body, wantBaseline)
	}

	rec = call(handler, http.MethodPost, "/api/v1/frameworks/import",
		`{"name":"Imported","description":"a file","typeTags":["compliance"],"activeControls":[{"controlID":"C-0013","patch":{}}],
		"controls":[{"controlID":"C-0038","rules":[{"name":"r"}]}],"controlsIDs":["C-0014"]}`)
	wantImported := frameworkResponse{
		Name: "Imported", Description: "a file", Custom: true, Controls: []string{"C-0013", "C-0014", "C-0038"}, UnknownControls: []string{},
	}
	if rec.Code != http.StatusCreated || !reflect.DeepEqual(decodeFramework(t, rec.Body.String()), wantImported) {
		t.Errorf("POST /api/v1/frameworks/import = %d %s, want 201 and %+v", rec.Code, rec.Body, wantImported)
	}

	rec = call(handler, http.MethodGet, "/api/v1/controls", "")
	var controls struct {
		Version string               `json:"version"`
		Items   []frameworks.Control `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &controls); err != nil || rec.Code != http.StatusOK ||
		controls.Version != "regolibrary/v0.0.1" || len(controls.Items) != 7 ||
		controls.Items[0] != (frameworks.Control{ID: "C-0001", Name: "Forbidden Container Registries", Severity: "High"}) {
		t.Errorf("GET /api/v1/controls = %d %s; want the 7 controls of the test catalogue", rec.Code, rec.Body)
	}

	for _, refused := range []struct {
		method, path, body string
		status             int
	}{
		{http.MethodPost, "/api/v1/frameworks", `{"name":"-bad","controls":["C-0001"]}`, http.StatusBadRequest},
		{http.MethodPost, "/api/v1/frameworks", `{"name":"ok","controls":[]}`, http.StatusBadRequest},
		{http.MethodPost, "/api/v1/frameworks", `{"name":"ok","controls":["C-0001"],"rules":[]}`, http.StatusBadRequest},
		{http.MethodPost, "/api/v1/frameworks", `not json`, http.StatusBadRequest},
		{http.MethodPost, "/api/v1/frameworks", `{"name":"nsa","controls":["C-0001"]}`, http.StatusConflict},
		{http.MethodPost, "/api/v1/frameworks", `{"name":"our baseline","controls":["C-0001"]}`, http.StatusConflict},
		{http.MethodPost, "/api/v1/frameworks/import", `{"controlsIDs":["C-0001"]}`, http.StatusBadRequest},
		{http.MethodPost, "/api/v1/frameworks/import", `{"name":"x","controls":[{"name":"no ID"}]}`, http.StatusBadRequest},
		{http.MethodPost, "/api/v1/frameworks/import", `{"name":"Imported","controlsIDs":["C-0001"]}`, http.StatusConflict},
		{http.MethodGet, "/api/v1/frameworks/missing", "", http.StatusNotFound},
		{http.MethodPut, "/api/v1/frameworks/Our%20Baseline", `{"controls":[]}`, http.StatusBadRequest},
		{http.MethodPut, "/api/v1/frameworks/Our%20Baseline", `{"name":"Renamed","controls":["C-0001"]}`, http.StatusBadRequest},
		{http.MethodPut, "/api/v1/frameworks/missing", `{"controls":["C-0001"]}`, http.StatusNotFound},
		{http.MethodPut, "/api/v1/frameworks/NSA", `{"controls":["C-0001"]}`, http.StatusConflict},
		{http.MethodDelete, "/api/v1/frameworks/missing", "", http.StatusNotFound},
		{http.MethodDelete, "/api/v1/frameworks/mitre", "", http.StatusConflict},
		{http.MethodPost, "/api/v1/controls/reload", "", http.StatusConflict},
	} {
		rec := call(handler, refused.method, refused.path, refused.body)
		var body struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); rec.Code != refused.status || err != nil || body.Error == "" {
			t.Errorf("%s %s %s = %d %s, want %d with an error text", refused.method, refused.path, refused.body, rec.Code, rec.Body, refused.status)
		}
	}

	if rec := call(handler, http.MethodDelete, "/api/v1/frameworks/our%20baseline", ""); rec.Code != http.StatusNoContent {
		t.Errorf("DELETE /api/v1/frameworks/our%%20baseline = %d %s, want 204", rec.Code, rec.Body)
	}
	if rec := call(handler, http.MethodGet, "/api/v1/frameworks/Our%20Baseline", ""); rec.Code != http.StatusNotFound {
		t.Errorf("GET of the deleted framework = %d %s, want 404", rec.Code, rec.Body)
	}
}
