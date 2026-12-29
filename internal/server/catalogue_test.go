package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/extract"
	"github.com/kubescape/multi-cluster-hub/internal/frameworks"
	"github.com/kubescape/multi-cluster-hub/internal/regolibrary"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/views"
)

// fakeReleases serves a regolibrary release v2.0.40 whose one compliance framework NSA has C-0004 and C-0099.
// The latest release redirects to it, as GitHub's does to its rolling tag.
func fakeReleases(t *testing.T) *httptest.Server {
	t.Helper()
	files := map[string]string{
		"frameworks": `[{"name":"NSA","typeTags":["compliance"],"controls":[{"controlID":"C-0004"},{"controlID":"C-0099"}]}]`,
		"controls":   `[{"controlID":"C-0004","name":"Resources memory limit and request","baseScore":8},{"controlID":"C-0099","name":"New","baseScore":2}]`,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if name, latest := strings.CutPrefix(r.URL.Path, "/releases/latest/download/"); latest {
			http.Redirect(w, r, "/releases/download/v2.0.40/"+name, http.StatusFound)
			return
		}
		file, ok := files[strings.TrimPrefix(r.URL.Path, "/releases/download/v2.0.40/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, file)
	}))
	t.Cleanup(server.Close)
	return server
}

// catalogueHandler serves a hub that loads its catalogue from releases, whose cluster prod synced the sample
// configuration summary.
func catalogueHandler(t *testing.T, releases string) http.Handler {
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
	bundled, err := os.ReadFile("../frameworks/testdata/regolibrary.json")
	if err != nil {
		t.Fatal(err)
	}
	source := regolibrary.Source{URL: releases + "/releases/latest/download"}
	service, err := frameworks.NewLoading(sqlstore.NewFrameworkStore(s.db), bundled, frameworks.Options{
		Catalogues: sqlstore.NewCatalogueStore(s.db), Load: source.Load, TakesVersion: true, LatestURL: source.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	compliance := views.NewCompliance(index, s.registry, service)
	vulnerabilities := views.NewVulnerabilities(index, s.registry)
	return NewHandler(Options{
		Registry: s.registry, Objects: ingester, Compliance: compliance, Frameworks: service,
		Vulnerabilities: vulnerabilities, Workloads: views.NewWorkloads(vulnerabilities, compliance), HubToken: s.tokens,
	})
}

type catalogueResponse struct {
	Version    string    `json:"version"`
	Bundled    bool      `json:"bundled"`
	URL        string    `json:"url"`
	LoadedAt   time.Time `json:"loadedAt"`
	Generation int64     `json:"generation"`
	Loading    bool      `json:"loading"`
}

func TestReloadCatalogue(t *testing.T) {
	releases := fakeReleases(t)
	handler := catalogueHandler(t, releases.URL)
	latest := releases.URL + "/releases/latest/download"

	var controls struct {
		Version   string               `json:"version"`
		Catalogue catalogueResponse    `json:"catalogue"`
		Items     []frameworks.Control `json:"items"`
	}
	rec := call(handler, http.MethodGet, "/api/v1/controls", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &controls); err != nil ||
		controls.Catalogue != (catalogueResponse{Version: "regolibrary/v0.0.1", Bundled: true, Loading: true}) {
		t.Fatalf("GET /api/v1/controls before a reload = %d %s; want the bundled catalogue", rec.Code, rec.Body)
	}
	if rec := call(handler, http.MethodPost, "/api/v1/frameworks", `{"name":"Ours","controls":["C-0099","C-0012"]}`); rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/frameworks = %d %s", rec.Code, rec.Body)
	}

	var reloaded struct {
		Catalogue catalogueResponse `json:"catalogue"`
		Replaced  bool              `json:"replaced"`
	}
	rec = call(handler, http.MethodPost, "/api/v1/controls/reload", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &reloaded); err != nil || rec.Code != http.StatusOK || !reloaded.Replaced ||
		reloaded.Catalogue.Version != "regolibrary/v2.0.40" || reloaded.Catalogue.Bundled || reloaded.Catalogue.URL != latest ||
		reloaded.Catalogue.Generation != 1 || time.Since(reloaded.Catalogue.LoadedAt) > time.Minute {
		t.Fatalf("POST /api/v1/controls/reload = %d %s; want v2.0.40 loaded", rec.Code, rec.Body)
	}
	rec = call(handler, http.MethodPost, "/api/v1/controls/reload", `{}`)
	if err := json.Unmarshal(rec.Body.Bytes(), &reloaded); err != nil || rec.Code != http.StatusOK || reloaded.Replaced || reloaded.Catalogue.Generation != 1 {
		t.Errorf("a second POST /api/v1/controls/reload = %d %s; want no replacement", rec.Code, rec.Body)
	}

	rec = call(handler, http.MethodGet, "/api/v1/controls", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &controls); err != nil || controls.Version != "regolibrary/v2.0.40" ||
		controls.Catalogue != reloaded.Catalogue || len(controls.Items) != 2 {
		t.Errorf("GET /api/v1/controls after the reload = %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Items []frameworkResponse `json:"items"`
	}
	rec = call(handler, http.MethodGet, "/api/v1/frameworks", "")
	want := []frameworkResponse{
		{Name: "NSA", Description: "", Controls: []string{"C-0004", "C-0099"}, UnknownControls: []string{}},
		{Name: "Ours", Description: "", Custom: true, Controls: []string{"C-0012", "C-0099"}, UnknownControls: []string{"C-0012"}},
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || !reflect.DeepEqual(list.Items, want) {
		t.Errorf("GET /api/v1/frameworks after the reload = %d %s; want %+v", rec.Code, rec.Body, want)
	}
	// The sample scan failed C-0004.
	rec = call(handler, http.MethodGet, "/api/v1/compliance?framework=NSA", "")
	if strings.TrimSpace(rec.Body.String()) != `{"items":[{"cluster":"prod","frameworks":[{"custom":false,"name":"NSA","score":50}]}]}` {
		t.Errorf("GET /api/v1/compliance?framework=NSA after the reload = %d %s", rec.Code, rec.Body)
	}

	metrics := metricValues(t, call(handler, http.MethodGet, "/metrics", "").Body.String())
	if value, ok := metrics[`kubescape_hub_regolibrary_catalogue_info{source="loaded",url="`+latest+`",version="regolibrary/v2.0.40"}`]; !ok || value != 1 {
		t.Errorf("the catalogue's info metric = %v (present: %v), want 1", value, ok)
	}
	if loadedAt := metrics["kubescape_hub_regolibrary_catalogue_loaded_timestamp_seconds"]; time.Since(time.Unix(int64(loadedAt), 0)) > time.Minute {
		t.Errorf("the catalogue's load time metric = %v, want about now", loadedAt)
	}

	for _, refused := range []struct {
		body   string
		status int
		text   string
	}{
		{`{"version":"latest"}`, http.StatusBadRequest, "release tag"},
		{`{"tag":"v2.0.40"}`, http.StatusBadRequest, "unknown field"},
		{`not json`, http.StatusBadRequest, "not a valid reload request"},
		{`{"version":"v2.0.99"}`, http.StatusBadGateway, "v2.0.99/frameworks: not found"},
	} {
		rec := call(handler, http.MethodPost, "/api/v1/controls/reload", refused.body)
		if rec.Code != refused.status || !strings.Contains(rec.Body.String(), refused.text) {
			t.Errorf("POST /api/v1/controls/reload %s = %d %s; want %d with %q", refused.body, rec.Code, rec.Body, refused.status, refused.text)
		}
	}
	rec = call(handler, http.MethodGet, "/api/v1/controls", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &controls); err != nil || controls.Catalogue != reloaded.Catalogue {
		t.Errorf("GET /api/v1/controls after failed reloads = %d %s; want v2.0.40 still", rec.Code, rec.Body)
	}
}

func TestBundledCatalogueMetric(t *testing.T) {
	metrics := metricValues(t, call(complianceHandler(t), http.MethodGet, "/metrics", "").Body.String())
	if value, ok := metrics[`kubescape_hub_regolibrary_catalogue_info{source="bundled",url="",version="regolibrary/v0.0.1"}`]; !ok || value != 1 {
		t.Errorf("the catalogue's info metric = %v (present: %v), want 1", value, ok)
	}
	if _, ok := metrics["kubescape_hub_regolibrary_catalogue_loaded_timestamp_seconds"]; ok {
		t.Error("the bundled catalogue has a load time")
	}
}
