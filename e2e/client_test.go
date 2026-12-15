//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/kubescape/multi-cluster-hub/internal/extract"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/ingest"
	"github.com/kubescape/multi-cluster-hub/internal/s3store"
	"github.com/kubescape/multi-cluster-hub/internal/s3store/s3storetest"
	"github.com/kubescape/multi-cluster-hub/internal/server"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/syncadapter"
	"github.com/kubescape/multi-cluster-hub/internal/views"
	storageutils "github.com/kubescape/storage/pkg/utils"
	"github.com/kubescape/synchronizer/adapters"
	incluster "github.com/kubescape/synchronizer/adapters/incluster/v1"
	"github.com/kubescape/synchronizer/config"
	"github.com/kubescape/synchronizer/core"
	"github.com/kubescape/synchronizer/domain"
	syncutils "github.com/kubescape/synchronizer/utils"
)

// The tests of this file run the synchronizer's client code in this process,
// on the cluster of the current kube context, against a hub in this process.
// They install nothing in the cluster but a namespace with config maps.

// localHub is the hub's real handler, adapter, ingester and stores.
type localHub struct {
	url         string
	ingester    *ingest.Ingester
	blobs       *s3store.Store
	registry    *sqlstore.Registry
	credentials *sqlstore.CredentialStore
}

// startLocalHub runs a hub that passes over a connected cluster at connect only.
func startLocalHub(t *testing.T) *localHub {
	t.Helper()
	return startLocalHubWithPasses(t, 0, 0)
}

