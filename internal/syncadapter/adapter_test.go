package syncadapter_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/kubescape/backend/pkg/servicediscovery"
	v3 "github.com/kubescape/backend/pkg/servicediscovery/v3"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/ingest"
	"github.com/kubescape/multi-cluster-hub/internal/s3store"
	"github.com/kubescape/multi-cluster-hub/internal/s3store/s3storetest"
	"github.com/kubescape/multi-cluster-hub/internal/server"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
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
type stores struct {
	registry    *sqlstore.Registry
	credentials *sqlstore.CredentialStore
	settings    *sqlstore.Settings
}

func newStores(t *testing.T) stores {
	t.Helper()
	db, err := sqlstore.OpenSQLite(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := sqlstore.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	registry, err := sqlstore.NewRegistry(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	return stores{
		registry:    registry,
		credentials: sqlstore.NewCredentialStore(db),
		settings:    sqlstore.NewSettings(db, "https://hub.example.com"),
	}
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
func newAdapter(t *testing.T, ingester hub.Ingester) (*syncadapter.Adapter, context.Context, hub.ClusterID, stores) {
	t.Helper()
	s := newStores(t)
	id, _ := s.register(t, "prod")
	ctx := identityContext(t, id, "prod")
	adapter := syncadapter.New(ingester, s.registry)
	adapter.RegisterCallbacks(ctx, domain.Callbacks{})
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

func TestAdapterOfAnUnregisteredClusterDoesNotStart(t *testing.T) {
	s := newStores(t)
	ctx := identityContext(t, "unregistered", "prod")
	adapter := syncadapter.New(newRecordingIngester(), s.registry)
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

func TestAdapterStartsWhenItCannotReconcile(t *testing.T) {
	ingester := newRecordingIngester()
	ingester.countsErr = errors.New("store failure")
	// A batch would panic: there is no callback.
	adapter, ctx, cluster, s := newAdapter(t, ingester)
	if err := adapter.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if !s.cluster(t, cluster).Connected {
		t.Error("the cluster is not connected")
	}
}

// hubWith serves the real routes over the stores, with one hub adapter per connection.
func hubWith(t *testing.T, s stores, ingester hub.Ingester) string {
	t.Helper()
	hubServer := httptest.NewServer(server.NewHandler(server.Options{
		Settings:       s.settings,
		Credentials:    s.credentials,
		Registry:       s.registry,
		NewSyncAdapter: func() adapters.Adapter { return syncadapter.New(ingester, s.registry) },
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
	}
	conn, _, _, err := ws.Dialer{Header: ws.HandshakeHeaderHTTP(headers)}.Dial(ctx, url)
	return conn, err
}

// Two member clusters connect through the real handler, each with the
// synchronizer's own client core, and send an object with the same name.
func TestTwoClustersStayApart(t *testing.T) {
	s := newStores(t)
	ingester := newRecordingIngester()
	hubURL := hubWith(t, s, ingester)

	id := domain.KindName{Kind: &configMaps, Namespace: "default", Name: "demo"}
	sent := map[hub.ClusterID][]byte{}
	for _, name := range []string{"prod", "staging"} {
		account, accessKey := s.register(t, name)
		ctx := identityContext(t, account, name)
		newConn := func() (net.Conn, error) { return dial(ctx, hubURL, account, accessKey, name) }
		conn, err := newConn()
		if err != nil {
			t.Fatal(err)
		}
		clientAdapter := adapters.NewMockAdapter(true)
		client, err := core.NewSynchronizerClient(ctx, []adapters.Adapter{clientAdapter}, conn, newConn)
		if err != nil {
			t.Fatal(err)
		}
		go func() { _ = client.Start(ctx) }()
		t.Cleanup(func() { _ = client.Stop(ctx) })

		object := []byte(`{"metadata":{"name":"demo","namespace":"default"},"data":{"from":"` + name + `"}}`)
		if err := clientAdapter.TestCallPutOrPatch(ctx, id, nil, object); err != nil {
			t.Fatal(err)
		}
		sent[account] = object
	}

	for cluster, want := range sent {
		key := hub.ObjectKey{Cluster: cluster, Kind: hub.Kind{Version: "v1", Resource: "configmaps"}, Namespace: "default", Name: "demo"}
		eventually(t, "the object of "+string(cluster)+" reaches the ingester", func() bool {
			got, ok := ingester.object(key)
			return ok && bytes.Equal(got, want)
		})
		if !s.cluster(t, cluster).Connected {
			t.Errorf("cluster %s is not connected", cluster)
		}
	}
}

// realIngester stores objects in a fresh SQLite file and in a bucket of the test store.
func realIngester(t *testing.T) *ingest.Ingester {
	t.Helper()
	bucket := s3storetest.NewBucket(t)
	blobs, err := s3store.Open(t.Context(), s3store.Options{
		Endpoint: bucket.Endpoint, Region: bucket.Region, Bucket: bucket.Name,
		AccessKey: bucket.AccessKey, SecretKey: bucket.SecretKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sqlstore.OpenSQLite(filepath.Join(t.TempDir(), "objects.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := sqlstore.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	index, err := sqlstore.NewIndex(db, sqlstore.RowTables)
	if err != nil {
		t.Fatal(err)
	}
	ingester, err := ingest.New(blobs, index, storageutils.CanonicalHash, nil)
	if err != nil {
		t.Fatal(err)
	}
	return ingester
}

func sameJSON(a, b []byte) bool {
	var parsedA, parsedB any
	return json.Unmarshal(a, &parsedA) == nil && json.Unmarshal(b, &parsedB) == nil && reflect.DeepEqual(parsedA, parsedB)
}

// The hub's copy of an object follows the cluster's, over the real handler and
// ingester and the synchronizer's own client core: when the object is announced,
// when it changes, and when the hub lost it or holds another version. The copy
// keeps the null field of the object, which applying a patch would drop.
func TestTheHubFollowsTheObjectsOfACluster(t *testing.T) {
	s := newStores(t)
	ingester := realIngester(t)
	hubURL := hubWith(t, s, ingester)
	account, accessKey := s.register(t, "prod")
	ctx := identityContext(t, account, "prod")
	newConn := func() (net.Conn, error) { return dial(ctx, hubURL, account, accessKey, "prod") }
	conn, err := newConn()
	if err != nil {
		t.Fatal(err)
	}
	clientAdapter := adapters.NewMockAdapter(true)
	client, err := core.NewSynchronizerClient(ctx, []adapters.Adapter{clientAdapter}, conn, newConn)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = client.Start(ctx) }()
	t.Cleanup(func() { _ = client.Stop(ctx) })

	id := domain.KindName{Kind: &configMaps, Namespace: "default", Name: "demo"}
	key := hub.ObjectKey{Cluster: account, Kind: hub.Kind{Version: "v1", Resource: "configmaps"}, Namespace: "default", Name: "demo"}
	object := func(data string) []byte {
		return []byte(`{"metadata":{"name":"demo","namespace":"default","unset":null},"data":` + data + `}`)
	}
	changeTo := func(data string) {
		t.Helper()
		want := object(data)
		if err := clientAdapter.TestCallPutOrPatch(ctx, id, nil, want); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the hub holds "+data, func() bool {
			got, err := ingester.Get(ctx, key)
			return err == nil && sameJSON(got, want)
		})
	}

	announced := object(`{"a":"1","b":"1"}`)
	if err := clientAdapter.TestCallVerifyObject(ctx, id, announced); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the hub holds the announced object", func() bool {
		got, err := ingester.Get(ctx, key)
		return err == nil && sameJSON(got, announced)
	})

	changeTo(`{"a":"2","b":"1"}`)

	// The hub lost the object: the patch has nothing to apply to.
	if err := ingester.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	changeTo(`{"a":"3","b":"1"}`)

	// The hub holds another version than the one the cluster patches against.
	if err := ingester.Put(ctx, key, object(`{"a":"0","stale":"x"}`)); err != nil {
		t.Fatal(err)
	}
	changeTo(`{"a":"4"}`)
}

// batchClient is the mock client adapter, except that it records the batches it gets.
type batchClient struct {
	*adapters.MockAdapter
	reconciliations
}

func (c *batchClient) Batch(ctx context.Context, kind domain.Kind, batchType domain.BatchType, items domain.BatchItems) error {
	return c.record(ctx, kind, batchType, items)
}

// A connecting cluster gets, over the real handler and the synchronizer's own
// client core, the objects the hub holds of it.
func TestAConnectingClusterGetsWhatTheHubHolds(t *testing.T) {
	s := newStores(t)
	ingester := realIngester(t)
	hubURL := hubWith(t, s, ingester)
	account, accessKey := s.register(t, "prod")
	want := holdObjects(t, ingester, account)

	ctx := identityContext(t, account, "prod")
	newConn := func() (net.Conn, error) { return dial(ctx, hubURL, account, accessKey, "prod") }
	conn, err := newConn()
	if err != nil {
		t.Fatal(err)
	}
	clientAdapter := &batchClient{MockAdapter: adapters.NewMockAdapter(true)}
	client, err := core.NewSynchronizerClient(ctx, []adapters.Adapter{clientAdapter}, conn, newConn)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = client.Start(ctx) }()
	t.Cleanup(func() { _ = client.Stop(ctx) })

	eventually(t, "the client has the batches", func() bool { return len(clientAdapter.all()) == len(want) })
	if got := clientAdapter.all(); !reflect.DeepEqual(got, want) {
		t.Errorf("reconciliation batches = %+v, want %+v", got, want)
	}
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
	_ = first.SetReadDeadline(time.Now().Add(waitTimeout))
	if _, err := first.Read(make([]byte, 1)); err == nil || strings.Contains(err.Error(), "timeout") {
		t.Errorf("read on the replaced connection: %v, want it closed by the hub", err)
	}
	if !connected() {
		t.Error("the cluster is not connected after a newer connection replaced the older")
	}

	second.Close()
	eventually(t, "the cluster is disconnected", func() bool { return !connected() })
}

// The path of a new member cluster, through the API only: add it, connect with
// the credentials from the answer, and see it as Connected in the list.
func TestAnAddedClusterConnects(t *testing.T) {
	hubURL := hubWith(t, newStores(t), newRecordingIngester())

	response, err := http.Post(hubURL+"/api/v1/clusters", "application/json", strings.NewReader(`{"name": "prod"}`))
	if err != nil {
		t.Fatal(err)
	}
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
		response, err := http.Get(hubURL + "/api/v1/clusters")
		if err != nil {
			t.Fatal(err)
		}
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
	hubHandler := server.NewHandler(server.Options{
		Settings:       s.settings,
		Credentials:    s.credentials,
		Registry:       s.registry,
		NewSyncAdapter: func() adapters.Adapter { return syncadapter.New(newRecordingIngester(), s.registry) },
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

	for _, path := range []string{"/ks-multi-hub/api/v1/clusters", "/ks-multi-hub/", "/ks-multi-hub/js/app.js"} {
		response, err := http.Get(gateway.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Errorf("%s: status %d", path, response.StatusCode)
		}
	}
}
