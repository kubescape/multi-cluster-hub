package syncadapter_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	"github.com/kubescape/backend/pkg/servicediscovery"
	v3 "github.com/kubescape/backend/pkg/servicediscovery/v3"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/ingest"
	"github.com/kubescape/multi-cluster-hub/internal/s3store"
	"github.com/kubescape/multi-cluster-hub/internal/s3store/s3storetest"
	"github.com/kubescape/multi-cluster-hub/internal/server"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/sqlstoretest"
	"github.com/kubescape/multi-cluster-hub/internal/syncadapter"
	storageutils "github.com/kubescape/storage/pkg/utils"
	"github.com/kubescape/synchronizer/adapters"
	"github.com/kubescape/synchronizer/core"
	"github.com/kubescape/synchronizer/domain"
)

const waitTimeout = 5 * time.Second

// recordingIngester records puts, patches and deletes, answers Stat from the
// puts, and holds no objects to reconcile. Any other call panics: the embedded
// interface is nil.
type recordingIngester struct {
	hub.Ingester
	mu        sync.Mutex
	objects   map[hub.ObjectKey][]byte
	patches   []string
	deleted   []hub.ObjectKey
	statErr   error
	patchErr  error
	countsErr error
}

func newRecordingIngester() *recordingIngester {
	return &recordingIngester{objects: map[hub.ObjectKey][]byte{}}
}

func (g *recordingIngester) Put(_ context.Context, key hub.ObjectKey, object []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.objects[key] = bytes.Clone(object)
	return nil
}

func (g *recordingIngester) Patch(_ context.Context, key hub.ObjectKey, checksum string, patch []byte) error {
	g.patches = append(g.patches, key.Name+" "+checksum+" "+string(patch))
	return g.patchErr
}

func (g *recordingIngester) Counts(context.Context, hub.ClusterID) (map[hub.Kind]int, error) {
	return nil, g.countsErr
}

func (g *recordingIngester) List(context.Context, hub.ClusterID, hub.Kind) ([]hub.ObjectMeta, error) {
	return nil, nil
}

func (g *recordingIngester) NewestSync(context.Context, hub.ClusterID) (time.Time, error) {
	return time.Time{}, nil
}

func (g *recordingIngester) Stat(_ context.Context, key hub.ObjectKey) (hub.ObjectMeta, error) {
	object, ok := g.object(key)
	switch {
	case g.statErr != nil:
		return hub.ObjectMeta{}, g.statErr
	case !ok:
		return hub.ObjectMeta{}, hub.ErrNotFound
	}
	checksum, err := storageutils.CanonicalHash(object)
	return hub.ObjectMeta{Key: key, Checksum: checksum}, err
}

// requests records the objects an adapter asks its cluster for.
type requests []struct{ name, base string }

func (r *requests) callbacks() domain.Callbacks {
	return domain.Callbacks{GetObject: func(_ context.Context, id domain.KindName, base []byte) error {
		*r = append(*r, struct{ name, base string }{id.Name, string(base)})
		return nil
	}}
}

func (g *recordingIngester) Delete(_ context.Context, key hub.ObjectKey) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.deleted = append(g.deleted, key)
	return nil
}

func (g *recordingIngester) object(key hub.ObjectKey) ([]byte, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	object, ok := g.objects[key]
	return object, ok
}

// stores are the real registry, credential store and settings on a fresh SQLite file.
// testHubToken is the hub token of the test hubs. apiCall sends it.
const testHubToken = "hub-token-of-the-tests"

type stores struct {
	registry    *sqlstore.Registry
	credentials *sqlstore.CredentialStore
	settings    *sqlstore.Settings
	tokens      *sqlstore.HubToken
}

func newStores(t *testing.T) stores {
	t.Helper()
	db := sqlstoretest.Migrated(t, sqlstoretest.SQLite)
	registry := sqlstore.NewRegistry(db, time.Minute)
	tokens := sqlstore.NewHubToken(db)
	if err := tokens.SetFirst(t.Context(), testHubToken, false); err != nil {
		t.Fatal(err)
	}
	return stores{
		registry:    registry,
		credentials: sqlstore.NewCredentialStore(db),
		settings:    sqlstore.NewSettings(db, "https://hub.example.com"),
		tokens:      tokens,
	}
}

// apiCall sends a request with the hub token to the hub's API.
func apiCall(t *testing.T, method, url, body string) *http.Response {
	t.Helper()
	request, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+testHubToken)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

