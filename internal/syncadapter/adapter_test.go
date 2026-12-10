package syncadapter_test

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/server"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/syncadapter"
	"github.com/kubescape/synchronizer/adapters"
	"github.com/kubescape/synchronizer/core"
	"github.com/kubescape/synchronizer/domain"
)

// recordingIngester records puts and deletes. Any other call panics: the
// embedded interface is nil.
type recordingIngester struct {
	hub.Ingester
	mu      sync.Mutex
	objects map[hub.ObjectKey][]byte
	deleted []hub.ObjectKey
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

func identityContext(t *testing.T, account, cluster string) context.Context {
	return context.WithValue(t.Context(), domain.ContextKeyClientIdentifier,
		domain.ClientIdentifier{Account: account, Cluster: cluster})
}

var (
	configMaps = domain.Kind{Version: "v1", Resource: "configmaps"}
	summaries  = domain.Kind{Group: "spdx.softwarecomposition.kubescape.io", Version: "v1beta1", Resource: "vulnerabilitymanifestsummaries"}
)

func TestAdapterForwardsPutAndDelete(t *testing.T) {
	ingester := newRecordingIngester()
	ctx := identityContext(t, "account-a", "prod")
	adapter := syncadapter.New(ingester)
	adapter.RegisterCallbacks(ctx, domain.Callbacks{})

	tests := []struct {
		name string
		id   domain.KindName
		want hub.ObjectKey
	}{
		{
			name: "namespaced object in a named group",
			id:   domain.KindName{Kind: &summaries, Namespace: "payments", Name: "deployment-api"},
			want: hub.ObjectKey{
				Cluster:   "account-a",
				Kind:      hub.Kind{Group: summaries.Group, Version: "v1beta1", Resource: summaries.Resource},
				Namespace: "payments", Name: "deployment-api",
			},
		},
		{
			name: "cluster-scoped object in the core group",
			id:   domain.KindName{Kind: &domain.Kind{Version: "v1", Resource: "nodes"}, Name: "node-1"},
			want: hub.ObjectKey{Cluster: "account-a", Kind: hub.Kind{Version: "v1", Resource: "nodes"}, Name: "node-1"},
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
	ctx := identityContext(t, "account-a", "prod")
	adapter := syncadapter.New(newRecordingIngester())
	adapter.RegisterCallbacks(ctx, domain.Callbacks{})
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

func TestAdapterDoesNotHandleVerifyAndPatchYet(t *testing.T) {
	ctx := identityContext(t, "account-a", "prod")
	adapter := syncadapter.New(newRecordingIngester()) // any ingester call but put and delete would panic
	adapter.RegisterCallbacks(ctx, domain.Callbacks{})
	id := domain.KindName{Kind: &configMaps, Namespace: "default", Name: "demo"}

	if err := adapter.VerifyObject(ctx, id, "abc"); err != nil {
		t.Errorf("VerifyObject() = %v", err)
	}
	if err := adapter.PatchObject(ctx, id, "abc", []byte(`{}`)); err != nil {
		t.Errorf("PatchObject() = %v", err)
	}
}

func TestAdapterIsRelatedToItsCluster(t *testing.T) {
	adapter := syncadapter.New(newRecordingIngester())
	adapter.RegisterCallbacks(identityContext(t, "account-a", "prod"), domain.Callbacks{})
	if !adapter.IsRelated(t.Context(), domain.ClientIdentifier{Account: "account-a", Cluster: "prod"}) {
		t.Error("the adapter is not related to its own cluster")
	}
	if adapter.IsRelated(t.Context(), domain.ClientIdentifier{Account: "account-b", Cluster: "prod"}) {
		t.Error("the adapter is related to another account")
	}
}

// Two member clusters connect through the real handler, each with the
// synchronizer's own client core, and send an object with the same name.
func TestTwoClustersStayApart(t *testing.T) {
	db, err := sqlstore.OpenSQLite(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := sqlstore.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	credentials := sqlstore.NewCredentialStore(db)
	ingester := newRecordingIngester()
	hubServer := httptest.NewServer(server.NewHandler(server.Options{
		Credentials:    credentials,
		NewSyncAdapter: func() adapters.Adapter { return syncadapter.New(ingester) },
	}))
	t.Cleanup(hubServer.Close)

	id := domain.KindName{Kind: &configMaps, Namespace: "default", Name: "demo"}
	sent := map[hub.ClusterID][]byte{}
	for _, account := range []string{"account-a", "account-b"} {
		accessKey, err := credentials.Issue(t.Context(), hub.ClusterID(account))
		if err != nil {
			t.Fatal(err)
		}
		ctx := identityContext(t, account, "prod")
		newConn := func() (net.Conn, error) {
			headers := http.Header{
				core.AccountHeader:     {account},
				core.AccessKeyHeader:   {accessKey},
				core.ClusterNameHeader: {"prod"},
			}
			url := "ws" + strings.TrimPrefix(hubServer.URL, "http") + "/synchronizer"
			conn, _, _, err := ws.Dialer{Header: ws.HandshakeHeaderHTTP(headers)}.Dial(ctx, url)
			return conn, err
		}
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

		object := []byte(`{"metadata":{"name":"demo","namespace":"default"},"data":{"from":"` + account + `"}}`)
		if err := clientAdapter.TestCallPutOrPatch(ctx, id, nil, object); err != nil {
			t.Fatal(err)
		}
		sent[hub.ClusterID(account)] = object
	}

	deadline := time.Now().Add(5 * time.Second)
	for cluster, want := range sent {
		key := hub.ObjectKey{Cluster: cluster, Kind: hub.Kind{Version: "v1", Resource: "configmaps"}, Namespace: "default", Name: "demo"}
		for {
			if got, ok := ingester.object(key); ok && bytes.Equal(got, want) {
				break
			}
			if time.Now().After(deadline) {
				got, _ := ingester.object(key)
				t.Fatalf("ingester has %q for %s, want %q", got, cluster, want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}
