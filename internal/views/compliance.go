package views

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

//go:embed compliance-frameworks-v2.0.39.json
var complianceFrameworkMapJSON []byte

const (
	configScanSummariesTable = "config_scan_summaries"
	configScanControlsTable  = "config_scan_controls"
	complianceMapVersion     = "regolibrary/v2.0.39"
)

type frameworkDefinition struct {
	name       string
	controlIDs []string
}

type frameworkMapFile struct {
	Version    string              `json:"version"`
	Frameworks map[string][]string `json:"frameworks"`
}

type workloadKey struct {
	Cluster   string
	Namespace string
	Kind      string
	Workload  string
}

type selectedSummary struct {
	clusterID   hub.ClusterID
	clusterName string
	key         hub.ObjectKey
	workload    workloadKey
}

type controlCounts struct {
	passed  int64
	failed  int64
	skipped int64
	total   int64
}

type Compliance struct {
	index         hub.Index
	registry      hub.Registry
	frameworks    []frameworkDefinition
	knownControls map[string]struct{}
}

type FrameworkScore struct {
	Name  string
	Score float64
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

func NewCompliance(index hub.Index, registry hub.Registry) (*Compliance, error) {
	var definition frameworkMapFile
	if err := json.Unmarshal(complianceFrameworkMapJSON, &definition); err != nil {
		return nil, fmt.Errorf("decode bundled compliance map: %w", err)
	}
	if definition.Version != complianceMapVersion {
		return nil, fmt.Errorf("bundled compliance map version is %q, want %q", definition.Version, complianceMapVersion)
	}
	if len(definition.Frameworks) == 0 {
		return nil, fmt.Errorf("bundled compliance map has no frameworks")
	}

	compliance := &Compliance{
		index:         index,
		registry:      registry,
		knownControls: map[string]struct{}{},
	}
	for name, controlIDs := range definition.Frameworks {
		if name == "" || len(controlIDs) == 0 {
			return nil, fmt.Errorf("bundled compliance map has an empty framework or control list")
		}
		ids := slices.Clone(controlIDs)
		slices.Sort(ids)
		ids = slices.Compact(ids)
		for _, id := range ids {
			if id == "" {
				return nil, fmt.Errorf("bundled compliance map framework %q has an empty control ID", name)
			}
			compliance.knownControls[id] = struct{}{}
		}
		compliance.frameworks = append(compliance.frameworks, frameworkDefinition{name: name, controlIDs: ids})
	}
	slices.SortFunc(compliance.frameworks, func(a, b frameworkDefinition) int {
		return strings.Compare(a.name, b.name)
	})
	return compliance, nil
}

// Framework is a framework of the bundled map with its control IDs, sorted.
type Framework struct {
	Name       string
	ControlIDs []string
}

// Frameworks returns the bundled frameworks ordered by name.
func (c *Compliance) Frameworks() []Framework {
	frameworks := make([]Framework, 0, len(c.frameworks))
	for _, framework := range c.frameworks {
		frameworks = append(frameworks, Framework{Name: framework.name, ControlIDs: slices.Clone(framework.controlIDs)})
	}
	return frameworks
}

// Summaries scores the frameworks named in frameworks, matched in any case, or all of them when it is empty.
func (c *Compliance) Summaries(ctx context.Context, filter Filter, frameworks []string) ([]ClusterCompliance, error) {
	shown := c.frameworks
	if len(frameworks) > 0 {
		shown = slices.DeleteFunc(slices.Clone(c.frameworks), func(framework frameworkDefinition) bool {
			return !slices.ContainsFunc(frameworks, func(name string) bool { return strings.EqualFold(name, framework.name) })
		})
	}
	selected, err := c.selectedSummaries(ctx, filter)
	if err != nil {
		return nil, err
	}

	var result []ClusterCompliance
	for start := 0; start < len(selected); {
		end := start + 1
		for end < len(selected) && selected[end].clusterID == selected[start].clusterID {
			end++
		}
		selectedKeys := make(map[hub.ObjectKey]struct{}, end-start)
		for _, summary := range selected[start:end] {
			selectedKeys[summary.key] = struct{}{}
		}
		rows, err := c.index.Rows(ctx, selected[start].clusterID, configScanControlsTable)
		if err != nil {
			return nil, err
		}
		counts := map[string]controlCounts{}
		for _, row := range rows {
			if _, ok := selectedKeys[row.Key]; !ok {
				continue
			}
			id := rowString(row, "control_id")
			status := rowString(row, "status")
			count := counts[id]
			count.total++
			switch status {
			case "passed":
				count.passed++
			case "failed":
				count.failed++
			case "skipped":
				count.skipped++
			}
			counts[id] = count
		}

		frameworkScores := make([]FrameworkScore, 0, len(shown))
		for _, framework := range shown {
			sum := 0.0
			for _, id := range framework.controlIDs {
				sum += frameworkControlScore(counts[id])
			}
			frameworkScores = append(frameworkScores, FrameworkScore{
				Name: framework.name, Score: sum / float64(len(framework.controlIDs)),
			})
		}
		result = append(result, ClusterCompliance{Cluster: selected[start].clusterName, Frameworks: frameworkScores})
		start = end
	}
	return result, nil
}

func (c *Compliance) Workloads(ctx context.Context, filter Filter) ([]WorkloadCompliance, error) {
	selected, err := c.selectedSummaries(ctx, filter)
	if err != nil {
		return nil, err
	}
	if len(selected) == 0 {
		return nil, nil
	}

	keys := make(map[hub.ObjectKey]workloadKey, len(selected))
	clusterNames := make([]string, 0)
	clusterIDs := make(map[string]hub.ClusterID)
	controlCountsByWorkload := map[workloadKey]map[string]controlCounts{}
	for _, summary := range selected {
		keys[summary.key] = summary.workload
		if _, ok := clusterIDs[summary.clusterName]; !ok {
			clusterNames = append(clusterNames, summary.clusterName)
			clusterIDs[summary.clusterName] = summary.clusterID
		}
		if controlCountsByWorkload[summary.workload] == nil {
			controlCountsByWorkload[summary.workload] = map[string]controlCounts{}
		}
	}

	for _, clusterName := range clusterNames {
		rows, err := c.index.Rows(ctx, clusterIDs[clusterName], configScanControlsTable)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			workload, ok := keys[row.Key]
			if !ok {
				continue
			}
			id := rowString(row, "control_id")
			if _, ok := c.knownControls[id]; !ok {
				continue
			}
			count := controlCountsByWorkload[workload][id]
			switch rowString(row, "status") {
			case "passed":
				count.passed++
				count.total++
			case "failed":
				count.total++
			}
			controlCountsByWorkload[workload][id] = count
		}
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

func (c *Compliance) selectedSummaries(ctx context.Context, filter Filter) ([]selectedSummary, error) {
	clusters, err := c.registry.List(ctx)
	if err != nil {
		return nil, err
	}
	var selected []selectedSummary
	for _, cluster := range clusters {
		if filter.Cluster != "" && filter.Cluster != cluster.Name {
			continue
		}
		// Tech debt (T7.2): every read loads all summary rows of its clusters; filter in SQL.
		rows, err := c.index.Rows(ctx, cluster.ID, configScanSummariesTable)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			workload := workloadKey{
				Cluster: cluster.Name, Namespace: rowString(row, "workload_namespace"),
				Kind: strings.ToLower(rowString(row, "workload_kind")), Workload: rowString(row, "workload_name"),
			}
			if !filter.keepsWorkload(workload) {
				continue
			}
			selected = append(selected, selectedSummary{
				clusterID: cluster.ID, clusterName: cluster.Name, key: row.Key, workload: workload,
			})
		}
	}
	return selected, nil
}

func frameworkControlScore(count controlCounts) float64 {
	if count.total == 0 {
		return 0
	}
	if count.failed == 0 && count.skipped == 0 && count.passed > 0 {
		return 100
	}
	return 100 * float64(count.passed) / float64(count.total)
}

func rowString(row hub.Row, column string) string {
	value, _ := row.Values[column].(string)
	return value
}