// register adds a cluster and returns its ID and access key.
func (s stores) register(t *testing.T, name string) (hub.ClusterID, string) {
	t.Helper()
	cluster, err := s.registry.Add(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	accessKey, err := s.credentials.Issue(t.Context(), cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	return cluster.ID, accessKey
}

func (s stores) cluster(t *testing.T, id hub.ClusterID) hub.Cluster {
	t.Helper()
	cluster, err := s.registry.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return cluster
}

func identityContext(t *testing.T, account hub.ClusterID, cluster string) context.Context {
	return context.WithValue(t.Context(), domain.ContextKeyClientIdentifier,
		domain.ClientIdentifier{Account: string(account), Cluster: cluster, ConnectionId: "c1"})
}

// eventually waits until condition holds.
func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitTimeout)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

var (
	configMaps = domain.Kind{Version: "v1", Resource: "configmaps"}
	summaries  = domain.Kind{Group: "spdx.softwarecomposition.kubescape.io", Version: "v1beta1", Resource: "vulnerabilitymanifestsummaries"}
)

// newAdapter returns an adapter for a registered cluster, as the handler sets it up.
// Its callbacks drop the batches it sends.
func newAdapter(t *testing.T, ingester hub.Ingester) (*syncadapter.Adapter, context.Context, hub.ClusterID, stores) {
	t.Helper()
	s := newStores(t)
	id, _ := s.register(t, "prod")
	ctx := identityContext(t, id, "prod")
	adapter := syncadapter.New(ingester, s.registry, syncadapter.Options{})
	adapter.RegisterCallbacks(ctx, domain.Callbacks{
		Batch: func(context.Context, domain.Kind, domain.BatchType, domain.BatchItems) error { return nil },
	})
	return adapter, ctx, id, s
}

func TestAdapterForwardsPutAndDelete(t *testing.T) {
	ingester := newRecordingIngester()
	adapter, ctx, cluster, _ := newAdapter(t, ingester)

	tests := []struct {
		name string
		id   domain.KindName
		want hub.ObjectKey
	}{
		{
			name: "namespaced object in a named group",
			id:   domain.KindName{Kind: &summaries, Namespace: "payments", Name: "deployment-api"},
			want: hub.ObjectKey{
				Cluster:   cluster,
				Kind:      hub.Kind{Group: summaries.Group, Version: "v1beta1", Resource: summaries.Resource},
				Namespace: "payments", Name: "deployment-api",
			},
		},
		{
			name: "cluster-scoped object in the core group",
			id:   domain.KindName{Kind: &domain.Kind{Version: "v1", Resource: "nodes"}, Name: "node-1"},
			want: hub.ObjectKey{Cluster: cluster, Kind: hub.Kind{Version: "v1", Resource: "nodes"}, Name: "node-1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			object := []byte(`{"metadata":{"name":"` + tt.id.Name + `"}}`)
			if err := adapter.PutObject(ctx, tt.id, "", object); err != nil {
				t.Fatal(err)
			}
			if got, ok := ingester.object(tt.want); !ok || !bytes.Equal(got, object) {
				t.Errorf("ingester has %q under %+v, want %q", got, tt.want, object)
			}
			if err := adapter.DeleteObject(ctx, tt.id); err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(ingester.deleted, tt.want) {
				t.Errorf("ingester deleted %+v, want %+v among them", ingester.deleted, tt.want)
			}
		})
	}
}

func TestAdapterRejects(t *testing.T) {
	adapter, ctx, _, _ := newAdapter(t, newRecordingIngester())
	id := domain.KindName{Kind: &configMaps, Namespace: "default", Name: "demo"}
	noKind := domain.KindName{Namespace: "default", Name: "demo"}

	calls := map[string]error{
		"put without a kind":    adapter.PutObject(ctx, noKind, "", []byte(`{}`)),
		"delete without a kind": adapter.DeleteObject(ctx, noKind),
		"get object":            adapter.GetObject(ctx, id, nil),
		"batch":                 adapter.Batch(ctx, configMaps, domain.DefaultBatch, domain.BatchItems{}),
	}
	for name, err := range calls {
		if err == nil {
			t.Errorf("%s succeeded, want an error", name)
		}
	}
}

func TestAdapterVerifiesAnnouncedChecksums(t *testing.T) {
	ingester := newRecordingIngester()
	adapter, ctx, cluster, _ := newAdapter(t, ingester)
	var asked requests
	adapter.RegisterCallbacks(ctx, asked.callbacks())

	const stored = `{"metadata":{"name":"held"},"data":{"key":"1"}}`
	held := domain.KindName{Kind: &configMaps, Namespace: "default", Name: "held"}
	key := hub.ObjectKey{Cluster: cluster, Kind: hub.Kind{Version: "v1", Resource: "configmaps"}, Namespace: "default", Name: "held"}
	if err := ingester.Put(ctx, key, []byte(stored)); err != nil {
		t.Fatal(err)
	}
	same, err := storageutils.CanonicalHash([]byte(stored))
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		id       domain.KindName
		checksum string
		want     requests
	}{
		{name: "same checksum", id: held, checksum: same},
		{name: "another checksum", id: held, checksum: "another", want: requests{{"held", `{}`}}},
		{name: "object the hub lacks", id: domain.KindName{Kind: &configMaps, Namespace: "default", Name: "new"}, checksum: same, want: requests{{"new", `{}`}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			asked = nil
			if err := adapter.VerifyObject(ctx, tt.id, tt.checksum); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(asked, tt.want) {
				t.Errorf("object requests = %+v, want %+v", asked, tt.want)
			}
		})
	}

	asked = nil
	ingester.statErr = errors.New("store failure")
	if err := adapter.VerifyObject(ctx, held, "another"); !errors.Is(err, ingester.statErr) {
		t.Errorf("VerifyObject() with a failing store = %v, want the store's error", err)
	}
	if err := adapter.VerifyObject(ctx, domain.KindName{Namespace: "default", Name: "held"}, same); err == nil {
		t.Error("VerifyObject() without a kind succeeded")
	}
	if len(asked) != 0 {
		t.Errorf("object requests after failures = %+v, want none", asked)
	}
}

func TestAdapterAppliesPatches(t *testing.T) {
	failure := errors.New("store failure")
	tests := []struct {
		name     string
		patchErr error
		want     requests
		wantErr  error
	}{
		{name: "patch that applies"},
		{name: "result with another checksum", patchErr: hub.ErrChecksumMismatch, want: requests{{"demo", `{}`}}},
		{name: "failing store", patchErr: failure, wantErr: failure},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ingester := newRecordingIngester()
			ingester.patchErr = tt.patchErr
			adapter, ctx, _, _ := newAdapter(t, ingester)
			var asked requests
			adapter.RegisterCallbacks(ctx, asked.callbacks())

			id := domain.KindName{Kind: &configMaps, Namespace: "default", Name: "demo"}
			if err := adapter.PatchObject(ctx, id, "sum", []byte(`{"data":{"key":"2"}}`)); !errors.Is(err, tt.wantErr) {
				t.Errorf("PatchObject() = %v, want %v", err, tt.wantErr)
			}
			if want := []string{`demo sum {"data":{"key":"2"}}`}; !slices.Equal(ingester.patches, want) {
				t.Errorf("patches = %q, want %q", ingester.patches, want)
			}
			if !slices.Equal(asked, tt.want) {
				t.Errorf("object requests = %+v, want %+v", asked, tt.want)
			}
		})
	}
}

