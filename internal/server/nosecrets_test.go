package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/kubescape/go-logger"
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
)

// captureLog sends the hub's log, at debug level, to a file until the test ends.
// The pretty logger stands in for zap, which cannot change its writer: both get the same fields.
func captureLog(t *testing.T) (read func() string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hub.log")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		logger.InitLogger("")
		_ = file.Close()
	})
	t.Setenv(logger.EnvLoggerLevel, "debug")
	logger.InitLogger("pretty")
	logger.L().SetWriter(file)
	return func() string {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(content)
	}
}

func dialSyncAs(ctx context.Context, hubURL, account, accessKey, cluster string) (net.Conn, error) {
	headers := http.Header{
		core.AccountHeader:     {account},
		core.AccessKeyHeader:   {accessKey},
		core.ClusterNameHeader: {cluster},
		core.VersionHeader:     {MinClientVersion},
	}
	url := "ws" + strings.TrimPrefix(hubURL, "http") + synchronizerPath
	conn, _, _, err := ws.Dialer{Header: ws.HandshakeHeaderHTTP(headers)}.Dial(ctx, url)
	return conn, err
}

// waitForLog waits until the log holds text.
func waitForLog(t *testing.T, read func() string, text string) {
	t.Helper()
	for deadline := time.Now().Add(waitTimeout); !strings.Contains(read(), text); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the log never said %q:\n%s", text, read())
		}
	}
}

func TestNoSecretInTheLog(t *testing.T) {
	read := captureLog(t)
	s := newStores(t)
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
	options := s.options()
	options.Objects, options.Ingester, options.StoreCheck = ingester, ingester, blobs.Check
	options.NewSyncAdapter = func() adapters.Adapter { return syncadapter.New(ingester, s.registry, syncadapter.Options{}) }
	hubServer := httptest.NewServer(NewHandler(options))
	t.Cleanup(hubServer.Close)
	handler := hubServer.Config.Handler

	const wrongHubToken, proposedHubToken = "wrong-hub-token-0123456789", "proposed-hub-token-0123456789"
	if rec := callAs(handler, "Bearer "+wrongHubToken, http.MethodGet, "/api/v1/clusters", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("a wrong hub token: status %d, want 401", rec.Code)
	}
	if rec := callAs(handler, "Bearer "+wrongHubToken, http.MethodPut, "/api/v1/token", `{"token":"`+proposedHubToken+`"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("a token change with a wrong token: status %d, want 401", rec.Code)
	}

	rec := call(handler, http.MethodPost, "/api/v1/clusters", `{"name":"staging"}`)
	var added addedCluster
	if err := json.Unmarshal(rec.Body.Bytes(), &added); rec.Code != http.StatusCreated || err != nil {
		t.Fatalf("add a cluster: status %d, body %s", rec.Code, rec.Body)
	}
	account, accessKey := added.Credentials.Account, added.Credentials.AccessKey

	const wrongAccessKey = "wrong-access-key-0123456789abcdef"
	if _, err := dialSyncAs(t.Context(), hubServer.URL, account, wrongAccessKey, "staging"); err == nil {
		t.Fatal("a wrong access key connected")
	}
	waitForLog(t, read, "sync connection rejected")

	conn, err := dialSyncAs(t.Context(), hubServer.URL, account, accessKey, "staging")
	if err != nil {
		t.Fatal(err)
	}
	event := domain.EventPutObject
	send(t, conn, domain.PutObject{Event: &event, Kind: &demoKind, Namespace: "default", Name: "demo", Object: demoObject, MsgId: "1"})
	key := hub.ObjectKey{Cluster: hub.ClusterID(account), Kind: configMaps, Namespace: "default", Name: "demo"}
	for deadline := time.Now().Add(waitTimeout); ; time.Sleep(10 * time.Millisecond) {
		if _, err := ingester.Get(t.Context(), key); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the object did not reach the hub")
		}
	}
	_ = conn.Close()
	waitForLog(t, read, "sync connection ended")

	log := read()
	for name, secret := range map[string]string{
		"hub token": testHubToken, "wrong hub token": wrongHubToken, "proposed hub token": proposedHubToken,
		"access key": accessKey, "wrong access key": wrongAccessKey, "object store secret key": bucket.SecretKey,
	} {
		if secret != "" && strings.Contains(log, secret) {
			t.Errorf("the log holds the %s:\n%s", name, log)
		}
	}
}
