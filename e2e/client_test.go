//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"runtime/debug"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/kubescape/multi-cluster-hub/internal/extract"
	"github.com/kubescape/multi-cluster-hub/internal/frameworks"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/ingest"
	"github.com/kubescape/multi-cluster-hub/internal/s3store"
	"github.com/kubescape/multi-cluster-hub/internal/s3store/s3storetest"
	"github.com/kubescape/multi-cluster-hub/internal/server"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/sqlstoretest"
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
	bucket      s3storetest.Bucket
	registry    *sqlstore.Registry
	credentials *sqlstore.CredentialStore
}

var database = flag.String("database", "sqlite", "database of the test hubs: sqlite, or postgres on the server of internal/sqlstore/sqlstoretest/postgres.json")

func localHubDatabase(t *testing.T) sqlstoretest.Kind {
	t.Helper()
	for _, kind := range sqlstoretest.Kinds {
		if kind.Name == *database {
			return kind
		}
	}
	t.Fatalf("-database %q is not sqlite or postgres", *database)
	return sqlstoretest.Kind{}
}

// startLocalHub runs a hub that passes over a connected cluster at connect only.
func startLocalHub(t *testing.T) *localHub {
	t.Helper()
	return startLocalHubWithPasses(t, 0, 0, nil)
}

// startLocalHubWithPasses runs a hub that repeats its pass at every interval and
// sweeps the blobs that are older than grace. A messages log turns the debug mode on.
func startLocalHubWithPasses(t *testing.T, interval, grace time.Duration, messages io.Writer) *localHub {
	t.Helper()
	db := sqlstoretest.Migrated(t, localHubDatabase(t))
	registry := sqlstore.NewRegistry(db, core.DefaultServerReadTimeout)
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
	frameworkService, err := frameworks.New(sqlstore.NewFrameworkStore(db), frameworks.Regolibrary)
	if err != nil {
		t.Fatal(err)
	}
	compliance := views.NewCompliance(index, registry, frameworkService)
	vulnerabilities := views.NewVulnerabilities(index, registry)
	workloads := views.NewWorkloads(vulnerabilities, compliance)
	local := &localHub{ingester: ingester, blobs: blobs, bucket: bucket, registry: registry, credentials: sqlstore.NewCredentialStore(db)}
	tokens := sqlstore.NewHubToken(db)
	if err := tokens.SetFirst(t.Context(), hubToken, false); err != nil {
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
		Settings:            sqlstore.NewSettings(db, ""),
		Credentials:         local.credentials,
		Registry:            registry,
		Objects:             ingester,
		Ingester:            ingester,
		Compliance:          compliance,
		Frameworks:          frameworkService,
		Vulnerabilities:     vulnerabilities,
		Workloads:           workloads,
		DefaultPassInterval: interval,
		HubToken:            tokens,
		NewSyncAdapter:      func() adapters.Adapter { return syncadapter.New(ingester, registry, options) },
		StoreCheck:          blobs.Check,
		SyncMessageLog:      messages,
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
	mu    sync.Mutex
	conn  net.Conn
	dials []dialAttempt
}

// dialAttempt is one time the client connected or tried to.
type dialAttempt struct {
	at  time.Time
	err error
}

// refusals returns how many times the hub refused the client.
func (c *clusterClient) refusals() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	refused := 0
	for _, dial := range c.dials {
		if dial.err != nil {
			refused++
		}
	}
	return refused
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
		client.mu.Lock()
		defer client.mu.Unlock()
		client.dials = append(client.dials, dialAttempt{at: time.Now(), err: err})
		if err == nil {
			client.conn = conn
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

// The object store fails in the middle of a stream. The hub closes the connection at the
// first write that fails and refuses the client until the store is back. The client backs
// off, and once it is admitted again the hub holds every change of the outage.
func TestAFailingStorePausesTheStream(t *testing.T) {
	namespace := newNamespace(t, "hub-e2e-outage")
	for _, name := range []string{"changed", "removed"} {
		createConfigMap(t, namespace, name)
	}
	local := startLocalHub(t)
	cluster := local.addCluster(t, "e2e", namespace)
	client := cluster.startClient(t)
	cluster.holds(t, "changed", map[string]string{"key": "1"})
	cluster.holds(t, "removed", map[string]string{"key": "1"})

	outage := time.Now()
	end := local.bucket.Outage(t)
	setConfigMapKey(t, namespace, "changed", "2")
	createConfigMap(t, namespace, "added")
	mustKubectl(t, "delete", "configmap", "removed", "--namespace", namespace)
	for deadline := time.Now().Add(messageTimeout); client.refusals() < 3; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the hub refused the client %d times while the store failed, want 3", client.refusals())
		}
	}
	if seen, err := local.registry.Get(t.Context(), cluster.id); err != nil || seen.Connected {
		t.Errorf("while the store fails the cluster is %+v (%v), want it disconnected", seen, err)
	}

	end()
	back := time.Now()
	cluster.holds(t, "changed", map[string]string{"key": "2"})
	cluster.holds(t, "added", map[string]string{"key": "1"})
	cluster.holds(t, "removed", nil)
	t.Logf("the hub holds every change %s after the store is back", time.Since(back).Round(time.Millisecond))
	client.mu.Lock()
	for _, dial := range client.dials {
		t.Logf("dial at %+.2fs after the outage began: %v", dial.at.Sub(outage).Seconds(), dial.err)
	}
	client.mu.Unlock()
}

