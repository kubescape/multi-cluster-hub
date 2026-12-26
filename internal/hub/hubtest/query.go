package hubtest

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

func described(rows []hub.Row) []string {
	lines := make([]string, len(rows))
	for i, row := range rows {
		values := make([]string, 0, len(row.Values))
		for _, name := range slices.Sorted(maps.Keys(row.Values)) {
			values = append(values, fmt.Sprintf("%s=%v(%T)", name, row.Values[name], row.Values[name]))
		}
		key := row.Key
		lines[i] = strings.TrimSpace(fmt.Sprintf("%s %s %s %s/%s %s", row.Table, key.Cluster, key.Kind.Resource, key.Namespace, key.Name, strings.Join(values, " ")))
	}
	slices.Sort(lines)
	return lines
}

func indexQuery(t *testing.T, newIndex func(t *testing.T) hub.Index) {
	pod := func(cluster hub.ClusterID, name string) hub.ObjectKey {
		return key(cluster, pods, "default", name)
	}
	row := func(table, label string, count int64) hub.Row {
		return hub.Row{Table: table, Values: map[string]any{"label": label, "count": count}}
	}
	all := []hub.ClusterID{"a", "b", "c"}
	fill := func(t *testing.T) hub.Index {
		index := newIndex(t)
		for k, rows := range map[hub.ObjectKey][]hub.Row{
			pod("a", "web"):   {row("t1", "web", 3), row("t2", "prod", 0)},
			pod("a", "db"):    {row("t1", "db", 2), row("t2", "dev", 0)},
			pod("a", "api"):   {row("t1", "web", 5)},
			pod("b", "other"): {row("t1", "web", 7)},
			pod("b", "web"):   {row("t2", "prod", 0)},
			pod("c", "x"):     {row("t1", "db", 1)},
		} {
			noError(t, index.Upsert(t.Context(), hub.ObjectMeta{Key: k, Checksum: "sum", ResourceVersion: "1", BlobID: "blob"}, rows))
		}
		return index
	}
	query := func(t *testing.T, index hub.Index, q hub.RowQuery) []string {
		t.Helper()
		rows, err := index.Query(t.Context(), q)
		noError(t, err)
		return described(rows)
	}
	names := func(t *testing.T, index hub.Index, q hub.RowQuery) []string {
		t.Helper()
		rows, err := index.Query(t.Context(), q)
		noError(t, err)
		var result []string
		for _, row := range rows {
			if row.Table != q.Table {
				t.Errorf("Query(%s) returned a row of table %s", q.Table, row.Table)
			}
			result = append(result, string(row.Key.Cluster)+"/"+row.Key.Name)
		}
		slices.Sort(result)
		return result
	}

	t.Run("without conditions it returns what Rows returns", func(t *testing.T) {
		index := fill(t)
		var want []hub.Row
		for _, cluster := range []hub.ClusterID{"a", "c"} {
			rows, err := index.Rows(t.Context(), cluster, "t1")
			noError(t, err)
			want = append(want, rows...)
		}
		got := query(t, index, hub.RowQuery{Table: "t1", Clusters: []hub.ClusterID{"a", "c"}})
		if !slices.Equal(got, described(want)) {
			t.Errorf("Query(t1 of a and c) = %v, want %v", got, described(want))
		}
	})

	t.Run("filters", func(t *testing.T) {
		index := fill(t)
		for _, test := range []struct {
			name  string
			query hub.RowQuery
			want  []string
		}{
			{"no clusters", hub.RowQuery{Table: "t1"}, nil},
			{"clusters", hub.RowQuery{Table: "t1", Clusters: []hub.ClusterID{"b", "c"}}, []string{"b/other", "c/x"}},
			{"values", hub.RowQuery{Table: "t1", Clusters: []hub.ClusterID{"a", "b"},
				Where: []hub.Condition{{Column: "label", Values: []any{"web"}}}}, []string{"a/api", "a/web", "b/other"}},
			{"several conditions", hub.RowQuery{Table: "t1", Clusters: all, Where: []hub.Condition{
				{Column: "label", Values: []any{"web", "db"}}, {Column: "count", Values: []any{int64(2), int64(7)}}}}, []string{"a/db", "b/other"}},
			{"not", hub.RowQuery{Table: "t1", Clusters: all,
				Where: []hub.Condition{{Column: "label", Values: []any{"web"}, Not: true}}}, []string{"a/db", "c/x"}},
			{"no values", hub.RowQuery{Table: "t1", Clusters: all, Where: []hub.Condition{{Column: "label"}}}, nil},
			{"not no values", hub.RowQuery{Table: "t1", Clusters: []hub.ClusterID{"c"},
				Where: []hub.Condition{{Column: "label", Not: true}}}, []string{"c/x"}},
			// b/web has a t2 row of prod but no t1 row; a/web has both, in the same object.
			{"of the same object", hub.RowQuery{Table: "t1", Clusters: all, Of: &hub.RowQuery{Table: "t2",
				Where: []hub.Condition{{Column: "label", Values: []any{"prod"}}}}}, []string{"a/web"}},
		} {
			if got := names(t, index, test.query); !slices.Equal(got, test.want) {
				t.Errorf("%s: Query() = %v, want %v", test.name, got, test.want)
			}
		}
	})

	t.Run("adds up and lists distinct values per cluster", func(t *testing.T) {
		index := fill(t)
		grouped := func(table string, cluster hub.ClusterID, values map[string]any) string {
			return described([]hub.Row{{Table: table, Key: hub.ObjectKey{Cluster: cluster}, Values: values}})[0]
		}
		for _, test := range []struct {
			name  string
			query hub.RowQuery
			want  []string
		}{
			{"sum and count", hub.RowQuery{Table: "t1", Clusters: all, GroupBy: []string{"label"}, Sum: []string{"count"}, Count: "rows"}, []string{
				grouped("t1", "a", map[string]any{"label": "db", "count": int64(2), "rows": int64(1)}),
				grouped("t1", "a", map[string]any{"label": "web", "count": int64(8), "rows": int64(2)}),
				grouped("t1", "b", map[string]any{"label": "web", "count": int64(7), "rows": int64(1)}),
				grouped("t1", "c", map[string]any{"label": "db", "count": int64(1), "rows": int64(1)}),
			}},
			{"count per cluster", hub.RowQuery{Table: "t1", Clusters: []hub.ClusterID{"a", "c"}, Count: "rows"}, []string{
				grouped("t1", "a", map[string]any{"rows": int64(3)}),
				grouped("t1", "c", map[string]any{"rows": int64(1)}),
			}},
			{"distinct", hub.RowQuery{Table: "t2", Clusters: all, GroupBy: []string{"label"}}, []string{
				grouped("t2", "a", map[string]any{"label": "dev"}),
				grouped("t2", "a", map[string]any{"label": "prod"}),
				grouped("t2", "b", map[string]any{"label": "prod"}),
			}},
			{"filtered sum", hub.RowQuery{Table: "t1", Clusters: all,
				Where: []hub.Condition{{Column: "count", Values: []any{int64(2), int64(7)}, Not: true}},
				Of:    &hub.RowQuery{Table: "t2"}, Sum: []string{"count"}}, []string{
				grouped("t1", "a", map[string]any{"count": int64(3)}),
			}},
			{"nothing to add up", hub.RowQuery{Table: "t1", Clusters: []hub.ClusterID{"none"}, Sum: []string{"count"}}, nil},
		} {
			got := query(t, index, test.query)
			if want := slices.Sorted(slices.Values(test.want)); !slices.Equal(got, want) {
				t.Errorf("%s: Query() = %v, want %v", test.name, got, want)
			}
		}
	})

	t.Run("rejects", func(t *testing.T) {
		index := fill(t)
		for name, q := range map[string]hub.RowQuery{
			"a table that is not a row table": {Table: "objects", Clusters: all},
			"a key column as a value":         {Table: "t1", Clusters: all, Where: []hub.Condition{{Column: "name", Values: []any{"web"}}}},
			"a name that is not a column":     {Table: "t1", Clusters: all, GroupBy: []string{"label; DROP TABLE objects"}},
			"a grouped Of":                    {Table: "t1", Clusters: all, Of: &hub.RowQuery{Table: "t2", Count: "rows"}},
			"an Of with clusters":             {Table: "t1", Clusters: all, Of: &hub.RowQuery{Table: "t2", Clusters: all}},
			"an Of of another table":          {Table: "t1", Clusters: all, Of: &hub.RowQuery{Table: "objects"}},
		} {
			if _, err := index.Query(t.Context(), q); err == nil {
				t.Errorf("Query() with %s: error = nil", name)
			}
		}
	})
}