func TestAdapterIsRelatedToItsCluster(t *testing.T) {
	adapter, _, cluster, _ := newAdapter(t, newRecordingIngester())
	if !adapter.IsRelated(t.Context(), domain.ClientIdentifier{Account: string(cluster), Cluster: "prod"}) {
		t.Error("the adapter is not related to its own cluster")
	}
	if adapter.IsRelated(t.Context(), domain.ClientIdentifier{Account: "another", Cluster: "prod"}) {
		t.Error("the adapter is related to another account")
	}
}

func TestAdapterReportsItsConnection(t *testing.T) {
	adapter, ctx, cluster, s := newAdapter(t, newRecordingIngester())
	if err := adapter.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if got := s.cluster(t, cluster); !got.Connected || got.LastSeen.IsZero() {
		t.Errorf("after Start = %+v, want connected and seen", got)
	}
	if err := adapter.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if got := s.cluster(t, cluster); got.Connected {
		t.Errorf("after Stop = %+v, want not connected", got)
	}
}

// The sync handler records when a cluster was heard from; the adapter's messages leave it alone.
func TestAdapterLeavesLastSeenToTheHandler(t *testing.T) {
	adapter, ctx, cluster, s := newAdapter(t, newRecordingIngester())
	if err := adapter.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = adapter.Stop(ctx) })
	connected := s.cluster(t, cluster).LastSeen
	time.Sleep(5 * time.Millisecond)

	id := domain.KindName{Kind: &configMaps, Namespace: "default", Name: "a"}
	if err := adapter.PutObject(ctx, id, "", []byte(`{"metadata":{"name":"a"}}`)); err != nil {
		t.Fatal(err)
	}
	if err := adapter.DeleteObject(ctx, id); err != nil {
		t.Fatal(err)
	}
	if got := s.cluster(t, cluster).LastSeen; !got.Equal(connected) {
		t.Errorf("the adapter moved LastSeen from %v to %v", connected, got)
	}
}

func TestAdapterOfAnUnregisteredClusterDoesNotStart(t *testing.T) {
	s := newStores(t)
	ctx := identityContext(t, "unregistered", "prod")
	adapter := syncadapter.New(newRecordingIngester(), s.registry, syncadapter.Options{})
	adapter.RegisterCallbacks(ctx, domain.Callbacks{})
	if err := adapter.Start(ctx); err == nil {
		t.Error("Start() succeeded for a cluster that is not registered")
	}
}

// reconciliation is one batch the hub sends: a kind and its objects as namespace/name@resourceVersion.
type reconciliation struct {
	kind  domain.Kind
	items []string
}

// reconciliations records the reconciliation batches of an adapter. Sending the kind in failOn fails.
type reconciliations struct {
	mu     sync.Mutex
	sent   []reconciliation
	failOn string
}

func (r *reconciliations) record(_ context.Context, kind domain.Kind, batchType domain.BatchType, items domain.BatchItems) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if batchType != domain.ReconciliationBatch || items.Length() != len(items.NewChecksum) {
		return fmt.Errorf("batch of type %q with %d items, %d of them checksums", batchType, items.Length(), len(items.NewChecksum))
	}
	batch := reconciliation{kind: kind}
	for _, item := range items.NewChecksum {
		batch.items = append(batch.items, fmt.Sprintf("%s/%s@%d", item.Namespace, item.Name, item.ResourceVersion))
	}
	r.sent = append(r.sent, batch)
	if kind.Resource == r.failOn {
		return errors.New("send failure")
	}
	return nil
}

func (r *reconciliations) all() []reconciliation {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.sent)
}

// holdObjects stores two config maps and a node of the cluster, and an object of another cluster.
func holdObjects(t *testing.T, ingester hub.Ingester, cluster hub.ClusterID) []reconciliation {
	t.Helper()
	configMap, node := hub.Kind{Version: "v1", Resource: "configmaps"}, hub.Kind{Version: "v1", Resource: "nodes"}
	put := func(key hub.ObjectKey, resourceVersion string) {
		t.Helper()
		object := []byte(`{"metadata":{"name":"` + key.Name + `","resourceVersion":"` + resourceVersion + `"}}`)
		if err := ingester.Put(t.Context(), key, object); err != nil {
			t.Fatal(err)
		}
	}
	put(hub.ObjectKey{Cluster: cluster, Kind: configMap, Namespace: "default", Name: "b"}, "7")
	put(hub.ObjectKey{Cluster: cluster, Kind: configMap, Namespace: "default", Name: "a"}, "5")
	put(hub.ObjectKey{Cluster: cluster, Kind: node, Name: "node-1"}, "9")
	put(hub.ObjectKey{Cluster: "another", Kind: configMap, Namespace: "default", Name: "x"}, "3")
	return []reconciliation{
		{kind: configMaps, items: []string{"default/a@5", "default/b@7"}},
		{kind: domain.Kind{Version: "v1", Resource: "nodes"}, items: []string{"/node-1@9"}},
	}
}

func TestAdapterReconcilesAfterConnect(t *testing.T) {
	for _, failOn := range []string{"", "configmaps"} {
		t.Run("failing on "+failOn, func(t *testing.T) {
			ingester := realIngester(t)
			adapter, ctx, cluster, s := newAdapter(t, ingester)
			want := holdObjects(t, ingester, cluster)
			sent := &reconciliations{failOn: failOn}
			adapter.RegisterCallbacks(ctx, domain.Callbacks{Batch: sent.record})

			if err := adapter.Start(ctx); err != nil {
				t.Fatal(err)
			}
			if got := sent.all(); !reflect.DeepEqual(got, want) {
				t.Errorf("reconciliation batches = %+v, want %+v", got, want)
			}
			if !s.cluster(t, cluster).Connected {
				t.Error("the cluster is not connected")
			}
		})
	}
}

