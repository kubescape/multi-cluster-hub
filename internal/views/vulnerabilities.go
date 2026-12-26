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

// Filter keeps the workload containers that match each field that is set.
type Filter struct {
	Cluster   string
	Namespace string // ClusterWide keeps what has no namespace
	Kind      string
	Workload  string
	Container string
}

// ClusterWide is the namespace filter of cluster-scoped resources. No namespace name has angle brackets.
const ClusterWide = "<cluster-wide>"

// Vulnerabilities reads the rows derived from the vulnerability summaries.
type Vulnerabilities struct {
	index    hub.Index
	registry hub.Registry
}

func NewVulnerabilities(index hub.Index, registry hub.Registry) *Vulnerabilities {
	return &Vulnerabilities{index: index, registry: registry}
}

type scope struct {
	ids   []hub.ClusterID
	names map[hub.ClusterID]string
	rank  map[hub.ClusterID]int
}

func scopeOf(ctx context.Context, registry hub.Registry, cluster string) (scope, error) {
	clusters, err := registry.List(ctx)
	if err != nil {
		return scope{}, err
	}
	s := scope{names: map[hub.ClusterID]string{}, rank: map[hub.ClusterID]int{}}
	for _, member := range clusters {
		if cluster != "" && member.Name != cluster {
			continue
		}
		s.rank[member.ID] = len(s.ids)
		s.ids = append(s.ids, member.ID)
		s.names[member.ID] = member.Name
	}
	return s, nil
}

func (s scope) order(a, b hub.ObjectKey) int {
	return cmp.Compare(s.rank[a.Cluster], s.rank[b.Cluster])
}

func (s scope) namesOf(rows []hub.Row) []string {
	names := []string{}
	for _, row := range rows {
		names = append(names, s.names[row.Key.Cluster])
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func textsOf(rows []hub.Row, column string) []string {
	texts := make([]string, 0, len(rows))
	for _, row := range rows {
		texts = append(texts, rowString(row, column))
	}
	return texts
}

func is(column string, values ...string) hub.Condition {
	condition := hub.Condition{Column: column}
	for _, value := range values {
		condition.Values = append(condition.Values, value)
	}
	return condition
}

func namespaceIs(namespace string) hub.Condition {
	if namespace == ClusterWide {
		namespace = ""
	}
	return is("workload_namespace", namespace)
}

func vulnWhere(filter Filter) []hub.Condition {
	var where []hub.Condition
	if filter.Namespace != "" {
		where = append(where, namespaceIs(filter.Namespace))
	}
	if filter.Kind != "" {
		where = append(where, is("workload_kind", filter.Kind))
	}
	if filter.Workload != "" {
		where = append(where, is("workload_name", filter.Workload))
	}
	if filter.Container != "" {
		where = append(where, is("container", filter.Container))
	}
	return where
}

func (v *Vulnerabilities) workloads(ctx context.Context, filter Filter, where ...hub.Condition) ([]WorkloadVulnerabilities, error) {
	s, err := scopeOf(ctx, v.registry, filter.Cluster)
	if err != nil {
		return nil, err
	}
	rows, err := v.index.Query(ctx, hub.RowQuery{Table: vulnSummaryTable, Clusters: s.ids, Where: append(vulnWhere(filter), where...)})
	if err != nil {
		return nil, err
	}
	// Containers that tie keep the order they had before the reads moved into SQL.
	slices.SortFunc(rows, func(a, b hub.Row) int {
		return cmp.Or(s.order(a.Key, b.Key), cmp.Compare(a.Key.Kind.Group, b.Key.Kind.Group),
			cmp.Compare(a.Key.Kind.Version, b.Key.Kind.Version), cmp.Compare(a.Key.Kind.Resource, b.Key.Kind.Resource),
			cmp.Compare(a.Key.Namespace, b.Key.Namespace), cmp.Compare(a.Key.Name, b.Key.Name))
	})
	var result []WorkloadVulnerabilities
	for _, row := range rows {
		text := func(column string) string { return rowString(row, column) }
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
		result = append(result, WorkloadVulnerabilities{
			Cluster: s.names[row.Key.Cluster], Namespace: text("workload_namespace"), Kind: text("workload_kind"),
			Workload: text("workload_name"), Container: text("container"), Image: text("image"),
			Counts:  severityCounts(row),
			Sources: Sources{Summary: summary, All: list("all"), Relevant: list("relevant")},
		})
	}
	return result, nil
}

func severityCounts(row hub.Row) SeverityCounts {
	counts := SeverityCounts{}
	for _, severity := range Severities {
		all, _ := row.Values[severity+"_all"].(int64)
		relevant, _ := row.Values[severity+"_relevant"].(int64)
		counts[severity] = Counters{All: all, Relevant: relevant}
	}
	return counts
}

// Totals adds up, per cluster, the vulnerabilities of the workload containers that the
// filter keeps. A cluster without any is left out. Clusters come ordered by name.
func (v *Vulnerabilities) Totals(ctx context.Context, filter Filter) ([]ClusterVulnerabilities, error) {
	s, err := scopeOf(ctx, v.registry, filter.Cluster)
	if err != nil {
		return nil, err
	}
	var sums []string
	for _, severity := range Severities {
		sums = append(sums, severity+"_all", severity+"_relevant")
	}
	rows, err := v.index.Query(ctx, hub.RowQuery{Table: vulnSummaryTable, Clusters: s.ids, Where: vulnWhere(filter), Sum: sums})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(rows, func(a, b hub.Row) int { return s.order(a.Key, b.Key) })
	var totals []ClusterVulnerabilities
	for _, row := range rows {
		totals = append(totals, ClusterVulnerabilities{Cluster: s.names[row.Key.Cluster], Counts: severityCounts(row)})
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
	var where []hub.Condition
	if severity != "" {
		where = append(where, hub.Condition{Column: severity + "_all", Values: []any{int64(0)}, Not: true})
	}
	workloads, err := v.workloads(ctx, filter, where...)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(workloads, func(a, b WorkloadVulnerabilities) int {
		return cmp.Or(cmp.Compare(a.Cluster, b.Cluster), cmp.Compare(a.Namespace, b.Namespace),
			cmp.Compare(a.Workload, b.Workload), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Container, b.Container))
	})
	return workloads, nil
}
