package hubtest

import (
	"errors"
	"testing"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

func Registry(t *testing.T, newRegistry func(t *testing.T) hub.Registry) {
	get := func(t *testing.T, registry hub.Registry, id hub.ClusterID) hub.Cluster {
		t.Helper()
		cluster, err := registry.Get(t.Context(), id)
		noError(t, err)
		return cluster
	}

	t.Run("add, get and list", func(t *testing.T) {
		registry, ctx := newRegistry(t), t.Context()
		prod, err := registry.Add(ctx, "prod")
		noError(t, err)
		dev, err := registry.Add(ctx, "dev")
		noError(t, err)
		if prod.ID == "" || prod.ID == dev.ID || prod.Name != "prod" || prod.Connected || !prod.LastSeen.IsZero() {
			t.Errorf("Add() = %+v", prod)
		}
		if _, err := registry.Add(ctx, "prod"); !errors.Is(err, hub.ErrAlreadyExists) {
			t.Errorf("Add() of a taken name error = %v, want ErrAlreadyExists", err)
		}

		if got := get(t, registry, prod.ID); got.ID != prod.ID || got.Name != "prod" {
			t.Errorf("Get() = %+v, want %+v", got, prod)
		}
		list, err := registry.List(ctx)
		noError(t, err)
		if len(list) != 2 || list[0].Name != "dev" || list[1].Name != "prod" {
			t.Errorf("List() = %+v, want dev then prod", list)
		}
	})

	t.Run("unknown cluster", func(t *testing.T) {
		registry, ctx := newRegistry(t), t.Context()
		if _, err := registry.Get(ctx, "unknown"); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Get() error = %v, want ErrNotFound", err)
		}
		if err := registry.Connect(ctx, "unknown", "c1", func() {}); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Connect() error = %v, want ErrNotFound", err)
		}
		if err := registry.Touch(ctx, "unknown"); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Touch() error = %v, want ErrNotFound", err)
		}
		if err := registry.Remove(ctx, "unknown"); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Remove() error = %v, want ErrNotFound", err)
		}
		interval := time.Minute
		if err := registry.SetPassInterval(ctx, "unknown", &interval); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("SetPassInterval() error = %v, want ErrNotFound", err)
		}
		noError(t, registry.Disconnect(ctx, "unknown", "c1"))
	})

	t.Run("connect, touch and disconnect", func(t *testing.T) {
		registry, ctx := newRegistry(t), t.Context()
		cluster, err := registry.Add(ctx, "prod")
		noError(t, err)

		noError(t, registry.Connect(ctx, cluster.ID, "c1", func() {}))
		connected := get(t, registry, cluster.ID)
		if !connected.Connected || connected.LastSeen.IsZero() {
			t.Errorf("after Connect() = %+v", connected)
		}

		noError(t, registry.Touch(ctx, cluster.ID))
		if touched := get(t, registry, cluster.ID); touched.LastSeen.Before(connected.LastSeen) {
			t.Errorf("Touch() moved LastSeen back: %v then %v", connected.LastSeen, touched.LastSeen)
		}

		noError(t, registry.Disconnect(ctx, cluster.ID, "c1"))
		if got := get(t, registry, cluster.ID); got.Connected || got.LastSeen.IsZero() {
			t.Errorf("after Disconnect() = %+v", got)
		}
	})

	t.Run("a newer connection replaces the older one", func(t *testing.T) {
		registry, ctx := newRegistry(t), t.Context()
		cluster, err := registry.Add(ctx, "prod")
		noError(t, err)
		var closedFirst, closedSecond int
		noError(t, registry.Connect(ctx, cluster.ID, "c1", func() { closedFirst++ }))
		noError(t, registry.Connect(ctx, cluster.ID, "c2", func() { closedSecond++ }))
		if closedFirst != 1 || closedSecond != 0 {
			t.Errorf("closed first %d times and second %d times, want 1 and 0", closedFirst, closedSecond)
		}

		noError(t, registry.Disconnect(ctx, cluster.ID, "c1"))
		if !get(t, registry, cluster.ID).Connected {
			t.Error("the end of the replaced connection disconnected the cluster")
		}
	})

	t.Run("pass interval", func(t *testing.T) {
		registry, ctx := newRegistry(t), t.Context()
		prod, err := registry.Add(ctx, "prod")
		noError(t, err)
		dev, err := registry.Add(ctx, "dev")
		noError(t, err)
		if got := get(t, registry, prod.ID).PassInterval; prod.PassInterval != nil || got != nil {
			t.Errorf("a new cluster has an interval: Add() %v, Get() %v", prod.PassInterval, got)
		}

		for _, want := range []time.Duration{90 * time.Second, 0} {
			noError(t, registry.SetPassInterval(ctx, prod.ID, &want))
			if got := get(t, registry, prod.ID).PassInterval; got == nil || *got != want {
				t.Errorf("after SetPassInterval(%v) the interval is %v", want, got)
			}
		}
		list, err := registry.List(ctx)
		noError(t, err)
		if list[0].ID != dev.ID || list[0].PassInterval != nil || list[1].PassInterval == nil || *list[1].PassInterval != 0 {
			t.Errorf("List() = %+v, want dev without an interval and prod with 0", list)
		}

		noError(t, registry.SetPassInterval(ctx, prod.ID, nil))
		if got := get(t, registry, prod.ID).PassInterval; got != nil {
			t.Errorf("after clearing, the interval is %v", *got)
		}
	})

	t.Run("remove", func(t *testing.T) {
		registry, ctx := newRegistry(t), t.Context()
		cluster, err := registry.Add(ctx, "prod")
		noError(t, err)
		var closed int
		noError(t, registry.Connect(ctx, cluster.ID, "c1", func() { closed++ }))

		noError(t, registry.Remove(ctx, cluster.ID))
		if closed != 1 {
			t.Errorf("Remove() closed the connection %d times, want 1", closed)
		}
		if _, err := registry.Get(ctx, cluster.ID); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Get() after remove error = %v, want ErrNotFound", err)
		}
		if _, err := registry.Add(ctx, "prod"); err != nil {
			t.Errorf("Add() of a removed cluster's name: %v", err)
		}
	})
}