// While the connection lasts, the adapter repeats its pass: a reconciliation and a sweep.
func TestAdapterRepeatsItsPass(t *testing.T) {
	s := newStores(t)
	cluster, _ := s.register(t, "prod")
	ctx := identityContext(t, cluster, "prod")
	ingester := realIngester(t)
	one := holdObjects(t, ingester, cluster)

	for _, interval := range []time.Duration{20 * time.Millisecond, 0} {
		t.Run("interval "+interval.String(), func(t *testing.T) {
			var sweeps atomic.Int32
			adapter := syncadapter.New(ingester, s.registry, syncadapter.Options{
				PassInterval: interval,
				Sweep: func(_ context.Context, swept hub.ClusterID) error {
					if swept != cluster {
						t.Errorf("the sweep is for the cluster %q, want %q", swept, cluster)
					}
					sweeps.Add(1)
					return errors.New("a failed sweep does not stop the passes")
				},
			})
			sent := &reconciliations{}
			adapter.RegisterCallbacks(ctx, domain.Callbacks{Batch: sent.record})
			if err := adapter.Start(ctx); err != nil {
				t.Fatal(err)
			}
			passes := func() (reconciled, swept int) { return len(sent.all()) / len(one), int(sweeps.Load()) }

			if interval == 0 {
				eventually(t, "the pass at connect is done", func() bool { r, s := passes(); return r == 1 && s == 1 })
			} else {
				eventually(t, "the pass was repeated", func() bool { r, s := passes(); return r >= 3 && s >= 3 })
			}
			if err := adapter.Stop(ctx); err != nil {
				t.Fatal(err)
			}
			// A pass that had begun may still finish.
			time.Sleep(50 * time.Millisecond)
			reconciled, swept := passes()
			time.Sleep(100 * time.Millisecond)
			if r, s := passes(); r != reconciled || s != swept || (interval == 0 && (r != 1 || s != 1)) {
				t.Errorf("passes went from %d reconciliations and %d sweeps to %d and %d after the stop", reconciled, swept, r, s)
			}
		})
	}
}

// The cluster's own interval replaces the default, and a change applies while it is connected.
func TestAdapterFollowsTheClustersInterval(t *testing.T) {
	s := newStores(t)
	cluster, _ := s.register(t, "prod")
	ctx := identityContext(t, cluster, "prod")
	adapter := syncadapter.New(newRecordingIngester(), s.registry, syncadapter.Options{RecheckInterval: 20 * time.Millisecond})
	sent := &reconciliations{}
	adapter.RegisterCallbacks(ctx, domain.Callbacks{Batch: sent.record})
	if err := adapter.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = adapter.Stop(ctx) })
	passes := func() int { return len(sent.all()) }
	steady := func(what string) int {
		t.Helper()
		before := passes()
		time.Sleep(150 * time.Millisecond)
		if after := passes(); after != before {
			t.Errorf("%s: passes went from %d to %d", what, before, after)
		}
		return before
	}

	if got := steady("the default of 0"); got != 1 {
		t.Errorf("passes with the default of 0 = %d, want only the one at connect", got)
	}
	interval := 30 * time.Millisecond
	if err := s.registry.SetPassInterval(ctx, cluster, &interval); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the cluster's own interval repeats the pass", func() bool { return passes() >= 4 })
	if err := s.registry.SetPassInterval(ctx, cluster, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	steady("back to the default of 0")
}

// The cluster must connect again: only the reconciliation at connect catches the hub up.
func TestAdapterDoesNotStartWhenItCannotReconcile(t *testing.T) {
	ingester := newRecordingIngester()
	ingester.countsErr = errors.New("store failure")
	adapter, ctx, cluster, s := newAdapter(t, ingester)
	// A batch would panic: there is no callback.
	adapter.RegisterCallbacks(ctx, domain.Callbacks{})
	if err := adapter.Start(ctx); !errors.Is(err, ingester.countsErr) {
		t.Fatalf("Start() = %v, want the store's error", err)
	}
	// The server core stops an adapter that did not start.
	if err := adapter.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if s.cluster(t, cluster).Connected {
		t.Error("the cluster is connected")
	}
}

// The server core stops the adapter from its sending goroutine when a send
// fails, which can be while Start still reconciles.
func TestAdapterStoppedWhileStarting(t *testing.T) {
	adapter, ctx, cluster, s := newAdapter(t, realIngester(t))
	stopped := make(chan error, 1)
	var once sync.Once
	adapter.RegisterCallbacks(ctx, domain.Callbacks{
		Batch: func(context.Context, domain.Kind, domain.BatchType, domain.BatchItems) error {
			once.Do(func() { go func() { stopped <- adapter.Stop(ctx) }() })
			return nil
		},
	})
	if err := adapter.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	// The core stops the adapter again when the connection ends.
	if err := adapter.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if s.cluster(t, cluster).Connected {
		t.Error("the cluster is connected")
	}
}

// syncConfig is the config map of a cluster's synchronizer, as the chart writes it.
const syncConfig = `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"synchronizer","namespace":"kubescape","resourceVersion":"4"},` +
	`"data":{"config.json":"{\"inCluster\":{\"resources\":[` +
	`{\"group\":\"\",\"version\":\"v1\",\"resource\":\"configmaps\",\"strategy\":\"patch\"},` +
	`{\"group\":\"\",\"version\":\"v1\",\"resource\":\"nodes\",\"strategy\":\"patch\"},` +
	`{\"group\":\"apps\",\"version\":\"v1\",\"resource\":\"deployments\",\"strategy\":\"patch\"}]}}"}}`

var (
	syncConfigID = domain.KindName{Kind: &configMaps, Namespace: "kubescape", Name: "synchronizer"}
	nodes        = domain.Kind{Version: "v1", Resource: "nodes"}
	deployments  = domain.Kind{Group: "apps", Version: "v1", Resource: "deployments"}
	placeholder  = []string{"/_hub-placeholder@0"}
)

