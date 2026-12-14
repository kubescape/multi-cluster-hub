package extract

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

const configScanSummariesTable = "config_scan_summaries"

// ConfigurationScanSummary derives one workload row and one row per control.
type ConfigurationScanSummary struct{}

var _ hub.Extractor = ConfigurationScanSummary{}

func (ConfigurationScanSummary) Kind() hub.Kind {
	return hub.Kind{Group: "spdx.softwarecomposition.kubescape.io", Version: "v1beta1", Resource: "workloadconfigurationscansummaries"}
}

func (ConfigurationScanSummary) Extract(_ hub.ObjectKey, object []byte) ([]hub.Row, error) {
	var summary struct {
		Metadata struct {
			Labels map[string]string `json:"labels"`
		} `json:"metadata"`
		Spec struct {
			Controls map[string]struct {
				Severity struct {
					Severity    string  `json:"severity"`
					ScoreFactor float64 `json:"scoreFactor"`
				} `json:"severity"`
				Status struct {
					Status    string `json:"status"`
					SubStatus string `json:"subStatus"`
					Info      string `json:"info"`
				} `json:"status"`
			} `json:"controls"`
			Severities map[string]int64 `json:"severities"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(object, &summary); err != nil {
		return nil, fmt.Errorf("parse the summary: %w", err)
	}

	values := map[string]any{"workload_namespace": summary.Metadata.Labels[workloadNamespaceLabel]}
	for _, field := range []struct {
		column string
		label  string
	}{
		{"workload_api_group", "kubescape.io/workload-api-group"},
		{"workload_api_version", "kubescape.io/workload-api-version"},
		{"workload_kind", workloadKindLabel},
		{"workload_name", workloadNameLabel},
	} {
		value, ok := summary.Metadata.Labels[field.label]
		if !ok || (field.column != "workload_api_group" && value == "") {
			return nil, fmt.Errorf("the summary has no %s label", field.label)
		}
		values[field.column] = value
	}
	for _, severity := range []string{"critical", "high", "medium", "low", "unknown"} {
		values[severity] = summary.Spec.Severities[severity]
	}

	rows := []hub.Row{{Table: configScanSummariesTable, Values: values}}
	controlIDs := make([]string, 0, len(summary.Spec.Controls))
	for controlID := range summary.Spec.Controls {
		controlIDs = append(controlIDs, controlID)
	}
	sort.Strings(controlIDs)
	for _, controlID := range controlIDs {
		control := summary.Spec.Controls[controlID]
		rows = append(rows, hub.Row{Table: "config_scan_controls", Values: map[string]any{
			"control_id": controlID, "severity": control.Severity.Severity,
			"score_factor": control.Severity.ScoreFactor, "status": control.Status.Status,
			"sub_status": control.Status.SubStatus, "info": control.Status.Info,
		}})
	}
	return rows, nil
}
