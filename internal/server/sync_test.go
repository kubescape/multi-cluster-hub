package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/kubescape/synchronizer/adapters"
	"github.com/kubescape/synchronizer/core"
	"github.com/kubescape/synchronizer/domain"
	"github.com/kubescape/synchronizer/utils"
)

const waitTimeout = 5 * time.Second

// recordingAdapter is the synchronizer's mock server adapter. It also reports
// the context of every Start and every Stop.
type recordingAdapter struct {
	*adapters.MockAdapter
	started chan context.Context
	stopped chan struct{}
}

func newRecordingAdapter() *recordingAdapter {
	return &recordingAdapter{
		MockAdapter: adapters.NewMockAdapter(false),
		started:     make(chan context.Context, 1),
		stopped:     make(chan struct{}, 1),
	}
}

func (a *recordingAdapter) Start(ctx context.Context) error {
	a.started <- ctx
	return a.MockAdapter.Start(ctx)
}

func (a *recordingAdapter) Stop(ctx context.Context) error {
	a.stopped <- struct{}{}
	return a.MockAdapter.Stop(ctx)
}

// startHub serves the hub's routes with adapter behind real stores.
func startHub(t *testing.T, adapter adapters.Adapter) (hubURL string, s testStores) {
	t.Helper()
	return startHubWithMessageLog(t, adapter, nil)
}

func startHubWithMessageLog(t *testing.T, adapter adapters.Adapter, messageLog io.Writer) (hubURL string, s testStores) {
	t.Helper()
	s = newStores(t)
	hub := httptest.NewServer(NewHandler(Options{
		Credentials:    s.credentials,
		Registry:       s.registry,
		NewSyncAdapter: func() adapters.Adapter { return adapter },
		SyncMessageLog: messageLog,
	}))
	t.Cleanup(hub.Close)
	return hub.URL, s
}

func dialSync(ctx context.Context, hubURL, account, accessKey string) (net.Conn, error) {
	headers := http.Header{
		core.AccountHeader:     {account},
		core.AccessKeyHeader:   {accessKey},
		core.ClusterNameHeader: {"prod"},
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

// startMockClient connects the synchronizer's own client core, with its mock adapter, to the hub.
func startMockClient(t *testing.T, hubURL string, s testStores) (context.Context, *adapters.MockAdapter) {
	t.Helper()
	ctx := context.WithValue(t.Context(), domain.ContextKeyClientIdentifier,
		domain.ClientIdentifier{Account: s.account, Cluster: "prod"})
	newConn := func() (net.Conn, error) { return dialSync(ctx, hubURL, s.account, s.accessKey) }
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
	return ctx, clientAdapter
}

var (
	demoID     = domain.KindName{Kind: &domain.Kind{Version: "v1", Resource: "configmaps"}, Namespace: "default", Name: "demo"}
	demoObject = []byte(`{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"demo","namespace":"default","resourceVersion":"1"},"data":{"k":"v1"}}`)
)

func TestSyncObjectReachesTheAdapter(t *testing.T) {
	serverAdapter := adapters.NewMockAdapter(false)
	hubURL, s := startHub(t, serverAdapter)
	ctx, clientAdapter := startMockClient(t, hubURL, s)
	if err := clientAdapter.TestCallVerifyObject(ctx, demoID, demoObject); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(waitTimeout)
	for {
		if got, ok := serverAdapter.LoadResource(demoID.String()); ok && bytes.Equal(got, demoObject) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the object did not reach the hub's adapter")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSyncRejectsWrongCredentials(t *testing.T) {
	hubURL, s := startHub(t, adapters.NewMockAdapter(false))
	_, err := dialSync(t.Context(), hubURL, s.account, "wrong")
	var status ws.StatusError
	if !errors.As(err, &status) || int(status) != http.StatusUnauthorized {
		t.Errorf("dial error = %v, want status %d", err, http.StatusUnauthorized)
	}
}

func TestSyncConnectionLifecycle(t *testing.T) {
	t.Run("the adapter gets the identity and can close the connection", func(t *testing.T) {
		adapter := newRecordingAdapter()
		hubURL, s := startHub(t, adapter)
		conn, err := dialSync(t.Context(), hubURL, s.account, s.accessKey)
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
		_ = conn.SetReadDeadline(time.Now().Add(waitTimeout))
		if _, err := conn.Read(make([]byte, 1)); err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("read on the closed connection: %v, want it to fail at once", err)
		}
	})

	t.Run("a client that leaves stops the adapter", func(t *testing.T) {
		adapter := newRecordingAdapter()
		hubURL, s := startHub(t, adapter)
		conn, err := dialSync(t.Context(), hubURL, s.account, s.accessKey)
		if err != nil {
			t.Fatal(err)
		}
		receive(t, adapter.started, "the adapter to start")
		conn.Close()
		receive(t, adapter.stopped, "the adapter to stop")
	})
}