// A hub that holds nothing asks for the config maps. Among them is the list of
// the kinds the cluster syncs, and the hub asks for those it holds nothing of.
func TestAdapterAsksForTheKindsItLacks(t *testing.T) {
	checksum, err := storageutils.CanonicalHash([]byte(syncConfig))
	if err != nil {
		t.Fatal(err)
	}
	arrivals := map[string]func(ctx context.Context, adapter *syncadapter.Adapter) error{
		"as a put": func(ctx context.Context, adapter *syncadapter.Adapter) error {
			return adapter.PutObject(ctx, syncConfigID, "", []byte(syncConfig))
		},
		"as a patch": func(ctx context.Context, adapter *syncadapter.Adapter) error {
			return adapter.PatchObject(ctx, syncConfigID, checksum, []byte(syncConfig))
		},
	}
	for name, arrive := range arrivals {
		t.Run("the list arrives "+name, func(t *testing.T) {
			ingester := realIngester(t)
			adapter, ctx, cluster, _ := newAdapter(t, ingester)
			sent := &reconciliations{}
			adapter.RegisterCallbacks(ctx, domain.Callbacks{Batch: sent.record})

			if err := adapter.Start(ctx); err != nil {
				t.Fatal(err)
			}
			want := []reconciliation{{kind: configMaps, items: placeholder}}
			if got := sent.all(); !reflect.DeepEqual(got, want) {
				t.Fatalf("batches of a hub that holds nothing = %+v, want %+v", got, want)
			}

			// Another config map tells the hub nothing.
			other := domain.KindName{Kind: &configMaps, Namespace: "default", Name: "other"}
			if err := adapter.PutObject(ctx, other, "", []byte(`{"metadata":{"name":"other","resourceVersion":"2"}}`)); err != nil {
				t.Fatal(err)
			}
			node := hub.ObjectKey{Cluster: cluster, Kind: hub.Kind{Version: "v1", Resource: "nodes"}, Name: "node-1"}
			if err := ingester.Put(ctx, node, []byte(`{"metadata":{"name":"node-1","resourceVersion":"9"}}`)); err != nil {
				t.Fatal(err)
			}
			if err := arrive(ctx, adapter); err != nil {
				t.Fatal(err)
			}
			want = append(want, reconciliation{kind: deployments, items: placeholder})
			if got := sent.all(); !reflect.DeepEqual(got, want) {
				t.Errorf("batches after the list arrived = %+v, want %+v", got, want)
			}

			// The next pass covers every kind of the list.
			sent.sent = nil
			if err := adapter.Start(ctx); err != nil {
				t.Fatal(err)
			}
			want = []reconciliation{
				{kind: configMaps, items: []string{"default/other@2", "kubescape/synchronizer@4"}},
				{kind: nodes, items: []string{"/node-1@9"}},
				{kind: deployments, items: placeholder},
			}
			if got := sent.all(); !reflect.DeepEqual(got, want) {
				t.Errorf("batches of the next pass = %+v, want %+v", got, want)
			}
		})
	}
}

// A config map with the synchronizer's name that the hub cannot read costs only the kinds it would name.
func TestAdapterReconcilesWithoutAReadableList(t *testing.T) {
	for _, object := range []string{
		`{"metadata":{"name":"synchronizer","resourceVersion":"4"},"data":{"other":"x"}}`,
		`{"metadata":{"name":"synchronizer","resourceVersion":"4"},"data":{"config.json":"not JSON"}}`,
	} {
		ingester := realIngester(t)
		adapter, ctx, _, _ := newAdapter(t, ingester)
		sent := &reconciliations{}
		adapter.RegisterCallbacks(ctx, domain.Callbacks{Batch: sent.record})
		if err := adapter.PutObject(ctx, syncConfigID, "", []byte(object)); err != nil {
			t.Fatal(err)
		}
		if got := sent.all(); len(got) != 0 {
			t.Errorf("batches after %s arrived = %+v, want none", object, got)
		}
		if err := adapter.Start(ctx); err != nil {
			t.Fatal(err)
		}
		want := []reconciliation{{kind: configMaps, items: []string{"kubescape/synchronizer@4"}}}
		if got := sent.all(); !reflect.DeepEqual(got, want) {
			t.Errorf("batches with %s = %+v, want %+v", object, got, want)
		}
	}
}

// hubWith serves the real routes over the stores, with one hub adapter per connection.
func hubWith(t *testing.T, s stores, ingester hub.Ingester) string {
	t.Helper()
	return hubWithStoreCheck(t, s, ingester, nil)
}

func hubWithStoreCheck(t *testing.T, s stores, ingester hub.Ingester, storeCheck func(context.Context) error) string {
	t.Helper()
	hubServer := httptest.NewServer(server.NewHandler(server.Options{
		Settings:       s.settings,
		Credentials:    s.credentials,
		Registry:       s.registry,
		Objects:        ingester,
		HubToken:       s.tokens,
		NewSyncAdapter: func() adapters.Adapter { return syncadapter.New(ingester, s.registry, syncadapter.Options{}) },
		StoreCheck:     storeCheck,
	}))
	t.Cleanup(hubServer.Close)
	return hubServer.URL
}

func dial(ctx context.Context, hubURL string, account hub.ClusterID, accessKey, name string) (net.Conn, error) {
	return dialURL(ctx, "ws"+strings.TrimPrefix(hubURL, "http")+"/synchronizer", account, accessKey, name)
}

func dialURL(ctx context.Context, url string, account hub.ClusterID, accessKey, name string) (net.Conn, error) {
	headers := http.Header{
		core.AccountHeader:     {string(account)},
		core.AccessKeyHeader:   {accessKey},
		core.ClusterNameHeader: {name},
		core.VersionHeader:     {server.MinClientVersion},
	}
	conn, _, _, err := ws.Dialer{Header: ws.HandshakeHeaderHTTP(headers)}.Dial(ctx, url)
	return conn, err
}

// send writes a message of the sync protocol to the hub, as a member cluster does.
func send(t *testing.T, conn net.Conn, message any) {
	t.Helper()
	data, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	if err := wsutil.WriteClientBinary(conn, data); err != nil {
		t.Fatal(err)
	}
}

// receive reads the next message the hub sent on the connection.
func receive[T any](t *testing.T, conn net.Conn) T {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(waitTimeout))
	data, err := wsutil.ReadServerBinary(conn)
	if err != nil {
		t.Fatalf("read a message of the hub: %v", err)
	}
	var message T
	if err := json.Unmarshal(data, &message); err != nil {
		t.Fatalf("message %s: %v", data, err)
	}
	return message
}