// While a cluster stays connected, the hub repeats its pass on a timer: it
// reconciles again, and it removes a blob that no index entry names.
func TestPassesRepeatWhileConnected(t *testing.T) {
	namespace := newNamespace(t, "hub-e2e-passes")
	createConfigMap(t, namespace, "lost")
	// The hub can only reconcile a kind of which it holds an object.
	createConfigMap(t, namespace, "kept")
	local := startLocalHubWithPasses(t, 3*time.Second, 2*time.Second, nil)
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

// messageLog collects the debug log of the hub's sync messages.
type messageLog struct {
	mu    sync.Mutex
	lines []byte
}

func (l *messageLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, p...)
	return len(p), nil
}

// reconciliations counts the reconciliation batches the hub sent to each account.
func (l *messageLog) reconciliations(t *testing.T) map[hub.ClusterID]int {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	counts := map[hub.ClusterID]int{}
	for line := range strings.Lines(string(l.lines)) {
		var record struct {
			Account   hub.ClusterID   `json:"account"`
			Direction string          `json:"direction"`
			Message   json.RawMessage `json:"message"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		if record.Direction == "sent" && strings.Contains(string(record.Message), `"reconciliation"`) {
			counts[record.Account]++
		}
	}
	return counts
}

// Two clusters on one hub pass at different intervals: one at its own, set through
// the API, and one at the hub's default.
func TestEachClusterPassesAtItsOwnInterval(t *testing.T) {
	namespace := newNamespace(t, "hub-e2e-intervals")
	createConfigMap(t, namespace, "kept")
	messages := &messageLog{}
	local := startLocalHubWithPasses(t, 6*time.Second, time.Hour, messages)
	fast, slow := local.addCluster(t, "fast", namespace), local.addCluster(t, "slow", namespace)

	response, err := hubCall(http.MethodPatch, local.url+"/api/v1/clusters/fast", `{"reconcileInterval": "2s"}`)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(body), `"effectiveReconcileInterval":"2s"`) {
		t.Fatalf("PATCH = %d %s (%v)", response.StatusCode, body, err)
	}

	fast.startClient(t)
	slow.startClient(t)
	fast.holds(t, "kept", map[string]string{"key": "1"})
	slow.holds(t, "kept", map[string]string{"key": "1"})
	// About 13 seconds after connect: the pass at connect, then one per interval.
	time.Sleep(12 * time.Second)

	// One kind, config maps, so one batch per pass.
	counts := messages.reconciliations(t)
	if counts[fast.id] < 5 || counts[slow.id] < 2 || counts[slow.id] > 3 {
		t.Errorf("passes of fast (2s) = %d, want at least 5; of slow (6s) = %d, want 2 or 3", counts[fast.id], counts[slow.id])
	}
}

// receivedSince returns the events of the messages the hub received after since.
func (l *messageLog) receivedSince(t *testing.T, since time.Time) []domain.Event {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	var events []domain.Event
	for line := range strings.Lines(string(l.lines)) {
		var record struct {
			Time      time.Time      `json:"time"`
			Direction string         `json:"direction"`
			Message   domain.Generic `json:"message"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		if record.Direction == "received" && record.Time.After(since) && record.Message.Event != nil {
			events = append(events, *record.Message.Event)
		}
	}
	return events
}

// A connected cluster in which nothing changes sends only pings, every 50 seconds.
// They keep its last-seen time current.
func TestPingsKeepAnIdleClusterSeen(t *testing.T) {
	namespace := newNamespace(t, "hub-e2e-idle")
	createConfigMap(t, namespace, "kept")
	messages := &messageLog{}
	local := startLocalHubWithPasses(t, 0, 0, messages)
	cluster := local.addCluster(t, "idle", namespace)
	cluster.startClient(t)
	cluster.holds(t, "kept", map[string]string{"key": "1"})
	// Past the throttle of 10 seconds and the traffic of the connect.
	time.Sleep(12 * time.Second)
	idle := time.Now()

	deadline := idle.Add(70 * time.Second)
	for {
		seen, err := local.registry.Get(t.Context(), cluster.id)
		if err != nil {
			t.Fatal(err)
		}
		if seen.LastSeen.After(idle) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("last seen stayed at %v on an idle connection", seen.LastSeen)
		}
		time.Sleep(time.Second)
	}
	events := messages.receivedSince(t, idle)
	for _, event := range events {
		if event != domain.EventPing {
			t.Errorf("the idle cluster sent %v; the test needs a connection with pings only", events)
			break
		}
	}
	if len(events) == 0 {
		t.Error("the hub received no ping, so something else moved last seen")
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
