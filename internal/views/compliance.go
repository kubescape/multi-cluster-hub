package views

import (
	"context"
	"slices"
	"strings"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

const (
	configScanSummariesTable = "config_scan_summaries"
	configScanControlsTable  = "config_scan_controls"
)

// FrameworkSource lists the frameworks that Compliance scores.
type FrameworkSource interface {
	// Frameworks returns the bundled and the custom frameworks ordered by name.
	Frameworks(ctx context.Context) ([]hub.Framework, error)
	// BundledControlIDs returns the controls of the bundled frameworks.
	BundledControlIDs() []string
}

type workloadKey struct {
	Cluster   string
	Namespace string
	Kind      string
	Workload  string
}

type controlCounts struct {
	passed  int64
	failed  int64
	skipped int64
	total   int64
}

type Compliance struct {
	index      hub.Index
	registry   hub.Registry
	frameworks FrameworkSource
	// knownControls are the controls that workload scores count: those of the bundled frameworks.
	knownControls map[string]struct{}
}

type FrameworkScore struct {
	Name   string
	Custom bool
	Score  float64
}

type ClusterCompliance struct {
	Cluster    string
	Frameworks []FrameworkScore
}

type WorkloadCompliance struct {
	Cluster   string
	Namespace string
	Kind      string
	Workload  string
	Score     *float64
}

func NewCompliance(index hub.Index, registry hub.Registry, frameworks FrameworkSource) *Compliance {
	compliance := &Compliance{index: index, registry: registry, frameworks: frameworks, knownControls: map[string]struct{}{}}
	for _, id := range frameworks.BundledControlIDs() {
		compliance.knownControls[id] = struct{}{}
	}
	return compliance
}

// Summaries scores the frameworks named in frameworks, matched in any case, or all of them when it is empty.
// It scores as the Kubescape CLI does, so a framework made after the scans scores at once.
func (c *Compliance) Summaries(ctx context.Context, filter Filter, frameworks []string) ([]ClusterCompliance, error) {
	shown, err := c.frameworks.Frameworks(ctx)
	if err != nil {
		return nil, err
	}
	if len(frameworks) > 0 {
		shown = slices.DeleteFunc(shown, func(framework hub.Framework) bool {
			return !slices.ContainsFunc(frameworks, func(name string) bool { return strings.EqualFold(name, framework.Name) })
		})
	}
	s, err := scopeOf(ctx, c.registry, filter.Cluster)
	if err != nil {
		return nil, err
	}
	where, err := c.summaryWhere(ctx, s, filter)
	if err != nil {
		return nil, err
	}
	scanned, err := c.index.Query(ctx, hub.RowQuery{Table: configScanSummariesTable, Clusters: s.ids, Where: where, Count: "rows"})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(scanned, func(a, b hub.Row) int { return s.order(a.Key, b.Key) })
	rows, err := c.index.Query(ctx, hub.RowQuery{
		Table: configScanControlsTable, Clusters: s.ids, Of: &hub.RowQuery{Table: configScanSummariesTable, Where: where},
		GroupBy: []string{"control_id", "status"}, Count: "rows",
	})
	if err != nil {
		return nil, err
	}
	counts := map[hub.ClusterID]map[string]controlCounts{}
	for _, row := range rows {
		if counts[row.Key.Cluster] == nil {
			counts[row.Key.Cluster] = map[string]controlCounts{}
		}
		id := rowString(row, "control_id")
		number, _ := row.Values["rows"].(int64)
		count := counts[row.Key.Cluster][id]
		count.total += number
		switch rowString(row, "status") {
		case "passed":
			count.passed += number
		case "failed":
			count.failed += number
		case "skipped":
			count.skipped += number
		}
		counts[row.Key.Cluster][id] = count
	}

	var result []ClusterCompliance
	for _, cluster := range scanned {
		frameworkScores := make([]FrameworkScore, 0, len(shown))
		for _, framework := range shown {
			sum := 0.0
			for _, id := range framework.ControlIDs {
				sum += frameworkControlScore(counts[cluster.Key.Cluster][id])
			}
			frameworkScores = append(frameworkScores, FrameworkScore{
				Name: framework.Name, Custom: framework.Custom, Score: sum / float64(len(framework.ControlIDs)),
			})
		}
		result = append(result, ClusterCompliance{Cluster: s.names[cluster.Key.Cluster], Frameworks: frameworkScores})
	}
	return result, nil
}

func (c *Compliance) Workloads(ctx context.Context, filter Filter) ([]WorkloadCompliance, error) {
	s, err := scopeOf(ctx, c.registry, filter.Cluster)
	if err != nil {
		return nil, err
	}
	where, err := c.summaryWhere(ctx, s, filter)
	if err != nil {
		return nil, err
	}
	summaries, err := c.index.Query(ctx, hub.RowQuery{Table: configScanSummariesTable, Clusters: s.ids, Where: where})
	if err != nil {
		return nil, err
	}
	if len(summaries) == 0 {
		return nil, nil
	}

	keys := make(map[hub.ObjectKey]workloadKey, len(summaries))
	controlCountsByWorkload := map[workloadKey]map[string]controlCounts{}
	for _, row := range summaries {
		workload := workloadKey{
			Cluster: s.names[row.Key.Cluster], Namespace: rowString(row, "workload_namespace"),
			Kind: strings.ToLower(rowString(row, "workload_kind")), Workload: rowString(row, "workload_name"),
		}
		keys[row.Key] = workload
		if controlCountsByWorkload[workload] == nil {
			controlCountsByWorkload[workload] = map[string]controlCounts{}
		}
	}

	known := make([]string, 0, len(c.knownControls))
	for id := range c.knownControls {
		known = append(known, id)
	}
	rows, err := c.index.Query(ctx, hub.RowQuery{
		Table: configScanControlsTable, Clusters: s.ids,
		Where: []hub.Condition{is("control_id", known...), is("status", "passed", "failed")},
		Of:    &hub.RowQuery{Table: configScanSummariesTable, Where: where},
	})
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		workload, ok := keys[row.Key]
		if !ok {
			continue
		}
		id := rowString(row, "control_id")
		count := controlCountsByWorkload[workload][id]
		if rowString(row, "status") == "passed" {
			count.passed++
		}
		count.total++
		controlCountsByWorkload[workload][id] = count
	}

	workloads := make([]WorkloadCompliance, 0, len(controlCountsByWorkload))
	for key, controls := range controlCountsByWorkload {
		var sum float64
		evaluable := 0
		for _, count := range controls {
			if count.total == 0 {
				continue
			}
			sum += 100 * float64(count.passed) / float64(count.total)
			evaluable++
		}
		var score *float64
		if evaluable > 0 {
			value := sum / float64(evaluable)
			score = &value
		}
		workloads = append(workloads, WorkloadCompliance{
			Cluster: key.Cluster, Namespace: key.Namespace, Kind: key.Kind, Workload: key.Workload, Score: score,
		})
	}
	slices.SortFunc(workloads, func(a, b WorkloadCompliance) int {
		return workloadOrder(workloadKey{Cluster: a.Cluster, Namespace: a.Namespace, Kind: a.Kind, Workload: a.Workload},
			workloadKey{Cluster: b.Cluster, Namespace: b.Namespace, Kind: b.Kind, Workload: b.Workload})
	})
	return workloads, nil
}