// Two member clusters send an object with the same name through the real handler.
func TestTwoClustersStayApart(t *testing.T) {
	s := newStores(t)
	ingester := realIngester(t)
	hubURL := hubWith(t, s, ingester)

	event := domain.EventPutObject
	sent := map[hub.ClusterID]string{}
	for _, name := range []string{"prod", "staging"} {
		account, accessKey := s.register(t, name)
		conn, err := dial(t.Context(), hubURL, account, accessKey, name)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		object := `{"metadata":{"name":"demo","namespace":"default"},"data":{"from":"` + name + `"}}`
		send(t, conn, domain.PutObject{Event: &event, Kind: &configMaps, Namespace: "default", Name: "demo", Object: object, MsgId: name})
		sent[account] = object
	}

	for cluster, want := range sent {
		key := hub.ObjectKey{Cluster: cluster, Kind: hub.Kind{Version: "v1", Resource: "configmaps"}, Namespace: "default", Name: "demo"}
		eventually(t, "the object of "+string(cluster)+" reaches the ingester", func() bool {
			got, err := ingester.Get(t.Context(), key)
			return err == nil && string(got) == want
		})
		if !s.cluster(t, cluster).Connected {
			t.Errorf("cluster %s is not connected", cluster)
		}
	}
}

// realIngester stores objects in a fresh SQLite file and in a bucket of the test store.
func realIngester(t *testing.T) *ingest.Ingester {
	t.Helper()
	ingester, _, _ := storeIngester(t)
	return ingester
}

