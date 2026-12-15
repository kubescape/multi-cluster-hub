package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	"github.com/kubescape/multi-cluster-hub/internal/extract"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/ingest"
	"github.com/kubescape/multi-cluster-hub/internal/s3store"
	"github.com/kubescape/multi-cluster-hub/internal/s3store/s3storetest"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/syncadapter"
	storageutils "github.com/kubescape/storage/pkg/utils"
	"github.com/kubescape/synchronizer/adapters"
	"github.com/kubescape/synchronizer/core"
	"github.com/kubescape/synchronizer/domain"
	"github.com/kubescape/synchronizer/utils"
)

const waitTimeout = 5 * time.Second

// hubIngester is a real ingester on the stores and a bucket of its own.
func hubIngester(t *testing.T, s testStores) *ingest.Ingester {
	t.Helper()
	bucket := s3storetest.NewBucket(t)
	blobs, err := s3store.Open(t.Context(), s3store.Options{
		Endpoint: bucket.Endpoint, Region: bucket.Region, Bucket: bucket.Name,
		AccessKey: bucket.AccessKey, SecretKey: bucket.SecretKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	index, err := sqlstore.NewIndex(s.db, sqlstore.RowTables)
	if err != nil {
		t.Fatal(err)
	}
	ingester, err := ingest.New(blobs, index, storageutils.CanonicalHash, extract.All())
	if err != nil {
		t.Fatal(err)
	}
	return ingester
}

// hubAdapter is the hub's own adapter over a real ingester.
func hubAdapter(t *testing.T, s testStores) (adapters.Adapter, *ingest.Ingester) {
	t.Helper()
	ingester := hubIngester(t, s)
	return syncadapter.New(ingester, s.registry, syncadapter.Options{}), ingester
}

// recordingAdapter is the hub's adapter. It also reports the context of every
// Start and every Stop.
type recordingAdapter struct {
	adapters.Adapter
	started chan context.Context
	stopped chan struct{}
}

func newRecordingAdapter(t *testing.T, s testStores) *recordingAdapter {
	adapter, _ := hubAdapter(t, s)
	return &recordingAdapter{
		Adapter: adapter,
		started: make(chan context.Context, 1),
		stopped: make(chan struct{}, 1),
	}
}

func (a *recordingAdapter) Start(ctx context.Context) error {
	a.started <- ctx
	return a.Adapter.Start(ctx)
}

func (a *recordingAdapter) Stop(ctx context.Context) error {
	a.stopped <- struct{}{}
	return a.Adapter.Stop(ctx)
}

// startHub serves the hub's routes with adapter behind the stores.
func startHub(t *testing.T, s testStores, adapter adapters.Adapter) (hubURL string) {
	t.Helper()
	return startHubWithMessageLog(t, s, adapter, nil)
}

func startHubWithMessageLog(t *testing.T, s testStores, adapter adapters.Adapter, messageLog io.Writer) (hubURL string) {
	t.Helper()
	hubServer := httptest.NewServer(NewHandler(Options{
		Credentials:    s.credentials,
		Registry:       s.registry,
		NewSyncAdapter: func() adapters.Adapter { return adapter },
		SyncMessageLog: messageLog,
	}))
	t.Cleanup(hubServer.Close)
	return hubServer.URL
}

func dialSync(ctx context.Context, hubURL, account, accessKey string) (net.Conn, error) {
	headers := http.Header{
		core.AccountHeader:     {account},
		core.AccessKeyHeader:   {accessKey},
		core.ClusterNameHeader: {"prod"},
		core.VersionHeader:     {MinClientVersion},
	}
	url := "ws" + strings.TrimPrefix(hubURL, "http") + synchronizerPath
	conn, _, _, err := ws.Dialer{Header: ws.HandshakeHeaderHTTP(headers)}.Dial(ctx, url)
	return conn, err
}

func receive[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(waitTimeout):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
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

var (
	demoKind   = domain.Kind{Version: "v1", Resource: "configmaps"}
	demoObject = `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"demo","namespace":"default","resourceVersion":"1"},"data":{"k":"v1"}}`
)

func TestSyncObjectReachesTheIngester(t *testing.T) {
	s := newStores(t)
	adapter, ingester := hubAdapter(t, s)
	conn, err := dialSync(t.Context(), startHub(t, s, adapter), s.account, s.accessKey)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	event := domain.EventPutObject
	send(t, conn, domain.PutObject{Event: &event, Kind: &demoKind, Namespace: "default", Name: "demo", Object: demoObject, MsgId: "1"})

	key := hub.ObjectKey{
		Cluster: hub.ClusterID(s.account), Kind: hub.Kind{Version: "v1", Resource: "configmaps"}, Namespace: "default", Name: "demo",
	}
	deadline := time.Now().Add(waitTimeout)
	for {
		if got, err := ingester.Get(t.Context(), key); err == nil && string(got) == demoObject {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the object did not reach the hub's ingester")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// touchCounter is the real registry. It counts the calls of Touch.
type touchCounter struct {
	hub.Registry
	touches atomic.Int32
}

func (r *touchCounter) Touch(ctx context.Context, id hub.ClusterID) error {
	r.touches.Add(1)
	return r.Registry.Touch(ctx, id)
}

// The server core drops a ping before the adapter, so the handler records it. A burst counts once.
func TestSyncPingsMoveLastSeen(t *testing.T) {
	s := newStores(t)
	adapter, _ := hubAdapter(t, s)
	registry := &touchCounter{Registry: s.registry}
	hubServer := httptest.NewServer(NewHandler(Options{
		Credentials: s.credentials, Registry: registry, NewSyncAdapter: func() adapters.Adapter { return adapter },
	}))
	t.Cleanup(hubServer.Close)
	conn, err := dialSync(t.Context(), hubServer.URL, s.account, s.accessKey)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	cluster := func() hub.Cluster {
		t.Helper()
		got, err := s.registry.Get(t.Context(), hub.ClusterID(s.account))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	deadline := time.Now().Add(waitTimeout)
	for !cluster().Connected {
		if time.Now().After(deadline) {
			t.Fatal("the cluster did not connect")
		}
		time.Sleep(10 * time.Millisecond)
	}
	connected := cluster().LastSeen
	time.Sleep(5 * time.Millisecond)

	ping := domain.EventPing
	send(t, conn, domain.Generic{Event: &ping, MsgId: "1"})
	deadline = time.Now().Add(waitTimeout)
	for registry.touches.Load() == 0 || !cluster().LastSeen.After(connected) {
		if time.Now().After(deadline) {
			t.Fatalf("after a ping: %d touches, last seen %v, connected %v", registry.touches.Load(), cluster().LastSeen, connected)
		}
		time.Sleep(10 * time.Millisecond)
	}

	for i := range 40 {
		send(t, conn, domain.Generic{Event: &ping, MsgId: fmt.Sprint("ping-", i)})
	}
	time.Sleep(200 * time.Millisecond)
	if got := registry.touches.Load(); got != 1 {
		t.Errorf("a ping and a burst of 40 more touched the registry %d times, want 1", got)
	}
}

func TestSyncRejectsWrongCredentials(t *testing.T) {
	s := newStores(t)
	adapter, _ := hubAdapter(t, s)
	_, err := dialSync(t.Context(), startHub(t, s, adapter), s.account, "wrong")
	var status ws.StatusError
	if !errors.As(err, &status) || int(status) != http.StatusUnauthorized {
		t.Errorf("dial error = %v, want status %d", err, http.StatusUnauthorized)
	}
}

func TestSyncConnectionLifecycle(t *testing.T) {
	t.Run("the adapter gets the identity and can close the connection", func(t *testing.T) {
		s := newStores(t)
		adapter := newRecordingAdapter(t, s)
		conn, err := dialSync(t.Context(), startHub(t, s, adapter), s.account, s.accessKey)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()

		ctx := receive(t, adapter.started, "the adapter to start")
		if id := utils.ClientIdentifierFromContext(ctx); id.Account != s.account || id.Cluster != "prod" || id.ConnectionId == "" {
			t.Errorf("identity = %+v", id)
		}
		closeConnection := utils.ConnectionCloserFromContext(ctx)
		if closeConnection == nil {
			t.Fatal("the context has no connection closer")
		}
		closeConnection()

		receive(t, adapter.stopped, "the adapter to stop")
		// The hub may have sent its first batch before it closed the connection.
		_ = conn.SetReadDeadline(time.Now().Add(waitTimeout))
		if _, err := io.Copy(io.Discard, conn); errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("the connection is still open %s after the adapter closed it", waitTimeout)
		}
	})

	t.Run("a client that leaves stops the adapter", func(t *testing.T) {
		s := newStores(t)
		adapter := newRecordingAdapter(t, s)
		conn, err := dialSync(t.Context(), startHub(t, s, adapter), s.account, s.accessKey)
		if err != nil {
			t.Fatal(err)
		}
		receive(t, adapter.started, "the adapter to start")
		conn.Close()
		receive(t, adapter.stopped, "the adapter to stop")
	})
}
