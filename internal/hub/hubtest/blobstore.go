package hubtest

import (
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

func BlobStore(t *testing.T, newStore func(t *testing.T) hub.BlobStore) {
	t.Run("every put makes a new blob", func(t *testing.T) {
		store, ctx := newStore(t), t.Context()
		k := key("a", pods, "default", "web")
		input := object("web", "1", "v1")
		first := slices.Clone(input)
		firstID, err := store.Put(ctx, k, input)
		noError(t, err)
		input[0] = 'X'
		second := object("web", "2", "v2")
		secondID, err := store.Put(ctx, k, second)
		noError(t, err)
		if firstID == "" || firstID == secondID {
			t.Fatalf("Put() returned the blob IDs %q and %q, want two different ones", firstID, secondID)
		}

		for id, want := range map[string][]byte{firstID: first, secondID: second} {
			got, err := store.Get(ctx, k, id)
			noError(t, err)
			if !slices.Equal(got, want) {
				t.Errorf("Get(%s) = %s, want %s", id, got, want)
			}
		}
	})

	t.Run("get of a missing blob", func(t *testing.T) {
		store, ctx := newStore(t), t.Context()
		k := key("a", pods, "default", "web")
		if _, err := store.Get(ctx, k, "missing"); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Get() of an object without blobs: error = %v, want ErrNotFound", err)
		}
		_, err := store.Put(ctx, k, object("web", "1", "v1"))
		noError(t, err)
		if _, err := store.Get(ctx, k, "missing"); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Get() of another blob ID: error = %v, want ErrNotFound", err)
		}
	})

	t.Run("delete removes one blob", func(t *testing.T) {
		store, ctx := newStore(t), t.Context()
		k := key("a", pods, "default", "web")
		gone, err := store.Put(ctx, k, object("web", "1", "v1"))
		noError(t, err)
		kept, err := store.Put(ctx, k, object("web", "2", "v2"))
		noError(t, err)

		noError(t, store.Delete(ctx, k, gone))
		if _, err := store.Get(ctx, k, gone); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Get() after delete error = %v, want ErrNotFound", err)
		}
		if _, err := store.Get(ctx, k, kept); err != nil {
			t.Errorf("Get() of the other blob after delete: %v", err)
		}
		noError(t, store.Delete(ctx, k, gone))
	})

	t.Run("list and purge are per cluster", func(t *testing.T) {
		store, ctx := newStore(t), t.Context()
		type blob struct {
			key hub.ObjectKey
			id  string
		}
		want := map[blob]bool{}
		for _, k := range []hub.ObjectKey{key("a", pods, "default", "web"), key("a", pods, "default", "web"), key("a", nodes, "", "node-1")} {
			id, err := store.Put(ctx, k, object(k.Name, "1", "v1"))
			noError(t, err)
			want[blob{k, id}] = true
		}
		inB := key("b", pods, "default", "web")
		inBID, err := store.Put(ctx, inB, object("web", "1", "v1"))
		noError(t, err)

		listed, err := store.List(ctx, "a")
		noError(t, err)
		got := map[blob]bool{}
		for _, b := range listed {
			got[blob{b.Key, b.ID}] = true
			if age := time.Since(b.StoredAt); age < -time.Hour || age > time.Hour {
				t.Errorf("List(a) says %s was stored at %s, want about now", b.ID, b.StoredAt)
			}
		}
		if len(listed) != len(want) || !maps.Equal(got, want) {
			t.Errorf("List(a) = %v, want the blobs %v", listed, want)
		}

		noError(t, store.Purge(ctx, "a"))
		if got, err := store.List(ctx, "a"); err != nil || len(got) != 0 {
			t.Errorf("List(a) after purge = %v, %v, want empty", got, err)
		}
		if _, err := store.Get(ctx, inB, inBID); err != nil {
			t.Errorf("Get(b) after purging a: %v", err)
		}
	})
}
