package views

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

// WorkloadInstance combines a workload's container vulnerabilities and compliance score.
type WorkloadInstance struct {
	Cluster         string
	Namespace       string
	Kind            string
	Workload        string
	Containers      []Container
	ComplianceScore *float64
}

// FilterOptions are the values that each field of a Filter can take, sorted.
type FilterOptions struct {
	Clusters   []string
	Namespaces []string
	Kinds      []string
	Workloads  []string
	Containers []string
}

// Workloads composes workload-level answers from the independent vulnerability and compliance views.
type Workloads struct {
	vulnerabilities *Vulnerabilities
	compliance      *Compliance
}

func NewWorkloads(vulnerabilities *Vulnerabilities, compliance *Compliance) *Workloads {
	return &Workloads{vulnerabilities: vulnerabilities, compliance: compliance}
}

// Options returns shared workload filters from vulnerability and configuration-scan data.
func (v *Workloads) Options(ctx context.Context, filter Filter) (FilterOptions, error) {
	var options FilterOptions
	for _, field := range []struct {
		options *[]string
		others  func(*Filter)
		vuln    string
		scan    string
	}{
		{&options.Clusters, func(f *Filter) { f.Cluster = "" }, "", ""},
		{&options.Namespaces, func(f *Filter) { f.Namespace = "" }, "workload_namespace", "workload_namespace"},
		{&options.Kinds, func(f *Filter) { f.Kind = "" }, "workload_kind", "workload_kind"},
		{&options.Workloads, func(f *Filter) { f.Workload = "" }, "workload_name", "workload_name"},
		{&options.Containers, func(f *Filter) { f.Container = "" }, "container", ""},
	} {
		others := filter
		field.others(&others)
		values, err := v.vulnerabilities.options(ctx, others, field.vuln)
		if err != nil {
			return FilterOptions{}, err
		}
		if field.vuln != "container" && others.Container == "" {
			scanned, err := v.compliance.options(ctx, others, field.scan)
			if err != nil {
				return FilterOptions{}, err
			}
			values = append(values, scanned...)
		}
		slices.Sort(values)
		*field.options = slices.Compact(values)
	}
	return options, nil
}

func (v *Vulnerabilities) options(ctx context.Context, filter Filter, column string) ([]string, error) {
	s, err := scopeOf(ctx, v.registry, filter.Cluster)
	if err != nil {
		return nil, err
	}
	query := hub.RowQuery{Table: vulnSummaryTable, Clusters: s.ids, Where: vulnWhere(filter), Count: "rows"}
	if column != "" {
		query = hub.RowQuery{Table: vulnSummaryTable, Clusters: s.ids, Where: vulnWhere(filter), GroupBy: []string{column}}
	}
	rows, err := v.index.Query(ctx, query)
	if err != nil || column == "" {
		return s.namesOf(rows), err
	}
	return textsOf(rows, column), nil
}

func (c *Compliance) options(ctx context.Context, filter Filter, column string) ([]string, error) {
	s, err := scopeOf(ctx, c.registry, filter.Cluster)
	if err != nil {
		return nil, err
	}
	where, err := c.summaryWhere(ctx, s, filter)
	if err != nil {
		return nil, err
	}
	query := hub.RowQuery{Table: configScanSummariesTable, Clusters: s.ids, Where: where, Count: "rows"}
	if column != "" {
		query = hub.RowQuery{Table: configScanSummariesTable, Clusters: s.ids, Where: where, GroupBy: []string{column}}
	}
	rows, err := c.index.Query(ctx, query)
	if err != nil || column == "" {
		return s.namesOf(rows), err
	}
	values := textsOf(rows, column)
	if column == "workload_kind" {
		for i, kind := range values {
			values[i] = strings.ToLower(kind)
		}
	}
	return values, nil
}

// Workload returns a workload across clusters, combining vulnerability containers and compliance.
// It returns hub.ErrNotFound when neither view has data for the name.
func (v *Workloads) Workload(ctx context.Context, name string, filter Filter) ([]WorkloadInstance, error) {
	filter.Workload = name
	containers, err := v.vulnerabilities.Workloads(ctx, filter, "")
	if err != nil {
		return nil, err
	}
	scanned, err := v.compliance.Workloads(ctx, filter)
	if err != nil {
		return nil, err
	}
	if len(containers) == 0 && len(scanned) == 0 {
		exists, err := v.exists(ctx, name)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, hub.ErrNotFound
		}
		return nil, nil
	}
	var instances []WorkloadInstance
	instanceIndexes := map[workloadKey]int{}
	for _, container := range containers {
		key := workloadKey{
			Cluster: container.Cluster, Namespace: container.Namespace, Kind: container.Kind, Workload: name,
		}
		index, ok := instanceIndexes[key]
		if !ok {
			instances = append(instances, WorkloadInstance{
				Cluster: container.Cluster, Namespace: container.Namespace, Kind: container.Kind, Workload: name,
			})
			index = len(instances) - 1
			instanceIndexes[key] = index
		}
		instances[index].Containers = append(instances[index].Containers, Container{
			Container: container.Container, Image: container.Image, Counts: container.Counts, Sources: container.Sources,
		})
	}
	for _, workload := range scanned {
		key := workloadKey{
			Cluster: workload.Cluster, Namespace: workload.Namespace, Kind: workload.Kind, Workload: workload.Workload,
		}
		if index, ok := instanceIndexes[key]; ok {
			instances[index].ComplianceScore = workload.Score
			continue
		}
		instanceIndexes[key] = len(instances)
		instances = append(instances, WorkloadInstance{
			Cluster: workload.Cluster, Namespace: workload.Namespace, Kind: workload.Kind, Workload: name,
			Containers: []Container{}, ComplianceScore: workload.Score,
		})
	}
	slices.SortFunc(instances, func(a, b WorkloadInstance) int {
		return cmp.Or(cmp.Compare(a.Cluster, b.Cluster), cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Kind, b.Kind))
	})
	return instances, nil
}

// exists ignores the filter: a workload that the filter hides is still known.
func (v *Workloads) exists(ctx context.Context, name string) (bool, error) {
	s, err := scopeOf(ctx, v.vulnerabilities.registry, "")
	if err != nil {
		return false, err
	}
	for _, table := range []string{vulnSummaryTable, configScanSummariesTable} {
		rows, err := v.vulnerabilities.index.Query(ctx, hub.RowQuery{
			Table: table, Clusters: s.ids, Where: []hub.Condition{is("workload_name", name)}, Count: "rows",
		})
		if err != nil || len(rows) > 0 {
			return len(rows) > 0, err
		}
	}
	return false, nil
}

func workloadOrder(a, b workloadKey) int {
	return cmp.Or(cmp.Compare(a.Cluster, b.Cluster), cmp.Compare(a.Namespace, b.Namespace),
		cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Workload, b.Workload))
}
