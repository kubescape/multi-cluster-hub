package hubtest

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

// Ingester runs the contract tests. The ingester must hash objects with Checksum.
func Ingester(t *testing.T, newIngester func(t *testing.T) hub.Ingester) {
	t.Run("put, get and stat", func(t *testing.T) {
		ingester, ctx := newIngester(t), t.Context()
		k := key("a", pods, "default", "web")
		want := object("web", "7", "v1")
		noError(t, ingester.Put(ctx, k, want))

		got, err := ingester.Get(ctx, k)
		noError(t, err)
		if mustChecksum(t, got) != mustChecksum(t, want) {
			t.Errorf("Get() = %s, want %s", got, want)
		}
		stat, err := ingester.Stat(ctx, k)
		noError(t, err)
		if stat.Key != k || stat.Checksum != mustChecksum(t, want) || stat.ResourceVersion != "7" || stat.SyncedAt.IsZero() {
			t.Errorf("Stat() = %+v", stat)
		}
	})

	t.Run("put rejects an object that is not JSON", func(t *testing.T) {
		ingester := newIngester(t)
		if err := ingester.Put(t.Context(), key("a", pods, "default", "web"), []byte("not json")); err == nil {
			t.Error("Put() error = nil")
		}
	})

	t.Run("missing object", func(t *testing.T) {
		ingester, ctx := newIngester(t), t.Context()
		k := key("a", pods, "default", "web")
		if _, err := ingester.Get(ctx, k); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Get() error = %v, want ErrNotFound", err)
		}
		if _, err := ingester.Stat(ctx, k); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Stat() error = %v, want ErrNotFound", err)
		}
		if err := ingester.Patch(ctx, k, "sum", []byte(`{}`)); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Patch() error = %v, want ErrNotFound", err)
		}
		noError(t, ingester.Delete(ctx, k))
	})

	t.Run("patch", func(t *testing.T) {
		ingester, ctx := newIngester(t), t.Context()
		k := key("a", pods, "default", "web")
		before, after := object("web", "1", "v1"), object("web", "2", "v2")
		patch := []byte(`{"data":{"k":"v2"},"metadata":{"resourceVersion":"2"}}`)
		noError(t, ingester.Put(ctx, k, before))

		if err := ingester.Patch(ctx, k, "wrong", patch); !errors.Is(err, hub.ErrChecksumMismatch) {
			t.Errorf("Patch() with a wrong checksum error = %v, want ErrChecksumMismatch", err)
		}
		stat, err := ingester.Stat(ctx, k)
		noError(t, err)
		if stat.Checksum != mustChecksum(t, before) {
			t.Error("a patch with a wrong checksum changed the object")
		}

		noError(t, ingester.Patch(ctx, k, mustChecksum(t, after), patch))
		got, err := ingester.Get(ctx, k)
		noError(t, err)
		if mustChecksum(t, got) != mustChecksum(t, after) {
			t.Errorf("Get() after patch = %s, want %s", got, after)
		}
		stat, err = ingester.Stat(ctx, k)
		noError(t, err)
		if stat.Checksum != mustChecksum(t, after) || stat.ResourceVersion != "2" {
			t.Errorf("Stat() after patch = %+v", stat)
		}
	})

	t.Run("delete", func(t *testing.T) {
		ingester, ctx := newIngester(t), t.Context()
		k := key("a", pods, "default", "web")
		noError(t, ingester.Put(ctx, k, object("web", "1", "v1")))
		noError(t, ingester.Delete(ctx, k))
		if _, err := ingester.Get(ctx, k); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Get() after delete error = %v, want ErrNotFound", err)
		}
	})

	t.Run("list, counts and purge are per cluster", func(t *testing.T) {
		ingester, ctx := newIngester(t), t.Context()
		inB := key("b", pods, "default", "other")
		for _, k := range []hub.ObjectKey{
			key("a", pods, "prod", "api"),
			key("a", pods, "default", "web"),
			key("a", nodes, "", "node-1"),
			inB,
		} {
			noError(t, ingester.Put(ctx, k, object(k.Name, "1", "v1")))
		}

		got, err := ingester.List(ctx, "a", pods)
		noError(t, err)
		if want := []string{"default/web", "prod/api"}; !slices.Equal(names(got), want) {
			t.Errorf("List(a, pods) = %v, want %v", names(got), want)
		}
		counts, err := ingester.Counts(ctx, "a")
		noError(t, err)
		if want := map[hub.Kind]int{pods: 2, nodes: 1}; !reflect.DeepEqual(counts, want) {
			t.Errorf("Counts(a) = %v, want %v", counts, want)
		}

		noError(t, ingester.Purge(ctx, "a"))
		counts, err = ingester.Counts(ctx, "a")
		noError(t, err)
		if len(counts) != 0 {
			t.Errorf("Counts(a) after purge = %v, want empty", counts)
		}
		if _, err := ingester.Get(ctx, inB); err != nil {
			t.Errorf("Get(b) after purging a: %v", err)
		}
	})
}
