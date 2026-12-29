package hubtest

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

func catalogue(version, url string) hub.Catalogue {
	return hub.Catalogue{
		Version: version, URL: url, LoadedAt: time.UnixMilli(1767000000000).UTC(),
		Data: fmt.Appendf(nil, `{"version":%q}`, version),
	}
}

func CatalogueStore(t *testing.T, newStore func(t *testing.T) hub.CatalogueStore) {
	latest := "https://example.com/releases/latest/download"
	pinned := "https://example.com/releases/download/v2.0.1"

	t.Run("empty", func(t *testing.T) {
		store, ctx := newStore(t), t.Context()
		if generation, err := store.Generation(ctx); err != nil || generation != 0 {
			t.Errorf("Generation() of an empty store = %d, %v; want 0", generation, err)
		}
		if _, err := store.Get(ctx); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Get() of an empty store error = %v, want ErrNotFound", err)
		}
	})

	t.Run("put replaces what differs", func(t *testing.T) {
		store := newStore(t)
		first := catalogue("regolibrary/v2.0.1", latest)
		putting(t, store, first, true)
		want := first
		want.Generation = 1
		stored(t, store, want)

		again := first
		again.LoadedAt = first.LoadedAt.Add(time.Hour)
		putting(t, store, again, false)
		stored(t, store, want)

		for i, next := range []hub.Catalogue{
			catalogue("regolibrary/v2.0.2", latest),
			catalogue("regolibrary/v2.0.2", pinned),
			catalogue("regolibrary/v2.0.1", latest),
		} {
			putting(t, store, next, true)
			next.Generation = int64(i + 2)
			stored(t, store, next)
		}
	})

	t.Run("concurrent puts of the same catalogue replace it once", func(t *testing.T) {
		store, ctx := newStore(t), t.Context()
		same := catalogue("regolibrary/v2.0.1", latest)
		var wg sync.WaitGroup
		replaced := make(chan bool, 8)
		for range 8 {
			wg.Go(func() {
				changed, err := store.Put(ctx, same)
				if err != nil {
					t.Error(err)
				}
				replaced <- changed
			})
		}
		wg.Wait()
		close(replaced)
		count := 0
		for changed := range replaced {
			if changed {
				count++
			}
		}
		if count != 1 {
			t.Errorf("%d of 8 puts replaced the catalogue, want 1", count)
		}
		same.Generation = 1
		stored(t, store, same)
	})

	t.Run("concurrent puts of different catalogues leave one whole", func(t *testing.T) {
		store, ctx := newStore(t), t.Context()
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				if _, err := store.Put(ctx, catalogue(fmt.Sprintf("regolibrary/v2.0.%d", i%2), latest)); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		got, err := store.Get(ctx)
		noError(t, err)
		if want := catalogue(got.Version, latest); string(got.Data) != string(want.Data) || got.URL != latest {
			t.Errorf("Get() = %+v; want the data of its own version", got)
		}
		if generation, err := store.Generation(ctx); err != nil || generation != got.Generation || generation < 1 {
			t.Errorf("Generation() = %d, %v; want %d", generation, err, got.Generation)
		}
	})
}

func putting(t *testing.T, store hub.CatalogueStore, c hub.Catalogue, wantReplaced bool) {
	t.Helper()
	replaced, err := store.Put(t.Context(), c)
	if err != nil || replaced != wantReplaced {
		t.Fatalf("Put(%s from %s) = %v, %v; want %v", c.Version, c.URL, replaced, err, wantReplaced)
	}
}

func stored(t *testing.T, store hub.CatalogueStore, want hub.Catalogue) {
	t.Helper()
	got, err := store.Get(t.Context())
	if err != nil || got.Version != want.Version || got.URL != want.URL || !got.LoadedAt.Equal(want.LoadedAt) ||
		got.Generation != want.Generation || string(got.Data) != string(want.Data) {
		t.Fatalf("Get() = %+v, %v; want %+v", got, err, want)
	}
	if generation, err := store.Generation(t.Context()); err != nil || generation != want.Generation {
		t.Fatalf("Generation() = %d, %v; want %d", generation, err, want.Generation)
	}
}
