package clusters_test

import (
	"errors"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/clusters"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
)

func TestAddAndRemove(t *testing.T) {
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
	credentials := sqlstore.NewCredentialStore(db)
	service := clusters.New(registry, credentials, nil)
	address, err := url.Parse("https://hub.example.com")
	if err != nil {
		t.Fatal(err)
	}

	added, err := service.Add(t.Context(), "staging", address)
	if err != nil {
		t.Fatal(err)
	}
	if added.Cluster.Name != "staging" || added.AccessKey == "" || added.HelmCommand == "" {
		t.Errorf("added = %+v", added)
	}
	if err := credentials.Verify(t.Context(), added.Cluster.ID, added.AccessKey); err != nil {
		t.Errorf("issued key does not verify: %v", err)
	}

	if err := service.Remove(t.Context(), "staging", false); !errors.Is(err, clusters.ErrPurgeRequired) {
		t.Errorf("Remove(purge=false) error = %v, want ErrPurgeRequired", err)
	}
	if _, err := registry.Get(t.Context(), added.Cluster.ID); err != nil {
		t.Errorf("purge=false removed the cluster: %v", err)
	}
	if err := service.Remove(t.Context(), "staging", true); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Get(t.Context(), added.Cluster.ID); !errors.Is(err, hub.ErrNotFound) {
		t.Errorf("registry Get() error = %v, want ErrNotFound", err)
	}
	if err := credentials.Verify(t.Context(), added.Cluster.ID, added.AccessKey); !errors.Is(err, hub.ErrUnauthorized) {
		t.Errorf("credential Verify() error = %v, want ErrUnauthorized", err)
	}
}
