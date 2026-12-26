package sqlstore

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

func grouped(query hub.RowQuery) bool {
	return len(query.GroupBy) > 0 || len(query.Sum) > 0 || query.Count != ""
}

func (x *Index) Query(ctx context.Context, query hub.RowQuery) ([]hub.Row, error) {
	var args []any
	where, err := x.where(query, "t", 0, &args)
	if err != nil {
		return nil, err
	}
	if !grouped(query) {
		return x.scan(ctx, query.Table, `SELECT t.* FROM `+query.Table+` t WHERE `+where, args)
	}
	group := []string{"t.cluster_id"}
	columns := []string{"t.cluster_id AS cluster_id"}
	for _, column := range query.GroupBy {
		if err := checkValueName(column); err != nil {
			return nil, err
		}
		group = append(group, "t."+column)
		columns = append(columns, "t."+column+" AS "+column)
	}
	for _, column := range query.Sum {
		if err := checkValueName(column); err != nil {
			return nil, err
		}
		// Postgres adds up BIGINT as NUMERIC.
		columns = append(columns, `CAST(SUM(t.`+column+`) AS BIGINT) AS `+column)
	}
	if query.Count != "" {
		if err := checkValueName(query.Count); err != nil {
			return nil, err
		}
		columns = append(columns, `COUNT(*) AS "`+query.Count+`"`)
	}
	return x.scan(ctx, query.Table, `SELECT `+strings.Join(columns, ", ")+` FROM `+query.Table+` t WHERE `+where+
		` GROUP BY `+strings.Join(group, ", "), args)
}

// checkValueName guards the names that go into a statement as text.
func checkValueName(column string) error {
	if !identifier.MatchString(column) || isKeyColumn[column] {
		return fmt.Errorf("%q cannot be a value name", column)
	}
	return nil
}

func (x *Index) where(query hub.RowQuery, alias string, depth int, args *[]any) (string, error) {
	if !slices.Contains(x.rowTables, query.Table) {
		return "", fmt.Errorf("%q is not a row table", query.Table)
	}
	in := func(column string, values []any) string {
		placeholders := make([]string, len(values))
		for i, value := range values {
			*args = append(*args, value)
			placeholders[i] = "$" + strconv.Itoa(len(*args))
		}
		return alias + "." + column + " IN (" + strings.Join(placeholders, ", ") + ")"
	}
	clusters := make([]any, len(query.Clusters))
	for i, cluster := range query.Clusters {
		clusters[i] = string(cluster)
	}
	terms := []string{"1 = 0"}
	switch {
	case depth > 0:
		// Of matches the whole key, the cluster included.
		terms = []string{"1 = 1"}
	case len(clusters) > 0:
		terms = []string{in("cluster_id", clusters)}
	}
	for _, condition := range query.Where {
		if err := checkValueName(condition.Column); err != nil {
			return "", err
		}
		switch {
		case len(condition.Values) == 0 && condition.Not:
		case len(condition.Values) == 0:
			terms = append(terms, "1 = 0")
		case condition.Not:
			terms = append(terms, "NOT "+in(condition.Column, condition.Values))
		default:
			terms = append(terms, in(condition.Column, condition.Values))
		}
	}
	if of := query.Of; of != nil {
		if grouped(*of) || len(of.Clusters) > 0 {
			return "", fmt.Errorf("the rows of %s that Of selects can have neither clusters nor groups", of.Table)
		}
		inner := "o" + strconv.Itoa(depth)
		where, err := x.where(*of, inner, depth+1, args)
		if err != nil {
			return "", err
		}
		same := make([]string, 0, len(isKeyColumn))
		for _, column := range strings.Split(keyColumns, ", ") {
			same = append(same, inner+"."+column+" = "+alias+"."+column)
		}
		terms = append(terms, `EXISTS (SELECT 1 FROM `+of.Table+` `+inner+` WHERE `+strings.Join(same, " AND ")+` AND `+where+`)`)
	}
	return strings.Join(terms, " AND "), nil
}

func (x *Index) scan(ctx context.Context, table, query string, args []any) ([]hub.Row, error) {
	rows, err := x.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.ColumnTypes()
	if err != nil {
		return nil, err
	}
	values := make([]any, len(columns))
	targets := make([]any, len(columns))
	for i := range values {
		targets[i] = &values[i]
	}
	var result []hub.Row
	for rows.Next() {
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		row := hub.Row{Table: table, Values: map[string]any{}}
		for i, column := range columns {
			name := column.Name()
			if isKeyColumn[name] {
				text, _ := values[i].(string)
				switch name {
				case "cluster_id":
					row.Key.Cluster = hub.ClusterID(text)
				case "api_group":
					row.Key.Kind.Group = text
				case "api_version":
					row.Key.Kind.Version = text
				case "resource":
					row.Key.Kind.Resource = text
				case "namespace":
					row.Key.Namespace = text
				case "name":
					row.Key.Name = text
				}
				continue
			}
			if values[i] != nil {
				row.Values[name] = x.db.Dialect.RowValue(column, values[i])
			}
		}
		result = append(result, row)
	}
	return result, rows.Err()
}
