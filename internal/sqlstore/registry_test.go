package sqlstore

import (
	"path/filepath"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/hub/hubtest"
)

func TestRegistry(t *testing.T) {
	hubtest.Registry(t, func(t *testing.T) hub.Registry {
		registry, err := NewRegistry(t.Context(), openMigrated(t))
		if err != nil {
			t.Fatal(err)
		}
		return registry
	})
}

// A new hub process finds the clusters and their last-seen time, but no connections.
func TestRegistryAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")
	start := func() *Registry {
		db, err := OpenSQLite(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		if err := Migrate(t.Context(), db); err != nil {
			t.Fatal(err)
		}
		registry, err := NewRegistry(t.Context(), db)
		if err != nil {
			t.Fatal(err)
		}
		return registry
	}

	first := start()
	cluster, err := first.Add(t.Context(), "prod")
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Connect(t.Context(), cluster.ID, "c1", func() {}); err != nil {
		t.Fatal(err)
	}
	before, err := first.Get(t.Context(), cluster.ID)
	if err != nil {
		t.Fatal(err)
	}

	second := start()
	after, err := second.Get(t.Context(), cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Name != "prod" || after.Connected || !after.LastSeen.Equal(before.LastSeen) {
		t.Errorf("after restart = %+v, want prod, not connected, last seen %v", after, before.LastSeen)
	}
	// The connection of the first process is gone, so its late Disconnect changes nothing.
	if err := second.Connect(t.Context(), cluster.ID, "c2", func() {}); err != nil {
		t.Fatal(err)
	}
	if err := second.Disconnect(t.Context(), cluster.ID, "c1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := second.Get(t.Context(), cluster.ID); !got.Connected {
		t.Error("a Disconnect of an old connection disconnected the cluster")
	}
}
