// Package views builds what the hub's API and pages show from the index.
package views

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

const vulnSummaryTable = "vuln_summaries"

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

// WorkloadVulnerabilities are the vulnerabilities of one container of a workload.
type WorkloadVulnerabilities struct {
	Cluster   string
	Namespace string
	Kind      string // as the cluster reports it, in lower case
	Workload  string
	Container string
	Image     string
	Counts    SeverityCounts
}

// WorkloadFilter keeps what matches each field that is set.
type WorkloadFilter struct {
	Cluster   string
	Namespace string
	// Severity keeps the containers with at least one vulnerability of it.
	Severity string
}

// Vulnerabilities reads the rows derived from the vulnerability summaries.
type Vulnerabilities struct {
	index    hub.Index
	registry hub.Registry
}

func NewVulnerabilities(index hub.Index, registry hub.Registry) *Vulnerabilities {
	return &Vulnerabilities{index: index, registry: registry}
}

// workloads returns the rows of the clusters, of one cluster when a name is given,
// in the order of the cluster names.
func (v *Vulnerabilities) workloads(ctx context.Context, cluster string) ([]WorkloadVulnerabilities, error) {
	clusters, err := v.registry.List(ctx)
	if err != nil {
		return nil, err
	}
	var result []WorkloadVulnerabilities
	for _, member := range clusters {
		if cluster != "" && member.Name != cluster {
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
			workload := WorkloadVulnerabilities{
				Cluster: member.Name, Namespace: text("workload_namespace"), Kind: text("workload_kind"),
				Workload: text("workload_name"), Container: text("container"), Image: text("image"),
				Counts: SeverityCounts{},
			}
			for _, severity := range Severities {
				all, _ := row.Values[severity+"_all"].(int64)
				relevant, _ := row.Values[severity+"_relevant"].(int64)
				workload.Counts[severity] = Counters{All: all, Relevant: relevant}
			}
			result = append(result, workload)
		}
	}
	return result, nil
}

// Totals adds up the vulnerabilities of every cluster that has any summary, or of
// the cluster with this name. Clusters come ordered by name.
func (v *Vulnerabilities) Totals(ctx context.Context, cluster string) ([]ClusterVulnerabilities, error) {
	workloads, err := v.workloads(ctx, cluster)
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

// Workloads returns the workload containers that match the filter, ordered by
// cluster, namespace, workload, kind, then container.
func (v *Vulnerabilities) Workloads(ctx context.Context, filter WorkloadFilter) ([]WorkloadVulnerabilities, error) {
	if filter.Severity != "" && !slices.Contains(Severities, filter.Severity) {
		return nil, ErrUnknownSeverity
	}
	workloads, err := v.workloads(ctx, filter.Cluster)
	if err != nil {
		return nil, err
	}
	workloads = slices.DeleteFunc(workloads, func(w WorkloadVulnerabilities) bool {
		return (filter.Namespace != "" && w.Namespace != filter.Namespace) ||
			(filter.Severity != "" && w.Counts[filter.Severity].All == 0)
	})
	slices.SortStableFunc(workloads, func(a, b WorkloadVulnerabilities) int {
		return cmp.Or(cmp.Compare(a.Cluster, b.Cluster), cmp.Compare(a.Namespace, b.Namespace),
			cmp.Compare(a.Workload, b.Workload), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Container, b.Container))
	})
	return workloads, nil
}
