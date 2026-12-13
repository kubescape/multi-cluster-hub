// Package views builds what the hub's API and pages show from the index.
package views

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

const (
	vulnSummaryTable = "vuln_summaries"
	// A summary names only the namespace and the name of a full list.
	vulnListResource = "vulnerabilitymanifests"
)

// ErrUnknownSeverity is returned for a severity that is not one of Severities.
var ErrUnknownSeverity = errors.New("unknown severity")

// Severities are the severities of a Kubescape vulnerability summary.
var Severities = []string{"critical", "high", "medium", "low", "negligible", "unknown"}

// Counters are the vulnerabilities of one severity.
type Counters struct {
	All int64
	// Relevant counts the vulnerabilities in code that was loaded at runtime.
	Relevant int64
}

// SeverityCounts maps each of Severities to its counters.
type SeverityCounts map[string]Counters

type ClusterVulnerabilities struct {
	Cluster string
	Counts  SeverityCounts
}

// ObjectRef names a synced object of a cluster the way the raw API addresses it.
type ObjectRef struct {
	Group     string // empty for the core group
	Version   string
	Resource  string
	Namespace string
	Name      string
}

// Sources are the synced objects behind the counts of a workload container.
type Sources struct {
	Summary ObjectRef
	// All and Relevant are the full lists that the summary refers to, nil when it names none.
	All      *ObjectRef
	Relevant *ObjectRef
}

// WorkloadVulnerabilities are the vulnerabilities of one container of a workload.
type WorkloadVulnerabilities struct {
	Cluster   string
	Namespace string
	Kind      string // as the cluster reports it, in lower case
	Workload  string
	Container string
	Image     string
	Counts    SeverityCounts
	Sources   Sources
}

// Container is one container of a workload instance.
type Container struct {
	Container string
	Image     string
	Counts    SeverityCounts
	Sources   Sources
}

// WorkloadInstance is a workload in one cluster and namespace.
type WorkloadInstance struct {
	Cluster    string
	Namespace  string
	Kind       string // as the cluster reports it, in lower case
	Workload   string
	Containers []Container
}

// Filter keeps the workload containers that match each field that is set.
type Filter struct {
	Cluster   string
	Namespace string
	Kind      string
	Workload  string
	Container string
}

func (f Filter) keeps(w WorkloadVulnerabilities) bool {
	return (f.Cluster == "" || f.Cluster == w.Cluster) && (f.Namespace == "" || f.Namespace == w.Namespace) &&
		(f.Kind == "" || f.Kind == w.Kind) && (f.Workload == "" || f.Workload == w.Workload) &&
		(f.Container == "" || f.Container == w.Container)
}

// FilterOptions are the values that each field of a Filter can take, sorted.
type FilterOptions struct {
	Clusters   []string
	Namespaces []string
	Kinds      []string
	Workloads  []string
	Containers []string
}

// Vulnerabilities reads the rows derived from the vulnerability summaries.
type Vulnerabilities struct {
	index    hub.Index
	registry hub.Registry
}

func NewVulnerabilities(index hub.Index, registry hub.Registry) *Vulnerabilities {
	return &Vulnerabilities{index: index, registry: registry}
}

// workloads returns the rows that the filter keeps, in the order of the cluster names.
// Tech debt (T7.2): every read loads all rows of its clusters; filter and sum in SQL.
func (v *Vulnerabilities) workloads(ctx context.Context, filter Filter) ([]WorkloadVulnerabilities, error) {
	clusters, err := v.registry.List(ctx)
	if err != nil {
		return nil, err
	}
	var result []WorkloadVulnerabilities
	for _, member := range clusters {
		if filter.Cluster != "" && member.Name != filter.Cluster {
			continue
		}
		rows, err := v.index.Rows(ctx, member.ID, vulnSummaryTable)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			text := func(column string) string {
				value, _ := row.Values[column].(string)
				return value
			}
			summary := ObjectRef{
				Group: row.Key.Kind.Group, Version: row.Key.Kind.Version, Resource: row.Key.Kind.Resource,
				Namespace: row.Key.Namespace, Name: row.Key.Name,
			}
			list := func(which string) *ObjectRef {
				if text(which+"_ref_name") == "" {
					return nil
				}
				return &ObjectRef{
					Group: summary.Group, Version: summary.Version, Resource: vulnListResource,
					Namespace: text(which + "_ref_namespace"), Name: text(which + "_ref_name"),
				}
			}
			workload := WorkloadVulnerabilities{
				Cluster: member.Name, Namespace: text("workload_namespace"), Kind: text("workload_kind"),
				Workload: text("workload_name"), Container: text("container"), Image: text("image"),
				Counts:  SeverityCounts{},
				Sources: Sources{Summary: summary, All: list("all"), Relevant: list("relevant")},
			}
			for _, severity := range Severities {
				all, _ := row.Values[severity+"_all"].(int64)
				relevant, _ := row.Values[severity+"_relevant"].(int64)
				workload.Counts[severity] = Counters{All: all, Relevant: relevant}
			}
			if filter.keeps(workload) {
				result = append(result, workload)
			}
		}
	}
	return result, nil
}

