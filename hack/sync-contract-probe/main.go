//go:build ignore

// Probe for T0.1. It runs the synchronizer core as client and server, each with
// the mock adapter, and prints every websocket message that crosses the wire.
//
// Run it from the synchronizer clone, so its module resolves the imports:
//
//	cd synchronizer && go run ../multi-cluster-hub/hack/sync-contract-probe/main.go
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	"github.com/kubescape/go-logger"
	storageutils "github.com/kubescape/storage/pkg/utils"
	"github.com/kubescape/synchronizer/adapters"
	"github.com/kubescape/synchronizer/cmd/server/authentication"
	"github.com/kubescape/synchronizer/core"
	"github.com/kubescape/synchronizer/domain"
	"github.com/kubescape/synchronizer/utils"
)

const account = "11111111-2222-3333-4444-555555555555"

var (
	kind = domain.Kind{Group: "", Version: "v1", Resource: "configmaps"}
	id   = domain.KindName{Kind: &kind, Name: "demo", Namespace: "default"}
)

func object(resourceVersion int, value string) []byte {
	return []byte(fmt.Sprintf(`{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"demo","namespace":"default","resourceVersion":"%d"},"data":{"k":"%s"}}`, resourceVersion, value))
}

// serve starts a server the way cmd/server does: auth middleware, then the core.
func serve(adapter adapters.Adapter) string {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, _, err := ws.UpgradeHTTP(r, w)
		if err != nil {
			return
		}
		defer conn.Close()
		server, err := core.NewSynchronizerServer(r.Context(), []adapters.Adapter{adapter}, conn)
		if err != nil {
			return
		}
		_ = server.Start(r.Context())
	})
	return listen(authentication.AuthenticationServerMiddleware(nil, handler))
}

// tap forwards a websocket connection to upstream and prints each message.
func tap(upstream string) string {
	return listen(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers := http.Header{}
		for name, values := range r.Header {
			if strings.HasPrefix(name, "X-") {
				headers[name] = values
			}
		}
		fmt.Println("handshake headers:", strings.Join(headerNames(headers), ", "))
		up, _, _, err := ws.Dialer{Header: ws.HandshakeHeaderHTTP(headers)}.Dial(r.Context(), "ws://"+upstream)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer up.Close()
		down, _, _, err := ws.UpgradeHTTP(r, w)
		if err != nil {
			return
		}
		defer down.Close()
		go func() {
			for {
				data, err := wsutil.ReadServerBinary(up)
				if err != nil {
					return
				}
				fmt.Println("server -> client:", string(data))
				if wsutil.WriteServerBinary(down, data) != nil {
					return
				}
			}
		}()
		for {
			data, err := wsutil.ReadClientBinary(down)
			if err != nil {
				return
			}
			fmt.Println("client -> server:", string(data))
			if wsutil.WriteClientBinary(up, data) != nil {
				return
			}
		}
	}))
}

func listen(handler http.Handler) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	go func() { _ = http.Serve(listener, handler) }()
	return listener.Addr().String()
}

func headerNames(headers http.Header) []string {
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	return names
}

func dial(ctx context.Context, addr string, headers http.Header) (net.Conn, error) {
	conn, _, _, err := ws.Dialer{Header: ws.HandshakeHeaderHTTP(headers)}.Dial(ctx, "ws://"+addr)
	return conn, err
}

func step(title string, run func() error) {
	fmt.Printf("\n## %s\n", title)
	if err := run(); err != nil {
		fmt.Println("error:", err)
	}
	time.Sleep(500 * time.Millisecond)
}

func main() {
	_ = logger.L().SetLevel("fatal")
	ctx := context.WithValue(context.Background(), domain.ContextKeyClientIdentifier,
		domain.ClientIdentifier{Account: account, Cluster: "probe"})

	clientAdapter := adapters.NewMockAdapter(true)
	serverAdapter := adapters.NewMockAdapter(false)
	serverAddr := serve(serverAdapter)
	tapAddr := tap(serverAddr)
	credentials := http.Header{
		core.AccessKeyHeader:   {"probe-key"},
		core.AccountHeader:     {account},
		core.ClusterNameHeader: {"probe"},
		core.VersionHeader:     {"v0.0.999"},
	}

	step("handshake without credentials", func() error {
		_, err := dial(ctx, serverAddr, nil)
		var status ws.StatusError
		if errors.As(err, &status) {
			fmt.Println("server answered HTTP", int(status))
			return nil
		}
		return fmt.Errorf("expected a status error, got %v", err)
	})
	step(`handshake with version "invalid"`, func() error {
		headers := credentials.Clone()
		headers[core.VersionHeader] = []string{"invalid"}
		_, err := dial(ctx, serverAddr, headers)
		var status ws.StatusError
		if errors.As(err, &status) {
			fmt.Println("server answered HTTP", int(status))
			return nil
		}
		return fmt.Errorf("expected a status error, got %v", err)
	})
	step("connect: the client pings at once, then every 50 seconds", func() error {
		newConn := func() (net.Conn, error) { return dial(ctx, tapAddr, credentials) }
		conn, err := newConn()
		if err != nil {
			return err
		}
		client, err := core.NewSynchronizerClient(ctx, []adapters.Adapter{clientAdapter}, conn, newConn)
		if err != nil {
			return err
		}
		go func() { _ = client.Start(ctx) }()
		return nil
	})
	step("the client announces an object the server does not have", func() error {
		return clientAdapter.TestCallVerifyObject(ctx, id, object(1, "v1"))
	})
	step("the client announces it again: checksums match, the server stays silent", func() error {
		return clientAdapter.TestCallVerifyObject(ctx, id, object(1, "v1"))
	})
	step("the object changes: patch strategy sends a merge patch", func() error {
		return clientAdapter.TestCallPutOrPatch(ctx, id, object(1, "v1"), object(2, "v2"))
	})
	step("the server copy has drifted: the patch fails its checksum", func() error {
		drifted := strings.Replace(string(object(2, "v2")), `"data":{`, `"data":{"drift":"x",`, 1)
		serverAdapter.StoreResource(id.String(), []byte(drifted))
		return clientAdapter.TestCallPutOrPatch(ctx, id, nil, object(3, "v3"))
	})
	step("the server sends a reconciliation batch", func() error {
		callbacks, err := serverAdapter.Callbacks(ctx)
		if err != nil {
			return err
		}
		current, _ := clientAdapter.LoadResource(id.String())
		checksum, err := storageutils.CanonicalHash(current)
		if err != nil {
			return err
		}
		batchCtx := utils.ContextFromGeneric(ctx, domain.Generic{MsgId: utils.NewMsgId()})
		return callbacks.Batch(batchCtx, kind, domain.ReconciliationBatch, domain.BatchItems{
			NewChecksum: []domain.NewChecksum{{Name: id.Name, Namespace: id.Namespace, ResourceVersion: 3, Checksum: checksum}},
		})
	})
	step("the object is deleted", func() error {
		return clientAdapter.TestCallDeleteObject(ctx, id)
	})

	_, onServer := serverAdapter.LoadResource(id.String())
	fmt.Println("\nobject still on the server:", onServer)
}
