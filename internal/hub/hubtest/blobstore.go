package hubtest

import (
	"errors"
	"slices"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

func BlobStore(t *testing.T, newStore func(t *testing.T) hub.BlobStore) {
	t.Run("get returns what put stored", func(t *testing.T) {
		store, ctx := newStore(t), t.Context()
		k := key("a", pods, "default", "web")
		input := object("web", "1", "v1")
		want := slices.Clone(input)
		noError(t, store.Put(ctx, k, input))
		input[0] = 'X'

		got, err := store.Get(ctx, k)
		noError(t, err)
		if !slices.Equal(got, want) {
			t.Errorf("Get() = %s, want %s", got, want)
		}

		noError(t, store.Put(ctx, k, object("web", "2", "v2")))
		got, err = store.Get(ctx, k)
		noError(t, err)
		if want := object("web", "2", "v2"); !slices.Equal(got, want) {
			t.Errorf("Get() after overwrite = %s, want %s", got, want)
		}
	})

	t.Run("get of a missing object", func(t *testing.T) {
		store := newStore(t)
		if _, err := store.Get(t.Context(), key("a", pods, "default", "web")); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Get() error = %v, want ErrNotFound", err)
		}
	})

	t.Run("delete", func(t *testing.T) {
		store, ctx := newStore(t), t.Context()
		k := key("a", pods, "default", "web")
		noError(t, store.Put(ctx, k, object("web", "1", "v1")))
		noError(t, store.Delete(ctx, k))
		if _, err := store.Get(ctx, k); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Get() after delete error = %v, want ErrNotFound", err)
		}
		noError(t, store.Delete(ctx, k))
	})

	t.Run("list and purge are per cluster", func(t *testing.T) {
		store, ctx := newStore(t), t.Context()
		inA := []hub.ObjectKey{key("a", pods, "default", "web"), key("a", nodes, "", "node-1")}
		inB := key("b", pods, "default", "web")
		for _, k := range append(slices.Clone(inA), inB) {
			noError(t, store.Put(ctx, k, object(k.Name, "1", "v1")))
		}

		got, err := store.List(ctx, "a")
		noError(t, err)
		if !slices.Equal(sortKeys(got), sortKeys(inA)) {
			t.Errorf("List(a) = %v, want %v", got, inA)
		}

		noError(t, store.Purge(ctx, "a"))
		if got, err := store.List(ctx, "a"); err != nil || len(got) != 0 {
			t.Errorf("List(a) after purge = %v, %v, want empty", got, err)
		}
		if _, err := store.Get(ctx, inB); err != nil {
			t.Errorf("Get(b) after purging a: %v", err)
		}
	})
}
