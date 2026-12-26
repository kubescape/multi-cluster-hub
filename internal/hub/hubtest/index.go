package hubtest

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

var syncedAt = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func meta(k hub.ObjectKey, checksum, resourceVersion string) hub.ObjectMeta {
	return hub.ObjectMeta{Key: k, Checksum: checksum, ResourceVersion: resourceVersion, SyncedAt: syncedAt, BlobID: "blob-" + checksum}
}

func sameMeta(a, b hub.ObjectMeta) bool {
	return a.Key == b.Key && a.Checksum == b.Checksum && a.ResourceVersion == b.ResourceVersion && a.SyncedAt.Equal(b.SyncedAt) && a.BlobID == b.BlobID
}

func names(metas []hub.ObjectMeta) []string {
	result := make([]string, len(metas))
	for i, m := range metas {
		result[i] = m.Key.Namespace + "/" + m.Key.Name
	}
	return result
}

func rowNames(t *testing.T, index hub.Index, cluster hub.ClusterID, table string) []string {
	t.Helper()
	rows, err := index.Rows(t.Context(), cluster, table)
	noError(t, err)
	result := make([]string, len(rows))
	for i, row := range rows {
		if row.Table != table {
			t.Errorf("Rows(%q) returned a row of table %q", table, row.Table)
		}
		result[i], _ = row.Values["label"].(string)
	}
	slices.Sort(result)
	return result
}

