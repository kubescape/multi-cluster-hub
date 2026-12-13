package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

func TestGetObject(t *testing.T) {
	s := newStores(t)
	handler, ingester := s.objectsHandler(t)
	if _, err := s.registry.Add(t.Context(), "dev"); err != nil {
		t.Fatal(err)
	}
	// A number that a float64 cannot hold, and key order that a round trip would change.
	configMap := `{"metadata":{"name":"demo","namespace":"default","resourceVersion":"7"},"kind":"ConfigMap","data":{"big":9007199254740993,"on":"true"}}`
	configMapYAML := "data:\n  big: 9007199254740993\n  \"on\": \"true\"\nkind: ConfigMap\nmetadata:\n  name: demo\n  namespace: default\n  resourceVersion: \"7\"\n"
	node := `{"kind":"Node","metadata":{"name":"node-1"}}`
	summary := `{"kind":"VulnerabilityManifestSummary","metadata":{"name":"web","namespace":"default"}}`
	s.put(t, ingester, configMaps, "default", "demo", configMap)
	s.put(t, ingester, hub.Kind{Version: "v1", Resource: "nodes"}, "", "node-1", node)
	s.put(t, ingester, hub.Kind{Group: "spdx.softwarecomposition.kubescape.io", Version: "v1beta1", Resource: "vulnerabilitymanifestsummaries"}, "default", "web", summary)

	found := []struct {
		name        string
		path        string
		contentType string
		want        string
	}{
		{"JSON by default", "/api/v1/raw/prod/core/v1/configmaps/demo?namespace=default", "application/json", configMap},
		{"JSON", "/api/v1/raw/prod/core/v1/configmaps/demo?namespace=default&format=json", "application/json", configMap},
		{"YAML", "/api/v1/raw/prod/core/v1/configmaps/demo?namespace=default&format=yaml", "application/yaml", configMapYAML},
		{"cluster-scoped", "/api/v1/raw/prod/core/v1/nodes/node-1", "application/json", node},
		{"with a group", "/api/v1/raw/prod/spdx.softwarecomposition.kubescape.io/v1beta1/vulnerabilitymanifestsummaries/web?namespace=default", "application/json", summary},
	}
	for _, tt := range found {
		t.Run(tt.name, func(t *testing.T) {
			rec := call(handler, http.MethodGet, tt.path, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
			}
			if got := rec.Header().Get("Content-Type"); got != tt.contentType {
				t.Errorf("content type = %q, want %q", got, tt.contentType)
			}
			if got := rec.Body.String(); got != tt.want {
				t.Errorf("body:\n%s\nwant:\n%s", got, tt.want)
			}
		})
	}

	rejected := []struct {
		name string
		path string
		want int
	}{
		{"unknown cluster", "/api/v1/raw/staging/core/v1/configmaps/demo?namespace=default", http.StatusNotFound},
		{"another cluster", "/api/v1/raw/dev/core/v1/configmaps/demo?namespace=default", http.StatusNotFound},
		{"the cluster's ID instead of its name", "/api/v1/raw/" + s.account + "/core/v1/configmaps/demo?namespace=default", http.StatusNotFound},
		{"unknown name", "/api/v1/raw/prod/core/v1/configmaps/other?namespace=default", http.StatusNotFound},
		{"another namespace", "/api/v1/raw/prod/core/v1/configmaps/demo?namespace=prod", http.StatusNotFound},
		{"no namespace", "/api/v1/raw/prod/core/v1/configmaps/demo", http.StatusNotFound},
		{"another kind", "/api/v1/raw/prod/core/v1/secrets/demo?namespace=default", http.StatusNotFound},
		{"unknown format", "/api/v1/raw/prod/core/v1/configmaps/demo?namespace=default&format=xml", http.StatusBadRequest},
	}
	for _, tt := range rejected {
		t.Run(tt.name, func(t *testing.T) {
			rec := call(handler, http.MethodGet, tt.path, "")
			if rec.Code != tt.want || !strings.Contains(rec.Body.String(), `"error":`) {
				t.Errorf("GET = %d %s, want %d with an error", rec.Code, rec.Body, tt.want)
			}
		})
	}
}

func TestListObjects(t *testing.T) {
	s := newStores(t)
	handler, ingester := s.objectsHandler(t)
	s.put(t, ingester, configMaps, "prod", "api", `{"metadata":{"name":"api","resourceVersion":"3"}}`)
	s.put(t, ingester, configMaps, "default", "web", `{"metadata":{"name":"web","resourceVersion":"2"}}`)
	s.put(t, ingester, configMaps, "default", "db", `{"metadata":{"name":"db","resourceVersion":"1"}}`)
	s.put(t, ingester, hub.Kind{Version: "v1", Resource: "nodes"}, "", "node-1", `{"metadata":{"name":"node-1"}}`)

	list := func(t *testing.T, path string) []objectInfo {
		t.Helper()
		rec := call(handler, http.MethodGet, path, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
		}
		var body struct {
			Items []objectInfo `json:"items"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Items
	}
	names := func(items []objectInfo) string {
		var result []string
		for _, item := range items {
			result = append(result, item.Namespace+"/"+item.Name+"@"+item.ResourceVersion)
		}
		return strings.Join(result, " ")
	}

	items := list(t, "/api/v1/raw/prod/core/v1/configmaps")
	if got, want := names(items), "default/db@1 default/web@2 prod/api@3"; got != want {
		t.Errorf("configmaps = %s, want %s", got, want)
	}
	for _, item := range items {
		if time.Since(item.SyncedAt) > time.Minute || item.SyncedAt.Location() != time.UTC {
			t.Errorf("%s was synced at %v, want now in UTC", item.Name, item.SyncedAt)
		}
	}
	if got, want := names(list(t, "/api/v1/raw/prod/core/v1/configmaps?namespace=default")), "default/db@1 default/web@2"; got != want {
		t.Errorf("configmaps of default = %s, want %s", got, want)
	}
	if got, want := names(list(t, "/api/v1/raw/prod/core/v1/nodes")), "/node-1@"; got != want {
		t.Errorf("nodes = %s, want %s", got, want)
	}

	rec := call(handler, http.MethodGet, "/api/v1/raw/prod/core/v1/secrets", "")
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusOK || got != `{"items":[]}` {
		t.Errorf("a kind without objects: GET = %d %s, want 200 with an empty list", rec.Code, got)
	}
	if rec := call(handler, http.MethodGet, "/api/v1/raw/staging/core/v1/configmaps", ""); rec.Code != http.StatusNotFound {
		t.Errorf("unknown cluster: status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}
