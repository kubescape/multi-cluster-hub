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

func TestParseAndFormatInterval(t *testing.T) {
	for text, want := range map[string]string{
		"0": "0", "0s": "0", "1s": "1s", "90s": "1m30s", "30m": "30m", "60m": "1h",
		"1h30m": "1h30m", "1h0m30s": "1h0m30s", "24h": "24h",
	} {
		interval, err := clusters.ParseInterval(text)
		if err != nil {
			t.Errorf("ParseInterval(%q) error = %v", text, err)
			continue
		}
		if got := clusters.FormatInterval(interval); got != want {
			t.Errorf("FormatInterval(ParseInterval(%q)) = %q, want %q", text, got, want)
		}
	}
	for _, text := range []string{"", "1", "-1m", "500ms", "1.5s", "24h1s", "soon"} {
		if _, err := clusters.ParseInterval(text); !errors.Is(err, clusters.ErrInvalidInterval) {
			t.Errorf("ParseInterval(%q) error = %v, want ErrInvalidInterval", text, err)
		}
	}
}
