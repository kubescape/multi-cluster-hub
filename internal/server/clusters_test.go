package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

func (s testStores) handler() http.Handler {
	return NewHandler(Options{Settings: s.settings, Credentials: s.credentials, Registry: s.registry})
}

func call(handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	return rec
}

type addedCluster struct {
	Cluster     clusterBody `json:"cluster"`
	Credentials struct {
		Account   string `json:"account"`
		AccessKey string `json:"accessKey"`
	} `json:"credentials"`
	HelmCommand string `json:"helmCommand"`
}

func TestAddCluster(t *testing.T) {
	s := newStores(t)
	rec := call(s.handler(), http.MethodPost, "/api/v1/clusters", `{"name": "staging"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	var added addedCluster
	if err := json.Unmarshal(rec.Body.Bytes(), &added); err != nil {
		t.Fatal(err)
	}

	if c := added.Cluster; c.ID == "" || c.Name != "staging" || c.Status != "Disconnected" || c.LastSeen != nil {
		t.Errorf("cluster = %+v", c)
	}
	if added.Credentials.Account != string(added.Cluster.ID) {
		t.Errorf("account %q differs from the cluster ID %q", added.Credentials.Account, added.Cluster.ID)
	}
	if registered, err := s.registry.Get(t.Context(), added.Cluster.ID); err != nil || registered.Name != "staging" {
		t.Errorf("registry has %+v, %v", registered, err)
	}
	if err := s.credentials.Verify(t.Context(), added.Cluster.ID, added.Credentials.AccessKey); err != nil {
		t.Errorf("the returned access key does not verify: %v", err)
	}
	want := "helm upgrade --install kubescape kubescape/kubescape-operator \\\n" +
		"  --namespace kubescape --create-namespace \\\n" +
		"  --set clusterName=staging \\\n" +
		"  --set server=hub.example.com \\\n" +
		"  --set account=" + added.Credentials.Account + " \\\n" +
		"  --set accessKey=" + added.Credentials.AccessKey
	if added.HelmCommand != want {
		t.Errorf("helm command:\n%s\nwant:\n%s", added.HelmCommand, want)
	}
}

func TestAddClusterRejects(t *testing.T) {
	s := newStores(t)
	handler := s.handler()
	tests := []struct {
		name string
		body string
		want int
	}{
		{"no body", ``, http.StatusBadRequest},
		{"not JSON", `staging`, http.StatusBadRequest},
		{"no name", `{}`, http.StatusBadRequest},
		{"upper case", `{"name": "Staging"}`, http.StatusBadRequest},
		{"underscore", `{"name": "my_cluster"}`, http.StatusBadRequest},
		{"leading dash", `{"name": "-staging"}`, http.StatusBadRequest},
		{"shell characters", `{"name": "a;id"}`, http.StatusBadRequest},
		{"too long", `{"name": "` + strings.Repeat("a", 64) + `"}`, http.StatusBadRequest},
		{"unknown field", `{"name": "staging", "id": "x"}`, http.StatusBadRequest},
		{"taken name", `{"name": "prod"}`, http.StatusConflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if rec := call(handler, http.MethodPost, "/api/v1/clusters", tt.body); rec.Code != tt.want {
				t.Errorf("status = %d, want %d; body %s", rec.Code, tt.want, rec.Body)
			}
		})
	}
	if clusters, _ := s.registry.List(t.Context()); len(clusters) != 1 {
		t.Errorf("the registry has %d clusters after rejected requests, want only prod", len(clusters))
	}
}

func TestAddClusterNeedsAnExternalAddress(t *testing.T) {
	s := newStores(t)
	handler := NewHandler(Options{Settings: newSettings(t, ""), Credentials: s.credentials, Registry: s.registry})
	if rec := call(handler, http.MethodPost, "/api/v1/clusters", `{"name": "staging"}`); rec.Code != http.StatusConflict {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusConflict)
	}
	if clusters, _ := s.registry.List(t.Context()); len(clusters) != 1 {
		t.Errorf("the registry has %d clusters, want only prod", len(clusters))
	}
}

func TestListClusters(t *testing.T) {
	s := newStores(t)
	handler := s.handler()
	if rec := call(handler, http.MethodPost, "/api/v1/clusters", `{"name": "dev"}`); rec.Code != http.StatusCreated {
		t.Fatalf("add: status = %d", rec.Code)
	}
	if err := s.registry.Connect(t.Context(), hub.ClusterID(s.account), "c1", func() {}); err != nil {
		t.Fatal(err)
	}

	rec := call(handler, http.MethodGet, "/api/v1/clusters", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var list struct {
		Items []clusterBody `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 2 {
		t.Fatalf("items = %+v, want dev and prod", list.Items)
	}
	dev, prod := list.Items[0], list.Items[1]
	if dev.Name != "dev" || dev.Status != "Disconnected" || dev.LastSeen != nil {
		t.Errorf("dev = %+v, want disconnected and never seen", dev)
	}
	if prod.Name != "prod" || string(prod.ID) != s.account || prod.Status != "Connected" || prod.LastSeen == nil {
		t.Errorf("prod = %+v, want connected and seen", prod)
	}
	// The spec requires these fields even while the hub stores no objects.
	if !strings.Contains(rec.Body.String(), `"dataAsOf":null`) || !strings.Contains(rec.Body.String(), `"syncedKinds":[]`) {
		t.Errorf("body = %s", rec.Body)
	}
}

func TestListClustersWhenThereAreNone(t *testing.T) {
	s := newStores(t)
	if err := s.registry.Remove(t.Context(), hub.ClusterID(s.account)); err != nil {
		t.Fatal(err)
	}
	rec := call(s.handler(), http.MethodGet, "/api/v1/clusters", "")
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusOK || got != `{"items":[]}` {
		t.Errorf("GET = %d %s, want 200 with an empty list", rec.Code, got)
	}
}

func TestHelmCommandServerValue(t *testing.T) {
	tests := []struct {
		externalAddress string
		want            string
	}{
		{"https://hub.example.com", "--set server=hub.example.com \\"},
		{"https://hub.example.com:8443", "--set server=hub.example.com:8443 \\"},
		{"http://172.31.75.164:8765", "--set server=http://172.31.75.164:8765 \\"},
		{"http://[::1]:8765", "--set server='http://[::1]:8765' \\"},
		{"https://x.y.z/ks-multi-hub", "--set server=x.y.z \\"},
		{"http://x.y.z:8080/ks-multi-hub", "--set server=http://x.y.z:8080 \\"},
	}
	for _, tt := range tests {
		t.Run(tt.externalAddress, func(t *testing.T) {
			u, err := url.Parse(tt.externalAddress)
			if err != nil {
				t.Fatal(err)
			}
			command := helmCommand(u, hub.Cluster{ID: "id", Name: "prod"}, "key")
			if !strings.Contains(command, "\n  "+tt.want+"\n") {
				t.Errorf("command:\n%s\nwant a line %q", command, tt.want)
			}
		})
	}
}
