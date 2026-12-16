package sqlstore_test

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/hub/hubtest"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/sqlstoretest"
)

func TestRegistry(t *testing.T) {
	sqlstoretest.Run(t, func(t *testing.T, kind sqlstoretest.Kind) {
		hubtest.Registry(t, func(t *testing.T) hub.Registry {
			return sqlstore.NewRegistry(sqlstoretest.Migrated(t, kind), time.Minute)
		})
	})
}

// processes returns a function that starts a hub process's registry on one shared database.
func processes(t *testing.T, kind sqlstoretest.Kind, idle time.Duration) func() *sqlstore.Registry {
	t.Helper()
	open := kind.New(t)
	if err := sqlstore.Migrate(t.Context(), open(t)); err != nil {
		t.Fatal(err)
	}
	return func() *sqlstore.Registry { return sqlstore.NewRegistry(open(t), idle) }
}

func connected(t *testing.T, registry *sqlstore.Registry, id hub.ClusterID) bool {
	t.Helper()
	cluster, err := registry.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return cluster.Connected
}

// A hub process that starts does not disconnect the clusters of another one.
func TestRegistryStartKeepsOtherConnections(t *testing.T) {
	sqlstoretest.Run(t, func(t *testing.T, kind sqlstoretest.Kind) {
		start := processes(t, kind, time.Minute)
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
		if after.Name != "prod" || !after.Connected || !after.LastSeen.Equal(before.LastSeen) {
			t.Errorf("seen by a new process = %+v, want prod, connected, last seen %v", after, before.LastSeen)
		}
		if !connected(t, first, cluster.ID) {
			t.Error("the start of another process disconnected the cluster")
		}
	})
}

// A cluster whose holder stopped hearing from it, as when that process died, shows as disconnected.
func TestRegistrySilentClusterIsDisconnected(t *testing.T) {
	sqlstoretest.Run(t, func(t *testing.T, kind sqlstoretest.Kind) {
		const idle = 300 * time.Millisecond
		start := processes(t, kind, idle)
		holder, other := start(), start()
		cluster, err := holder.Add(t.Context(), "prod")
		if err != nil {
			t.Fatal(err)
		}
		if err := holder.Connect(t.Context(), cluster.ID, "c1", func() {}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(idle / 2)
		if err := holder.Touch(t.Context(), cluster.ID); err != nil {
			t.Fatal(err)
		}
		time.Sleep(idle / 2)
		if !connected(t, other, cluster.ID) {
			t.Fatal("a cluster heard from within the idle time shows as disconnected")
		}

		time.Sleep(idle)
		if connected(t, other, cluster.ID) {
			t.Error("a cluster not heard from for the idle time still shows as connected")
		}
		// A later sign of life connects it again: the connection never ended.
		if err := holder.Touch(t.Context(), cluster.ID); err != nil {
			t.Fatal(err)
		}
		if !connected(t, other, cluster.ID) {
			t.Error("a cluster heard from again shows as disconnected")
		}
	})
}

// The process that holds a connection closes it at its next Touch once another
// process removed the cluster or replaced the connection.
func TestRegistryChangesReachTheHolder(t *testing.T) {
	sqlstoretest.Run(t, func(t *testing.T, kind sqlstoretest.Kind) {
		start := processes(t, kind, time.Minute)
		holder, other := start(), start()

		removed, err := holder.Add(t.Context(), "removed")
		if err != nil {
			t.Fatal(err)
		}
		var removedClosed atomic.Int32
		if err := holder.Connect(t.Context(), removed.ID, "c1", func() { removedClosed.Add(1) }); err != nil {
			t.Fatal(err)
		}
		if err := other.Remove(t.Context(), removed.ID); err != nil {
			t.Fatal(err)
		}
		if err := holder.Touch(t.Context(), removed.ID); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Touch() of a cluster another process removed: error = %v, want ErrNotFound", err)
		}
		if got := removedClosed.Load(); got != 1 {
			t.Errorf("the removal closed the connection %d times, want 1", got)
		}

		replaced, err := holder.Add(t.Context(), "replaced")
		if err != nil {
			t.Fatal(err)
		}
		var replacedClosed, newClosed atomic.Int32
		if err := holder.Connect(t.Context(), replaced.ID, "c2", func() { replacedClosed.Add(1) }); err != nil {
			t.Fatal(err)
		}
		if err := other.Connect(t.Context(), replaced.ID, "c3", func() { newClosed.Add(1) }); err != nil {
			t.Fatal(err)
		}
		if err := holder.Touch(t.Context(), replaced.ID); err != nil {
			t.Fatal(err)
		}
		if replacedClosed.Load() != 1 || newClosed.Load() != 0 {
			t.Errorf("closed the replaced connection %d times and the new one %d times, want 1 and 0", replacedClosed.Load(), newClosed.Load())
		}
		// The end of the replaced connection changes nothing.
		if err := holder.Disconnect(t.Context(), replaced.ID, "c2"); err != nil {
			t.Fatal(err)
		}
		if !connected(t, other, replaced.ID) {
			t.Error("the end of the replaced connection disconnected the cluster")
		}
		if err := holder.Touch(t.Context(), replaced.ID); err != nil {
			t.Fatal(err)
		}
		if replacedClosed.Load() != 1 {
			t.Errorf("a later Touch closed the replaced connection again: %d times", replacedClosed.Load())
		}
	})
}
