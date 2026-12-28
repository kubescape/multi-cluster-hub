package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/clusters"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/ingest"
)

var configMaps = hub.Kind{Version: "v1", Resource: "configmaps"}

// options are what a hub on the stores needs to serve the routes that read no objects.
func (s testStores) options() Options {
	return Options{Settings: s.settings, Credentials: s.credentials, Registry: s.registry, HubToken: s.tokens}
}

func (s testStores) handler() http.Handler {
	return NewHandler(s.options())
}

// objectsHandler serves the routes that read objects, and returns the ingester that holds them.
func (s testStores) objectsHandler(t *testing.T) (http.Handler, *ingest.Ingester) {
	t.Helper()
	ingester := hubIngester(t, s)
	options := s.options()
	options.Objects, options.Ingester = ingester, ingester
	return NewHandler(options), ingester
}

// put stores an object of the cluster "prod".
func (s testStores) put(t *testing.T, ingester *ingest.Ingester, kind hub.Kind, namespace, name, object string) hub.ObjectKey {
	t.Helper()
	key := hub.ObjectKey{Cluster: hub.ClusterID(s.account), Kind: kind, Namespace: namespace, Name: name}
	if err := ingester.Put(t.Context(), key, []byte(object)); err != nil {
		t.Fatal(err)
	}
	return key
}

// call sends a request with the hub token of the tests.
func call(handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	return callAs(handler, "Bearer "+testHubToken, method, path, body)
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
		"  --set accessKey=" + added.Credentials.AccessKey + " \\\n" +
		"  --set capabilities.syncVulnerabilities=enable --set capabilities.syncConfigurationScanSummaries=enable --set synchronizer.readOnlyRBAC=true"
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
	handler := NewHandler(Options{Settings: newSettings(t, ""), Credentials: s.credentials, Registry: s.registry, HubToken: s.tokens})
	if rec := call(handler, http.MethodPost, "/api/v1/clusters", `{"name": "staging"}`); rec.Code != http.StatusConflict {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusConflict)
	}
	if clusters, _ := s.registry.List(t.Context()); len(clusters) != 1 {
		t.Errorf("the registry has %d clusters, want only prod", len(clusters))
	}
}