func Index(t *testing.T, newIndex func(t *testing.T) hub.Index) {
	t.Run("upsert and get", func(t *testing.T) {
		index, ctx := newIndex(t), t.Context()
		k := key("a", pods, "default", "web")
		if _, err := index.Get(ctx, k); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Get() error = %v, want ErrNotFound", err)
		}
		for _, want := range []hub.ObjectMeta{meta(k, "sum-1", "1"), meta(k, "sum-2", "2")} {
			noError(t, index.Upsert(ctx, want, nil))
			got, err := index.Get(ctx, k)
			noError(t, err)
			if !sameMeta(got, want) {
				t.Errorf("Get() = %+v, want %+v", got, want)
			}
		}
	})

	t.Run("list and counts", func(t *testing.T) {
		index, ctx := newIndex(t), t.Context()
		for _, k := range []hub.ObjectKey{
			key("a", pods, "prod", "api"),
			key("a", pods, "default", "web"),
			key("a", pods, "default", "db"),
			key("a", nodes, "", "node-1"),
			key("b", pods, "default", "other"),
		} {
			noError(t, index.Upsert(ctx, meta(k, "sum", "1"), nil))
		}

		got, err := index.List(ctx, "a", pods)
		noError(t, err)
		if want := []string{"default/db", "default/web", "prod/api"}; !slices.Equal(names(got), want) {
			t.Errorf("List(a, pods) = %v, want %v", names(got), want)
		}

		counts, err := index.Counts(ctx, "a")
		noError(t, err)
		if want := map[hub.Kind]int{pods: 3, nodes: 1}; !reflect.DeepEqual(counts, want) {
			t.Errorf("Counts(a) = %v, want %v", counts, want)
		}
	})

	t.Run("newest sync", func(t *testing.T) {
		index, ctx := newIndex(t), t.Context()
		newest := func(cluster hub.ClusterID) time.Time {
			t.Helper()
			got, err := index.NewestSync(ctx, cluster)
			noError(t, err)
			return got
		}
		if got := newest("a"); !got.IsZero() {
			t.Errorf("NewestSync(a) without objects = %v, want the zero time", got)
		}

		web, db := key("a", pods, "default", "web"), key("a", pods, "default", "db")
		for k, age := range map[hub.ObjectKey]time.Duration{
			web: time.Hour, db: 2 * time.Hour, key("b", pods, "default", "other"): 0,
		} {
			m := meta(k, "sum", "1")
			m.SyncedAt = syncedAt.Add(-age)
			noError(t, index.Upsert(ctx, m, nil))
		}
		if got, want := newest("a"), syncedAt.Add(-time.Hour); !got.Equal(want) {
			t.Errorf("NewestSync(a) = %v, want %v", got, want)
		}

		noError(t, index.Delete(ctx, web))
		if got, want := newest("a"), syncedAt.Add(-2*time.Hour); !got.Equal(want) {
			t.Errorf("NewestSync(a) after a delete = %v, want %v", got, want)
		}
	})

	t.Run("rows follow their object", func(t *testing.T) {
		index, ctx := newIndex(t), t.Context()
		web, db, other := key("a", pods, "default", "web"), key("a", pods, "default", "db"), key("b", pods, "default", "web")
		row := func(table, label string) hub.Row {
			return hub.Row{Table: table, Values: map[string]any{"label": label, "count": int64(3)}}
		}
		noError(t, index.Upsert(ctx, meta(web, "sum", "1"), []hub.Row{row("t1", "web"), row("t2", "web")}))
		noError(t, index.Upsert(ctx, meta(db, "sum", "1"), []hub.Row{row("t1", "db")}))
		noError(t, index.Upsert(ctx, meta(other, "sum", "1"), []hub.Row{row("t1", "other")}))

		if got, want := rowNames(t, index, "a", "t1"), []string{"db", "web"}; !slices.Equal(got, want) {
			t.Errorf("Rows(a, t1) = %v, want %v", got, want)
		}
		rows, err := index.Rows(ctx, "a", "t2")
		noError(t, err)
		want := row("t2", "web")
		want.Key = web
		if len(rows) != 1 || !reflect.DeepEqual(rows[0], want) {
			t.Errorf("Rows(a, t2) = %v, want %v with the key of its object", rows, want)
		}

		noError(t, index.Upsert(ctx, meta(web, "sum", "2"), []hub.Row{row("t1", "web-2")}))
		if got, want := rowNames(t, index, "a", "t1"), []string{"db", "web-2"}; !slices.Equal(got, want) {
			t.Errorf("Rows(a, t1) after upsert = %v, want %v", got, want)
		}
		if got := rowNames(t, index, "a", "t2"); len(got) != 0 {
			t.Errorf("Rows(a, t2) after upsert = %v, want empty", got)
		}

		noError(t, index.Delete(ctx, db))
		if got, want := rowNames(t, index, "a", "t1"), []string{"web-2"}; !slices.Equal(got, want) {
			t.Errorf("Rows(a, t1) after delete = %v, want %v", got, want)
		}
	})

	t.Run("delete and purge", func(t *testing.T) {
		index, ctx := newIndex(t), t.Context()
		inA, inB := key("a", pods, "default", "web"), key("b", pods, "default", "web")
		rows := []hub.Row{{Table: "t1", Values: map[string]any{"label": "web"}}}
		noError(t, index.Upsert(ctx, meta(inA, "sum", "1"), rows))
		noError(t, index.Upsert(ctx, meta(inB, "sum", "1"), rows))

		noError(t, index.Delete(ctx, inA))
		if _, err := index.Get(ctx, inA); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Get() after delete error = %v, want ErrNotFound", err)
		}
		noError(t, index.Delete(ctx, inA))

		noError(t, index.Upsert(ctx, meta(inA, "sum", "1"), rows))
		noError(t, index.Purge(ctx, "a"))
		if _, err := index.Get(ctx, inA); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Get(a) after purge error = %v, want ErrNotFound", err)
		}
		if got := rowNames(t, index, "a", "t1"); len(got) != 0 {
			t.Errorf("Rows(a) after purge = %v, want empty", got)
		}
		if _, err := index.Get(ctx, inB); err != nil {
			t.Errorf("Get(b) after purging a: %v", err)
		}
		if got := rowNames(t, index, "b", "t1"); len(got) != 1 {
			t.Errorf("Rows(b) after purging a = %v, want one row", got)
		}
	})

	t.Run("query", func(t *testing.T) { indexQuery(t, newIndex) })
}