// Totals adds up, per cluster, the vulnerabilities of the workload containers that the
// filter keeps. A cluster without any is left out. Clusters come ordered by name.
func (v *Vulnerabilities) Totals(ctx context.Context, filter Filter) ([]ClusterVulnerabilities, error) {
	workloads, err := v.workloads(ctx, filter)
	if err != nil {
		return nil, err
	}
	var totals []ClusterVulnerabilities
	for _, workload := range workloads {
		if len(totals) == 0 || totals[len(totals)-1].Cluster != workload.Cluster {
			totals = append(totals, ClusterVulnerabilities{Cluster: workload.Cluster, Counts: SeverityCounts{}})
		}
		total := totals[len(totals)-1].Counts
		for severity, count := range workload.Counts {
			total[severity] = Counters{All: total[severity].All + count.All, Relevant: total[severity].Relevant + count.Relevant}
		}
	}
	return totals, nil
}

// Workloads returns the workload containers that the filter keeps, ordered by cluster,
// namespace, workload, kind, then container. A severity keeps only the containers
// with at least one vulnerability of it.
func (v *Vulnerabilities) Workloads(ctx context.Context, filter Filter, severity string) ([]WorkloadVulnerabilities, error) {
	if severity != "" && !slices.Contains(Severities, severity) {
		return nil, ErrUnknownSeverity
	}
	workloads, err := v.workloads(ctx, filter)
	if err != nil {
		return nil, err
	}
	if severity != "" {
		workloads = slices.DeleteFunc(workloads, func(w WorkloadVulnerabilities) bool { return w.Counts[severity].All == 0 })
	}
	slices.SortStableFunc(workloads, func(a, b WorkloadVulnerabilities) int {
		return cmp.Or(cmp.Compare(a.Cluster, b.Cluster), cmp.Compare(a.Namespace, b.Namespace),
			cmp.Compare(a.Workload, b.Workload), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Container, b.Container))
	})
	return workloads, nil
}

// Options returns, for each field of the filter, the values that workload containers
// have when the other fields of the filter are applied.
func (v *Vulnerabilities) Options(ctx context.Context, filter Filter) (FilterOptions, error) {
	workloads, err := v.workloads(ctx, Filter{})
	if err != nil {
		return FilterOptions{}, err
	}
	values := func(others Filter, field func(WorkloadVulnerabilities) string) []string {
		list := []string{}
		for _, workload := range workloads {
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
	return options, nil
}

// Workload returns the workload with this name wherever it runs: one instance per
// cluster, namespace and kind, in that order, with the containers that the filter keeps.
// It returns hub.ErrNotFound when no cluster has a workload with this name.
func (v *Vulnerabilities) Workload(ctx context.Context, name string, filter Filter) ([]WorkloadInstance, error) {
	containers, err := v.Workloads(ctx, Filter{Workload: name}, "")
	if err != nil {
		return nil, err
	}
	if len(containers) == 0 {
		return nil, hub.ErrNotFound
	}
	filter.Workload = name
	var instances []WorkloadInstance
	for _, c := range containers {
		if !filter.keeps(c) {
			continue
		}
		last := len(instances) - 1
		if last < 0 || instances[last].Cluster != c.Cluster || instances[last].Namespace != c.Namespace || instances[last].Kind != c.Kind {
			instances = append(instances, WorkloadInstance{Cluster: c.Cluster, Namespace: c.Namespace, Kind: c.Kind, Workload: name})
			last++
		}
		instances[last].Containers = append(instances[last].Containers,
			Container{Container: c.Container, Image: c.Image, Counts: c.Counts, Sources: c.Sources})
	}
	return instances, nil
}