func TestListClusters(t *testing.T) {
	s := newStores(t)
	handler, ingester := s.objectsHandler(t)
	if rec := call(handler, http.MethodPost, "/api/v1/clusters", `{"name": "dev"}`); rec.Code != http.StatusCreated {
		t.Fatalf("add: status = %d", rec.Code)
	}
	if err := s.registry.Connect(t.Context(), hub.ClusterID(s.account), "c1", func() {}); err != nil {
		t.Fatal(err)
	}
	summaries := hub.Kind{Group: "spdx.softwarecomposition.kubescape.io", Version: "v1beta1", Resource: "vulnerabilitymanifestsummaries"}
	s.put(t, ingester, summaries, "default", "web", `{"metadata":{"name":"web"}}`)
	s.put(t, ingester, configMaps, "default", "a", `{"metadata":{"name":"a"}}`)
	newest, err := ingester.Stat(t.Context(), s.put(t, ingester, configMaps, "prod", "b", `{"metadata":{"name":"b"}}`))
	if err != nil {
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
	if dev.Name != "dev" || dev.Status != "Disconnected" || dev.LastSeen != nil || dev.ObjectCount != 0 {
		t.Errorf("dev = %+v, want disconnected, never seen and without objects", dev)
	}
	if prod.Name != "prod" || string(prod.ID) != s.account || prod.Status != "Connected" || prod.LastSeen == nil {
		t.Errorf("prod = %+v, want connected and seen", prod)
	}
	wantKinds := []kindCount{
		{Group: "", Version: "v1", Resource: "configmaps", Objects: 2},
		{Group: summaries.Group, Version: "v1beta1", Resource: "vulnerabilitymanifestsummaries", Objects: 1},
	}
	if prod.ObjectCount != 3 || !slices.Equal(prod.SyncedKinds, wantKinds) {
		t.Errorf("prod has %d objects of %+v, want 3 of %+v", prod.ObjectCount, prod.SyncedKinds, wantKinds)
	}
	if prod.DataAsOf == nil || !prod.DataAsOf.Equal(newest.SyncedAt) || prod.DataAsOf.Location() != time.UTC {
		t.Errorf("prod dataAsOf = %v, want %v in UTC", prod.DataAsOf, newest.SyncedAt.UTC())
	}
	// The spec requires these fields even for a cluster without objects.
	if !strings.Contains(rec.Body.String(), `"dataAsOf":null,"objectCount":0,"syncedKinds":[]`) {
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

func TestRemoveCluster(t *testing.T) {
	s := newStores(t)
	handler, ingester := s.objectsHandler(t)
	key := s.put(t, ingester, configMaps, "default", "kept", `{"metadata":{"name":"kept"}}`)

	if rec := call(handler, http.MethodDelete, "/api/v1/clusters/prod", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("purge=false status = %d, want 400; body %s", rec.Code, rec.Body)
	}
	if rec := call(handler, http.MethodDelete, "/api/v1/clusters/prod?purge=false", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("explicit purge=false status = %d, want 400; body %s", rec.Code, rec.Body)
	}
	if rec := call(handler, http.MethodDelete, "/api/v1/clusters/missing?purge=true", ""); rec.Code != http.StatusNotFound {
		t.Errorf("missing status = %d, want 404; body %s", rec.Code, rec.Body)
	}
	if rec := call(handler, http.MethodDelete, "/api/v1/clusters/prod?purge=true", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("purge=true status = %d, want 204; body %s", rec.Code, rec.Body)
	}
	if _, err := s.registry.Get(t.Context(), hub.ClusterID(s.account)); !errors.Is(err, hub.ErrNotFound) {
		t.Errorf("registry Get() error = %v, want ErrNotFound", err)
	}
	if err := s.credentials.Verify(t.Context(), hub.ClusterID(s.account), s.accessKey); !errors.Is(err, hub.ErrUnauthorized) {
		t.Errorf("credential Verify() error = %v, want ErrUnauthorized", err)
	}
	if _, err := ingester.Get(t.Context(), key); !errors.Is(err, hub.ErrNotFound) {
		t.Errorf("object Get() error = %v, want ErrNotFound", err)
	}
}

func TestUpdateCluster(t *testing.T) {
	s := newStores(t)
	options := s.options()
	ingester := hubIngester(t, s)
	options.Objects, options.Ingester, options.DefaultPassInterval = ingester, ingester, time.Hour
	handler := NewHandler(options)
	patch := func(body string) (clusterBody, *httptest.ResponseRecorder) {
		t.Helper()
		rec := call(handler, http.MethodPatch, "/api/v1/clusters/prod", body)
		var cluster clusterBody
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &cluster); err != nil {
				t.Fatal(err)
			}
		}
		return cluster, rec
	}
	stored := func() *time.Duration {
		t.Helper()
		cluster, err := s.registry.Get(t.Context(), hub.ClusterID(s.account))
		if err != nil {
			t.Fatal(err)
		}
		return cluster.PassInterval
	}

	steps := []struct {
		body, own, effective string
		stored               *time.Duration
	}{
		{`{"reconcileInterval": "90m"}`, "1h30m", "1h30m", new(90 * time.Minute)},
		{`{}`, "1h30m", "1h30m", new(90 * time.Minute)},
		{`{"reconcileInterval": "0"}`, "0", "0", new(time.Duration(0))},
		{`{"reconcileInterval": null}`, "", "1h", nil},
	}
	for _, step := range steps {
		cluster, rec := patch(step.body)
		if rec.Code != http.StatusOK {
			t.Fatalf("PATCH %s: status = %d, body %s", step.body, rec.Code, rec.Body)
		}
		own := ""
		if cluster.ReconcileInterval != nil {
			own = *cluster.ReconcileInterval
		}
		if cluster.Name != "prod" || own != step.own || cluster.EffectiveReconcileInterval != step.effective {
			t.Errorf("PATCH %s = %+v, want own %q and effective %q", step.body, cluster, step.own, step.effective)
		}
		if got := stored(); (got == nil) != (step.stored == nil) || (got != nil && *got != *step.stored) {
			t.Errorf("PATCH %s stored %v, want %v", step.body, got, step.stored)
		}
	}
	if _, rec := patch(`{}`); !strings.Contains(rec.Body.String(), `"reconcileInterval":null,"effectiveReconcileInterval":"1h"`) {
		t.Errorf("a cleared interval is not null in the body: %s", rec.Body)
	}

	for _, body := range []string{``, `null`, `[]`, `{"reconcileInterval": 30}`, `{"reconcileInterval": "soon"}`,
		`{"reconcileInterval": "500ms"}`, `{"reconcileInterval": "-1m"}`, `{"reconcileInterval": "25h"}`, `{"name": "dev"}`} {
		if _, rec := patch(body); rec.Code != http.StatusBadRequest {
			t.Errorf("PATCH %s: status = %d, want 400; body %s", body, rec.Code, rec.Body)
		}
	}
	if stored() != nil {
		t.Error("a rejected PATCH changed the interval")
	}
	if rec := call(handler, http.MethodPatch, "/api/v1/clusters/missing", `{"reconcileInterval": "1m"}`); rec.Code != http.StatusNotFound {
		t.Errorf("unknown cluster: status = %d, want 404; body %s", rec.Code, rec.Body)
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
		{"https://x.y.z/ks-multi-hub", "--set server=x.y.z/ks-multi-hub \\"},
		{"http://x.y.z:8080/ks-multi-hub", "--set server=http://x.y.z:8080/ks-multi-hub \\"},
		{"https://x.y.z/team_a/ks-multi.hub", "--set server=x.y.z/team_a/ks-multi.hub \\"},
	}
	for _, tt := range tests {
		t.Run(tt.externalAddress, func(t *testing.T) {
			u, err := url.Parse(tt.externalAddress)
			if err != nil {
				t.Fatal(err)
			}
			command := clusters.HelmCommand(u, hub.Cluster{ID: "id", Name: "prod"}, "key")
			if !strings.Contains(command, "\n  "+tt.want+"\n") {
				t.Errorf("command:\n%s\nwant a line %q", command, tt.want)
			}
		})
	}
}