// startLocalHubWithPasses runs a hub that repeats its pass at every interval and
// sweeps the blobs that are older than grace.
func startLocalHubWithPasses(t *testing.T, interval, grace time.Duration) *localHub {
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
	index, err := sqlstore.NewIndex(db, sqlstore.RowTables)
	if err != nil {
		t.Fatal(err)
	}
	bucket := s3storetest.NewBucket(t)
	blobs, err := s3store.Open(t.Context(), s3store.Options{
		Endpoint: bucket.Endpoint, Region: bucket.Region, Bucket: bucket.Name,
		AccessKey: bucket.AccessKey, SecretKey: bucket.SecretKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	ingester, err := ingest.New(blobs, index, storageutils.CanonicalHash, extract.All())
	if err != nil {
		t.Fatal(err)
	}
	compliance, err := views.NewCompliance(index, registry)
	if err != nil {
		t.Fatal(err)
	}
	vulnerabilities := views.NewVulnerabilities(index, registry)
	workloads := views.NewWorkloads(vulnerabilities, compliance)
	local := &localHub{ingester: ingester, blobs: blobs, registry: registry, credentials: sqlstore.NewCredentialStore(db)}
	tokens := sqlstore.NewHubToken(db)
	if err := tokens.SetFirst(t.Context(), hubToken); err != nil {
		t.Fatal(err)
	}
	options := syncadapter.Options{PassInterval: interval}
	if interval > 0 {
		options.Sweep = func(ctx context.Context, cluster hub.ClusterID) error {
			_, err := ingester.Sweep(ctx, cluster, grace)
			return err
		}
	}
	hubServer := httptest.NewServer(server.NewHandler(server.Options{
		Settings:        sqlstore.NewSettings(db, ""),
		Credentials:     local.credentials,
		Registry:        registry,
		Objects:         ingester,
		Ingester:        ingester,
		Compliance:      compliance,
		Vulnerabilities: vulnerabilities,
		Workloads:       workloads,
		HubToken:        tokens,
		NewSyncAdapter:  func() adapters.Adapter { return syncadapter.New(ingester, registry, options) },
	}))
	t.Cleanup(hubServer.Close)
	local.url = hubServer.URL
	return local
}

// get returns the body of a successful GET on the hub's API.
func (h *localHub) get(t *testing.T, path string) []byte {
	t.Helper()
	response, err := hubCall(http.MethodGet, h.url+path, "")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d %s (%v)", path, response.StatusCode, body, err)
	}
	return body
}

// memberCluster is a cluster registered at the hub, the namespace it syncs, and
// the kinds it syncs there: config maps, unless a test adds more.
type memberCluster struct {
	local     *localHub
	id        hub.ClusterID
	accessKey string
	name      string
	namespace string
	resources []config.Resource
}

func (h *localHub) addCluster(t *testing.T, name, namespace string) memberCluster {
	t.Helper()
	cluster, err := h.registry.Add(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	accessKey, err := h.credentials.Issue(t.Context(), cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	return memberCluster{
		local: h, id: cluster.ID, accessKey: accessKey, name: name, namespace: namespace,
		resources: []config.Resource{{Version: "v1", Resource: "configmaps", Strategy: domain.PatchStrategy}},
	}
}

func (m memberCluster) key(name string) hub.ObjectKey {
	return hub.ObjectKey{Cluster: m.id, Kind: hub.Kind{Version: "v1", Resource: "configmaps"}, Namespace: m.namespace, Name: name}
}

// holds waits until the hub's copy of the config map has this data, or is gone when data is nil.
func (m memberCluster) holds(t *testing.T, name string, data map[string]string) {
	t.Helper()
	deadline := time.Now().Add(messageTimeout)
	for {
		var stored struct{ Data map[string]string }
		raw, err := m.local.ingester.Get(t.Context(), m.key(name))
		if err == nil {
			err = json.Unmarshal(raw, &stored)
		}
		if (data == nil && errors.Is(err, hub.ErrNotFound)) || (data != nil && err == nil && maps.Equal(stored.Data, data)) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the hub's copy of %s is %s (%v), want the data %v", name, raw, err, data)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// holdsObject waits until the hub holds the object.
func (m memberCluster) holdsObject(t *testing.T, key hub.ObjectKey) {
	t.Helper()
	deadline := time.Now().Add(messageTimeout)
	for {
		_, err := m.local.ingester.Stat(t.Context(), key)
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the hub does not hold %+v: %v", key, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// put stores a config map in the hub behind the client's back.
func (m memberCluster) put(t *testing.T, name, resourceVersion string, data map[string]string) {
	t.Helper()
	object, err := json.Marshal(map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap", "data": data,
		"metadata": map[string]string{"name": name, "namespace": m.namespace, "resourceVersion": resourceVersion},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.local.ingester.Put(t.Context(), m.key(name), object); err != nil {
		t.Fatal(err)
	}
}

// clientVersion is the version of the synchronizer library, whose client code these tests run.
func clientVersion(t *testing.T) string {
	t.Helper()
	info, _ := debug.ReadBuildInfo()
	if info != nil {
		for _, dependency := range info.Deps {
			if dependency.Path == "github.com/kubescape/synchronizer" {
				return dependency.Version
			}
		}
	}
	t.Fatal("the test binary does not tell the version of the synchronizer library")
	return ""
}

// clusterClient is the synchronizer's client: its in-cluster adapter and its
// core, as its own main function sets them up.
type clusterClient struct {
	mu   sync.Mutex
	conn net.Conn
}

// startClient runs the client for a member cluster until the test ends.
func (m memberCluster) startClient(t *testing.T) *clusterClient {
	t.Helper()
	dynamicClient, storageClient, err := syncutils.NewClient()
	if err != nil {
		t.Fatalf("these tests need the cluster of the current kube context: %v", err)
	}
	cfg := config.InCluster{
		ServerUrl:         "ws" + strings.TrimPrefix(m.local.url, "http") + "/synchronizer",
		Namespace:         m.namespace,
		ClusterName:       m.name,
		Account:           string(m.id),
		AccessKey:         m.accessKey,
		IncludeNamespaces: []string{m.namespace},
		Resources:         m.resources,
	}
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), domain.ContextKeyClientIdentifier,
		domain.ClientIdentifier{Account: cfg.Account, Cluster: cfg.ClusterName}))
	headers := http.Header{
		core.AccountHeader:     {cfg.Account},
		core.AccessKeyHeader:   {cfg.AccessKey},
		core.ClusterNameHeader: {cfg.ClusterName},
		core.VersionHeader:     {clientVersion(t)},
	}
	client := &clusterClient{}
	dial := func() (net.Conn, error) {
		conn, _, _, err := ws.Dialer{Header: ws.HandshakeHeaderHTTP(headers)}.Dial(ctx, cfg.ServerUrl)
		if err == nil {
			client.mu.Lock()
			client.conn = conn
			client.mu.Unlock()
		}
		return conn, err
	}
	conn, err := dial()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	adapter := incluster.NewInClusterAdapter(cfg, dynamicClient, storageClient)
	synchronizer, err := core.NewSynchronizerClient(ctx, []adapters.Adapter{adapter}, conn, dial)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	go func() { _ = synchronizer.Start(ctx) }()
	t.Cleanup(func() {
		_ = synchronizer.Stop(ctx)
		cancel()
	})
	return client
}

// reconnect drops the connection. The client dials again and, unlike a client
// that starts, does not announce its objects.
func (c *clusterClient) reconnect() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.conn.Close()
}

// newNamespace creates a namespace for the config maps of a test.
func newNamespace(t *testing.T, name string) string {
	t.Helper()
	mustKubectl(t, "create", "namespace", name)
	t.Cleanup(func() {
		if out, err := exec.Command("kubectl", "delete", "namespace", name, "--timeout", "2m").CombinedOutput(); err != nil {
			t.Errorf("cannot delete the namespace: %v\n%s", err, out)
		}
	})
	return name
}

func createConfigMap(t *testing.T, namespace, name string) {
	t.Helper()
	mustKubectl(t, "create", "configmap", name, "--namespace", namespace, "--from-literal=key=1")
}

func setConfigMapKey(t *testing.T, namespace, name, value string) {
	t.Helper()
	mustKubectl(t, "patch", "configmap", name, "--namespace", namespace, "--type", "merge", "--patch", `{"data":{"key":"`+value+`"}}`)
}

// The hub's copy follows the objects of a cluster, also when the hub lost an
// object or holds another version of it.
func TestHubFollowsTheClient(t *testing.T) {
	namespace := newNamespace(t, "hub-e2e-follow")
	createConfigMap(t, namespace, "existing")
	cluster := startLocalHub(t).addCluster(t, "e2e", namespace)
	cluster.startClient(t)

	cluster.holds(t, "existing", map[string]string{"key": "1"})
	createConfigMap(t, namespace, "added")
	cluster.holds(t, "added", map[string]string{"key": "1"})
	setConfigMapKey(t, namespace, "added", "2")
	cluster.holds(t, "added", map[string]string{"key": "2"})

	// The API shows the hub's copy.
	yaml := string(cluster.local.get(t, "/api/v1/raw/e2e/core/v1/configmaps/added?format=yaml&namespace="+namespace))
	if !strings.Contains(yaml, "data:\n  key: \"2\"\n") || !strings.Contains(yaml, "\n  name: added\n") {
		t.Errorf("the API returns this YAML for the config map:\n%s", yaml)
	}
	var objects struct{ Items []struct{ Name string } }
	if err := json.Unmarshal(cluster.local.get(t, "/api/v1/raw/e2e/core/v1/configmaps"), &objects); err != nil {
		t.Fatal(err)
	}
	var clusters struct {
		Items []struct {
			ObjectCount int
			DataAsOf    *time.Time
			SyncedKinds []struct {
				Resource string
				Objects  int
			}
		}
	}
	if err := json.Unmarshal(cluster.local.get(t, "/api/v1/clusters"), &clusters); err != nil {
		t.Fatal(err)
	}
	shown := clusters.Items[0]
	if len(objects.Items) < 2 || shown.ObjectCount != len(objects.Items) || shown.DataAsOf == nil ||
		len(shown.SyncedKinds) != 1 || shown.SyncedKinds[0].Resource != "configmaps" || shown.SyncedKinds[0].Objects != len(objects.Items) {
		t.Errorf("the API lists the config maps %+v and shows the cluster as %+v", objects.Items, shown)
	}

	// The hub lost the object: the client's patch has nothing to apply to.
	if err := cluster.local.ingester.Delete(t.Context(), cluster.key("added")); err != nil {
		t.Fatal(err)
	}
	setConfigMapKey(t, namespace, "added", "3")
	cluster.holds(t, "added", map[string]string{"key": "3"})

	// The hub holds another version than the one the client patches against.
	cluster.put(t, "added", "1", map[string]string{"key": "0", "stale": "x"})
	setConfigMapKey(t, namespace, "added", "4")
	cluster.holds(t, "added", map[string]string{"key": "4"})

	mustKubectl(t, "delete", "configmap", "added", "--namespace", namespace)
	cluster.holds(t, "added", nil)
}

// Reconciliation alone catches the hub up. Nothing changes in the cluster, so
// the client has nothing to send on its own.
func TestReconciliationCatchesTheHubUp(t *testing.T) {
	namespace := newNamespace(t, "hub-e2e-reconcile")
	for _, name := range []string{"kept", "outdated", "lost"} {
		createConfigMap(t, namespace, name)
	}
	cluster := startLocalHub(t).addCluster(t, "e2e", namespace)
	client := cluster.startClient(t)
	for _, name := range []string{"kept", "outdated", "lost"} {
		cluster.holds(t, name, map[string]string{"key": "1"})
	}

	// The hub loses an object, holds an old version of another, and holds one
	// that the cluster does not have.
	if err := cluster.local.ingester.Delete(t.Context(), cluster.key("lost")); err != nil {
		t.Fatal(err)
	}
	cluster.put(t, "outdated", "1", map[string]string{"key": "0"})
	cluster.put(t, "ghost", "1", map[string]string{"key": "1"})

	client.reconnect()
	cluster.holds(t, "lost", map[string]string{"key": "1"})
	cluster.holds(t, "outdated", map[string]string{"key": "1"})
	cluster.holds(t, "ghost", nil)
	cluster.holds(t, "kept", map[string]string{"key": "1"})
}

// While a cluster stays connected, the hub repeats its pass on a timer: it
// reconciles again, and it removes a blob that no index entry names.
func TestPassesRepeatWhileConnected(t *testing.T) {
	namespace := newNamespace(t, "hub-e2e-passes")
	createConfigMap(t, namespace, "lost")
	// The hub can only reconcile a kind of which it holds an object.
	createConfigMap(t, namespace, "kept")
	local := startLocalHubWithPasses(t, 3*time.Second, 2*time.Second)
	cluster := local.addCluster(t, "e2e", namespace)
	cluster.startClient(t)
	cluster.holds(t, "lost", map[string]string{"key": "1"})
	cluster.holds(t, "kept", map[string]string{"key": "1"})

	// The hub loses an object and holds a blob that nothing names.
	if err := local.ingester.Delete(t.Context(), cluster.key("lost")); err != nil {
		t.Fatal(err)
	}
	unnamed, err := local.blobs.Put(t.Context(), cluster.key("lost"), []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}

	cluster.holds(t, "lost", map[string]string{"key": "1"})
	deadline := time.Now().Add(messageTimeout)
	for {
		_, err := local.blobs.Get(t.Context(), cluster.key("lost"), unnamed)
		if errors.Is(err, hub.ErrNotFound) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the unnamed blob is still there: %v", err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// A hub that lost every object of a cluster gets them all again at a reconnect,
// when the client announces nothing on its own. The hub asks for the config maps,
// reads the kinds the cluster syncs in the config map of its synchronizer, and
// asks for those kinds too.
func TestEmptyHubGetsEverythingAgain(t *testing.T) {
	namespace := newNamespace(t, "hub-e2e-empty")
	createConfigMap(t, namespace, "kept")
	// The chart writes such a config map for the synchronizer.
	mustKubectl(t, "create", "configmap", "synchronizer", "--namespace", namespace, "--from-literal=config.json="+
		`{"inCluster":{"resources":[{"group":"","version":"v1","resource":"configmaps","strategy":"patch"},`+
		`{"group":"","version":"v1","resource":"serviceaccounts","strategy":"patch"}]}}`)
	cluster := startLocalHub(t).addCluster(t, "e2e", namespace)
	cluster.resources = append(cluster.resources, config.Resource{Version: "v1", Resource: "serviceaccounts", Strategy: domain.PatchStrategy})
	client := cluster.startClient(t)
	// Every namespace has this service account.
	serviceAccount := hub.ObjectKey{
		Cluster: cluster.id, Kind: hub.Kind{Version: "v1", Resource: "serviceaccounts"}, Namespace: namespace, Name: "default",
	}
	cluster.holds(t, "kept", map[string]string{"key": "1"})
	cluster.holdsObject(t, cluster.key("synchronizer"))
	cluster.holdsObject(t, serviceAccount)

	if err := cluster.local.ingester.Purge(t.Context(), cluster.id); err != nil {
		t.Fatal(err)
	}
	if counts, err := cluster.local.ingester.Counts(t.Context(), cluster.id); err != nil || len(counts) != 0 {
		t.Fatalf("after the loss the hub holds %v (%v), want nothing", counts, err)
	}

	client.reconnect()
	cluster.holds(t, "kept", map[string]string{"key": "1"})
	cluster.holdsObject(t, serviceAccount)
}

// Two member clusters with the same objects: the hub keeps a copy for each.
func TestTwoClientsStayApart(t *testing.T) {
	namespace := newNamespace(t, "hub-e2e-apart")
	createConfigMap(t, namespace, "shared")
	local := startLocalHub(t)
	east, west := local.addCluster(t, "east", namespace), local.addCluster(t, "west", namespace)
	east.startClient(t)
	west.startClient(t)

	east.holds(t, "shared", map[string]string{"key": "1"})
	west.holds(t, "shared", map[string]string{"key": "1"})
	if err := local.ingester.Delete(t.Context(), east.key("shared")); err != nil {
		t.Fatal(err)
	}
	west.holds(t, "shared", map[string]string{"key": "1"})
	east.holds(t, "shared", nil)
}

func TestRemoveClusterWithTheRealClient(t *testing.T) {
	namespace := newNamespace(t, "hub-e2e-remove")
	createConfigMap(t, namespace, "remove-me")
	cluster := startLocalHub(t).addCluster(t, "remove-e2e", namespace)
	client := cluster.startClient(t)
	cluster.holds(t, "remove-me", map[string]string{"key": "1"})

	response, err := hubCall(http.MethodDelete, cluster.local.url+"/api/v1/clusters/remove-e2e?purge=true", "")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE remove cluster = %d, want 204", response.StatusCode)
	}

	if _, err := cluster.local.registry.Get(t.Context(), cluster.id); !errors.Is(err, hub.ErrNotFound) {
		t.Errorf("registry Get() error = %v, want ErrNotFound", err)
	}
	if err := cluster.local.credentials.Verify(t.Context(), cluster.id, cluster.accessKey); !errors.Is(err, hub.ErrUnauthorized) {
		t.Errorf("credential Verify() error = %v, want ErrUnauthorized", err)
	}
	if _, err := cluster.local.ingester.Get(t.Context(), cluster.key("remove-me")); !errors.Is(err, hub.ErrNotFound) {
		t.Errorf("object Get() error = %v, want ErrNotFound", err)
	}
	if blobs, err := cluster.local.blobs.List(t.Context(), cluster.id); err != nil || len(blobs) != 0 {
		t.Fatalf("cluster blobs = %v (%v), want none", blobs, err)
	}

	client.mu.Lock()
	conn := client.conn
	client.mu.Unlock()
	if conn != nil {
		_ = conn.SetReadDeadline(time.Now().Add(messageTimeout))
		one := make([]byte, 1)
		if _, err := conn.Read(one); err == nil {
			t.Errorf("the removed cluster connection is still readable")
		}
	}

	headers := http.Header{
		core.AccountHeader:     {string(cluster.id)},
		core.AccessKeyHeader:   {cluster.accessKey},
		core.ClusterNameHeader: {cluster.name},
		core.VersionHeader:     {clientVersion(t)},
	}
	_, _, _, err = ws.Dialer{Header: ws.HandshakeHeaderHTTP(headers)}.Dial(t.Context(),
		"ws"+strings.TrimPrefix(cluster.local.url, "http")+"/synchronizer")
	if err == nil {
		t.Fatal("the removed member cluster reconnected")
	}
}