// storeIngester is realIngester with its object store and bucket, so that a test can take them away.
func storeIngester(t *testing.T) (*ingest.Ingester, *s3store.Store, s3storetest.Bucket) {
	t.Helper()
	bucket := s3storetest.NewBucket(t)
	blobs, err := s3store.Open(t.Context(), s3store.Options{
		Endpoint: bucket.Endpoint, Region: bucket.Region, Bucket: bucket.Name,
		AccessKey: bucket.AccessKey, SecretKey: bucket.SecretKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	index, err := sqlstore.NewIndex(sqlstoretest.Migrated(t, sqlstoretest.SQLite), sqlstore.RowTables)
	if err != nil {
		t.Fatal(err)
	}
	ingester, err := ingest.New(blobs, index, storageutils.CanonicalHash, nil)
	if err != nil {
		t.Fatal(err)
	}
	return ingester, blobs, bucket
}

// The hub's side of the protocol over the real handler and ingester: it holds no
// config map, so it sends a placeholder; it asks for an announced object with an
// empty base, stores the whole object it gets as a patch, null field included,
// and lists it for reconciliation at the next connect.
func TestAnAnnouncedObjectIsFetchedAndReconciled(t *testing.T) {
	s := newStores(t)
	ingester := realIngester(t)
	hubURL := hubWith(t, s, ingester)
	account, accessKey := s.register(t, "prod")
	conn, err := dial(t.Context(), hubURL, account, accessKey, "prod")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	first := receive[domain.Batch](t, conn)
	if first.BatchType != string(domain.ReconciliationBatch) || first.Kind == nil || first.Kind.Resource != "configmaps" ||
		first.Items == nil || len(first.Items.NewChecksum) != 1 || first.Items.NewChecksum[0].Name != "_hub-placeholder" {
		t.Fatalf("the hub sent %+v, want a reconciliation batch of config maps with the placeholder", first)
	}

	const object = `{"metadata":{"name":"demo","namespace":"default","resourceVersion":"7","unset":null},"data":{"k":"v"}}`
	// The cluster hashes the patch as applied to the base, which drops the null field.
	checksum, err := storageutils.CanonicalHash([]byte(`{"metadata":{"name":"demo","namespace":"default","resourceVersion":"7"},"data":{"k":"v"}}`))
	if err != nil {
		t.Fatal(err)
	}

	announce := domain.EventNewChecksum
	send(t, conn, domain.NewChecksum{Event: &announce, Kind: &configMaps, Namespace: "default", Name: "demo", Checksum: "announced", MsgId: "1"})
	request := receive[domain.GetObject](t, conn)
	if request.Event == nil || *request.Event != domain.EventGetObject || request.Name != "demo" || request.BaseObject != "{}" {
		t.Fatalf("the hub sent %+v, want a request for demo with an empty base", request)
	}

	patch := domain.EventPatchObject
	send(t, conn, domain.PatchObject{Event: &patch, Kind: &configMaps, Namespace: "default", Name: "demo", Checksum: checksum, Patch: object, MsgId: "1"})
	key := hub.ObjectKey{Cluster: account, Kind: hub.Kind{Version: "v1", Resource: "configmaps"}, Namespace: "default", Name: "demo"}
	eventually(t, "the hub holds the object as it was sent", func() bool {
		got, err := ingester.Get(t.Context(), key)
		return err == nil && string(got) == object
	})

	again, err := dial(t.Context(), hubURL, account, accessKey, "prod")
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	batch := receive[domain.Batch](t, again)
	if batch.Event == nil || *batch.Event != domain.EventBatch || batch.BatchType != string(domain.ReconciliationBatch) ||
		batch.Kind == nil || batch.Kind.Resource != "configmaps" || batch.Items == nil || len(batch.Items.NewChecksum) != 1 {
		t.Fatalf("the hub sent %+v, want a reconciliation batch of one config map", batch)
	}
	if item := batch.Items.NewChecksum[0]; item.Namespace != "default" || item.Name != "demo" || item.ResourceVersion != 7 {
		t.Errorf("the batch lists %+v, want default/demo at resource version 7", item)
	}
}

// The hub keeps a Secret without its values, and neither the cluster's checksum nor a pass asks for it again.
func TestASecretIsKeptWithoutItsValues(t *testing.T) {
	s := newStores(t)
	ingester := realIngester(t)
	hubURL := hubWith(t, s, ingester)
	account, accessKey := s.register(t, "prod")
	conn, err := dial(t.Context(), hubURL, account, accessKey, "prod")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	receive[domain.Batch](t, conn)

	const object = `{"apiVersion":"v1","kind":"Secret","metadata":{"name":"db","namespace":"default","resourceVersion":"7",` +
		`"annotations":{"kubectl.kubernetes.io/last-applied-configuration":"{\"data\":{\"password\":\"aHVudGVyMg==\"}}"}},` +
		`"data":{"password":"aHVudGVyMg=="},"stringData":{"token":"plain-token"}}`
	const kept = `{"apiVersion":"v1","kind":"Secret","metadata":{"annotations":{},"name":"db","namespace":"default","resourceVersion":"7"}}`
	checksum, err := storageutils.CanonicalHash([]byte(object))
	if err != nil {
		t.Fatal(err)
	}
	secrets := domain.Kind{Version: "v1", Resource: "secrets"}
	put := domain.EventPutObject
	send(t, conn, domain.PutObject{Event: &put, Kind: &secrets, Namespace: "default", Name: "db", Checksum: checksum, Object: object, MsgId: "1"})
	key := hub.ObjectKey{Cluster: account, Kind: hub.Kind{Version: "v1", Resource: "secrets"}, Namespace: "default", Name: "db"}
	eventually(t, "the hub holds the secret without its values", func() bool {
		got, err := ingester.Get(t.Context(), key)
		return err == nil && string(got) == kept
	})

	// The hub answers in order: the first request it sends is for the probe, not for the secret.
	announce := domain.EventNewChecksum
	send(t, conn, domain.NewChecksum{Event: &announce, Kind: &secrets, Namespace: "default", Name: "db", Checksum: checksum, MsgId: "2"})
	send(t, conn, domain.NewChecksum{Event: &announce, Kind: &configMaps, Namespace: "default", Name: "probe", Checksum: "x", MsgId: "3"})
	if request := receive[domain.GetObject](t, conn); request.Name != "probe" {
		t.Fatalf("the hub asked for %q, want only the probe: the cluster's checksum of the secret must match", request.Name)
	}

	again, err := dial(t.Context(), hubURL, account, accessKey, "prod")
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	for range 2 {
		batch := receive[domain.Batch](t, again)
		if batch.Kind == nil || batch.Kind.Resource != "secrets" {
			continue
		}
		if batch.Items == nil || len(batch.Items.NewChecksum) != 1 || batch.Items.NewChecksum[0].Name != "db" || batch.Items.NewChecksum[0].ResourceVersion != 7 {
			t.Fatalf("the hub sent %+v, want default/db at the cluster's resource version 7", batch)
		}
		return
	}
	t.Fatal("the pass at connect sent no batch of secrets")
}

func TestANewerConnectionReplacesTheOlder(t *testing.T) {
	s := newStores(t)
	hubURL := hubWith(t, s, newRecordingIngester())
	account, accessKey := s.register(t, "prod")
	connected := func() bool { return s.cluster(t, account).Connected }

	first, err := dial(t.Context(), hubURL, account, accessKey, "prod")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	eventually(t, "the cluster is connected", connected)

	second, err := dial(t.Context(), hubURL, account, accessKey, "prod")
	if err != nil {
		t.Fatal(err)
	}
	// The hub sent its first batch before it closed the connection.
	_ = first.SetReadDeadline(time.Now().Add(waitTimeout))
	if _, err := io.Copy(io.Discard, first); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("the hub did not close the replaced connection within %s", waitTimeout)
	}
	if !connected() {
		t.Error("the cluster is not connected after a newer connection replaced the older")
	}

	second.Close()
	eventually(t, "the cluster is disconnected", func() bool { return !connected() })
}

// A message the hub refuses costs only that message: the stream goes on.
func TestARefusedMessageKeepsTheStream(t *testing.T) {
	s := newStores(t)
	ingester, blobs, _ := storeIngester(t)
	hubURL := hubWithStoreCheck(t, s, ingester, blobs.Check)
	account, accessKey := s.register(t, "prod")
	conn, err := dial(t.Context(), hubURL, account, accessKey, "prod")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	receive[domain.Batch](t, conn)

	put, patch := domain.EventPutObject, domain.EventPatchObject
	send(t, conn, domain.PutObject{Event: &put, Kind: &configMaps, Namespace: "default", Name: "broken", Object: `not JSON`, MsgId: "1"})
	send(t, conn, domain.PutObject{Event: &put, Kind: &configMaps, Namespace: "default", Name: "a/b", Object: `{"metadata":{"name":"a/b"}}`, MsgId: "2"})
	send(t, conn, domain.PatchObject{Event: &patch, Kind: &configMaps, Namespace: "default", Name: "demo", Checksum: "wrong", Patch: `{"data":{"k":"v"}}`, MsgId: "3"})
	if request := receive[domain.GetObject](t, conn); request.Name != "demo" {
		t.Fatalf("the hub sent %+v, want a request for demo", request)
	}
	const object = `{"metadata":{"name":"demo","namespace":"default"},"data":{"k":"v"}}`
	send(t, conn, domain.PutObject{Event: &put, Kind: &configMaps, Namespace: "default", Name: "demo", Object: object, MsgId: "4"})
	key := hub.ObjectKey{Cluster: account, Kind: hub.Kind{Version: "v1", Resource: "configmaps"}, Namespace: "default", Name: "demo"}
	eventually(t, "the hub holds the object sent after the refused ones", func() bool {
		got, err := ingester.Get(t.Context(), key)
		return err == nil && string(got) == object
	})
	if !s.cluster(t, account).Connected {
		t.Error("the cluster is not connected")
	}
}

// A write the store fails closes the connection, and the hub refuses new ones until the store is back.
// Nothing of the failed message is stored, so the reconciliation of the next connect asks for it again.
func TestAFailingStorePausesTheStream(t *testing.T) {
	s := newStores(t)
	ingester, blobs, bucket := storeIngester(t)
	hubURL := hubWithStoreCheck(t, s, ingester, blobs.Check)
	account, accessKey := s.register(t, "prod")
	conn, err := dial(t.Context(), hubURL, account, accessKey, "prod")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	receive[domain.Batch](t, conn)

	end := bucket.Outage(t)
	put := domain.EventPutObject
	const object = `{"metadata":{"name":"demo","namespace":"default","resourceVersion":"3"}}`
	send(t, conn, domain.PutObject{Event: &put, Kind: &configMaps, Namespace: "default", Name: "demo", Object: object, MsgId: "1"})
	_ = conn.SetReadDeadline(time.Now().Add(waitTimeout))
	if _, err := io.Copy(io.Discard, conn); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("the hub did not close the connection within %s", waitTimeout)
	}
	eventually(t, "the cluster is disconnected", func() bool { return !s.cluster(t, account).Connected })

	var status ws.StatusError
	if _, err := dial(t.Context(), hubURL, account, accessKey, "prod"); !errors.As(err, &status) || status != http.StatusServiceUnavailable {
		t.Fatalf("connect while the store fails = %v, want status 503", err)
	}

	end()
	again, err := dial(t.Context(), hubURL, account, accessKey, "prod")
	if err != nil {
		t.Fatalf("connect after the store is back: %v", err)
	}
	defer again.Close()
	batch := receive[domain.Batch](t, again)
	if batch.Items == nil || len(batch.Items.NewChecksum) != 1 || batch.Items.NewChecksum[0].Name != "_hub-placeholder" {
		t.Fatalf("the hub sent %+v, want a reconciliation that lists nothing", batch)
	}
	send(t, again, domain.PutObject{Event: &put, Kind: &configMaps, Namespace: "default", Name: "demo", Object: object, MsgId: "2"})
	key := hub.ObjectKey{Cluster: account, Kind: hub.Kind{Version: "v1", Resource: "configmaps"}, Namespace: "default", Name: "demo"}
	eventually(t, "the hub holds the object again", func() bool {
		got, err := ingester.Get(t.Context(), key)
		return err == nil && string(got) == object
	})
}

