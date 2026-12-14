package views

import (
	"cmp"
	"context"
	"slices"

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

func (f Filter) keepsWorkload(w workloadKey) bool {
	return (f.Cluster == "" || f.Cluster == w.Cluster) && (f.Namespace == "" || f.Namespace == w.Namespace) &&
		(f.Kind == "" || f.Kind == w.Kind) && (f.Workload == "" || f.Workload == w.Workload)
}

// Options returns shared workload filters from vulnerability and configuration-scan data.
func (v *Workloads) Options(ctx context.Context, filter Filter) (FilterOptions, error) {
	vulnerabilityRows, err := v.vulnerabilities.workloads(ctx, Filter{})
	if err != nil {
		return FilterOptions{}, err
	}
	values := func(others Filter, field func(WorkloadVulnerabilities) string) []string {
		list := []string{}
		for _, workload := range vulnerabilityRows {
			if others.keeps(workload) {
				list = append(list, field(workload))
			}
		}
		slices.Sort(list)
		return slices.Compact(list)
	}
	var options FilterOptions
	others := filter
	others.Cluster = ""
	options.Clusters = values(others, func(w WorkloadVulnerabilities) string { return w.Cluster })
	others = filter
	others.Namespace = ""
	options.Namespaces = values(others, func(w WorkloadVulnerabilities) string { return w.Namespace })
	others = filter
	others.Kind = ""
	options.Kinds = values(others, func(w WorkloadVulnerabilities) string { return w.Kind })
	others = filter
	others.Workload = ""
	options.Workloads = values(others, func(w WorkloadVulnerabilities) string { return w.Workload })
	others = filter
	others.Container = ""
	options.Containers = values(others, func(w WorkloadVulnerabilities) string { return w.Container })

	summaries, err := v.compliance.selectedSummaries(ctx, Filter{})
	if err != nil {
		return FilterOptions{}, err
	}
	addScanOptions := func(existing []string, field string, value func(workloadKey) string) []string {
		others := filter
		switch field {
		case "cluster":
			others.Cluster = ""
		case "namespace":
			others.Namespace = ""
		case "kind":
			others.Kind = ""
		case "workload":
			others.Workload = ""
		}
		if others.Container != "" {
			return existing
		}
		for _, summary := range summaries {
			if others.keepsWorkload(summary.workload) {
				existing = append(existing, value(summary.workload))
			}
		}
		slices.Sort(existing)
		return slices.Compact(existing)
	}
	options.Clusters = addScanOptions(options.Clusters, "cluster", func(w workloadKey) string { return w.Cluster })
	options.Namespaces = addScanOptions(options.Namespaces, "namespace", func(w workloadKey) string { return w.Namespace })
	options.Kinds = addScanOptions(options.Kinds, "kind", func(w workloadKey) string { return w.Kind })
	options.Workloads = addScanOptions(options.Workloads, "workload", func(w workloadKey) string { return w.Workload })
	return options, nil
}

// Workload returns a workload across clusters, combining vulnerability containers and compliance.
// It returns hub.ErrNotFound when neither view has data for the name.
func (v *Workloads) Workload(ctx context.Context, name string, filter Filter) ([]WorkloadInstance, error) {
	containers, err := v.vulnerabilities.Workloads(ctx, Filter{Workload: name}, "")
	if err != nil {
		return nil, err
	}
	scanned, err := v.compliance.Workloads(ctx, Filter{Workload: name})
	if err != nil {
		return nil, err
	}
	if len(containers) == 0 && len(scanned) == 0 {
		return nil, hub.ErrNotFound
	}
	filter.Workload = name
	var instances []WorkloadInstance
	instanceIndexes := map[workloadKey]int{}
	for _, container := range containers {
		if !filter.keeps(container) {
			continue
		}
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
		if !filter.keepsWorkload(key) {
			continue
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

func workloadOrder(a, b workloadKey) int {
	return cmp.Or(cmp.Compare(a.Cluster, b.Cluster), cmp.Compare(a.Namespace, b.Namespace),
		cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Workload, b.Workload))
}