func (c *Compliance) summaryWhere(ctx context.Context, s scope, filter Filter) ([]hub.Condition, error) {
	var where []hub.Condition
	if filter.Namespace != "" {
		where = append(where, namespaceIs(filter.Namespace))
	}
	if filter.Kind != "" {
		// Summaries keep the kind in the case the cluster wrote, and the filter takes it in lower case.
		kinds, err := c.index.Query(ctx, hub.RowQuery{Table: configScanSummariesTable, Clusters: s.ids, GroupBy: []string{"workload_kind"}})
		if err != nil {
			return nil, err
		}
		written := slices.DeleteFunc(textsOf(kinds, "workload_kind"), func(kind string) bool { return strings.ToLower(kind) != filter.Kind })
		where = append(where, is("workload_kind", written...))
	}
	if filter.Workload != "" {
		where = append(where, is("workload_name", filter.Workload))
	}
	return where, nil
}

// frameworkControlScore is GetControlComplianceScore of opa-utils: a control without failed or skipped rows passed,
// also when it has no row at all.
func frameworkControlScore(count controlCounts) float64 {
	if count.failed == 0 && count.skipped == 0 {
		return 100
	}
	return 100 * float64(count.passed) / float64(count.total)
}

func rowString(row hub.Row, column string) string {
	value, _ := row.Values[column].(string)
	return value
}