// The path of a new member cluster, through the API only: add it, connect with
// the credentials from the answer, and see it as Connected in the list.
func TestAnAddedClusterConnects(t *testing.T) {
	hubURL := hubWith(t, newStores(t), newRecordingIngester())

	response := apiCall(t, http.MethodPost, hubURL+"/api/v1/clusters", `{"name": "prod"}`)
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("add cluster: status %d", response.StatusCode)
	}
	var added struct {
		Credentials struct{ Account, AccessKey string }
	}
	if err := json.NewDecoder(response.Body).Decode(&added); err != nil {
		t.Fatal(err)
	}

	status := func() string {
		response := apiCall(t, http.MethodGet, hubURL+"/api/v1/clusters", "")
		defer response.Body.Close()
		var list struct {
			Items []struct{ Name, Status string }
		}
		if err := json.NewDecoder(response.Body).Decode(&list); err != nil {
			t.Fatal(err)
		}
		if len(list.Items) != 1 || list.Items[0].Name != "prod" {
			t.Fatalf("clusters = %+v, want only prod", list.Items)
		}
		return list.Items[0].Status
	}
	if got := status(); got != "Disconnected" {
		t.Errorf("status before connecting = %q, want Disconnected", got)
	}

	conn, err := dial(t.Context(), hubURL, hub.ClusterID(added.Credentials.Account), added.Credentials.AccessKey, "prod")
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the cluster shows as Connected", func() bool { return status() == "Connected" })
	conn.Close()
	eventually(t, "the cluster shows as Disconnected", func() bool { return status() == "Disconnected" })
}

// A gateway publishes the hub under a path prefix, strips the prefix, and routes
// service discovery at the root of the host. A member cluster finds the
// synchronizer with the discovery client it really uses, and connects.
func TestHubBehindAPathPrefix(t *testing.T) {
	s := newStores(t)
	newAdapter := func() adapters.Adapter {
		return syncadapter.New(newRecordingIngester(), s.registry, syncadapter.Options{})
	}
	hubHandler := server.NewHandler(server.Options{
		Settings:       s.settings,
		Credentials:    s.credentials,
		Registry:       s.registry,
		Objects:        newRecordingIngester(),
		HubToken:       s.tokens,
		NewSyncAdapter: newAdapter,
	})
	gatewayRoutes := http.NewServeMux()
	gatewayRoutes.Handle("/ks-multi-hub/", http.StripPrefix("/ks-multi-hub", hubHandler))
	gatewayRoutes.Handle("/api/v3/servicediscovery", hubHandler)
	gateway := httptest.NewServer(gatewayRoutes)
	t.Cleanup(gateway.Close)
	if err := s.settings.SetExternalAddress(t.Context(), gateway.URL+"/ks-multi-hub"); err != nil {
		t.Fatal(err)
	}

	discovery, err := v3.NewServiceDiscoveryClientV3(gateway.URL)
	if err != nil {
		t.Fatal(err)
	}
	services, err := servicediscovery.GetServices(discovery)
	if err != nil {
		t.Fatal(err)
	}
	synchronizerURL := services.GetSynchronizerUrl()
	if want := "ws" + strings.TrimPrefix(gateway.URL, "http") + "/ks-multi-hub/synchronizer"; synchronizerURL != want {
		t.Fatalf("synchronizer URL = %q, want %q", synchronizerURL, want)
	}

	account, accessKey := s.register(t, "prod")
	conn, err := dialURL(t.Context(), synchronizerURL, account, accessKey, "prod")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	eventually(t, "the cluster is connected", func() bool { return s.cluster(t, account).Connected })

	for _, path := range []string{"/ks-multi-hub/api/v1/clusters", "/ks-multi-hub/", "/ks-multi-hub/workload.html", "/ks-multi-hub/js/lib/hub.js"} {
		response := apiCall(t, http.MethodGet, gateway.URL+path, "")
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Errorf("%s: status %d", path, response.StatusCode)
		}
	}
}
