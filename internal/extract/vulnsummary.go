// Package extract derives the rows that the hub indexes from synced objects.
package extract

import (
	"encoding/json"
	"fmt"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

const (
	vulnSummaryTable = "vuln_summaries"

	workloadNamespaceLabel = "kubescape.io/workload-namespace"
	workloadKindLabel      = "kubescape.io/workload-kind"
	workloadNameLabel      = "kubescape.io/workload-name"
	containerNameLabel     = "kubescape.io/workload-container-name"
	// The image name is an annotation: a label cannot hold it.
	imageTagAnnotation = "kubescape.io/image-tag"
)

// All returns the extractors of the hub, one per kind.
func All() []hub.Extractor {
	return []hub.Extractor{VulnerabilitySummary{}, ConfigurationScanSummary{}}
}

// VulnerabilitySummary derives one vuln_summaries row from a VulnerabilityManifestSummary:
// the workload container it is about, its vulnerability counts, and the full lists it refers to.
type VulnerabilitySummary struct{}

var _ hub.Extractor = VulnerabilitySummary{}

func (VulnerabilitySummary) Kind() hub.Kind {
	return hub.Kind{Group: "spdx.softwarecomposition.kubescape.io", Version: "v1beta1", Resource: "vulnerabilitymanifestsummaries"}
}

// counters are the vulnerabilities of one severity. The cluster leaves out a count that is zero.
type counters struct {
	All      int64 `json:"all"`
	Relevant int64 `json:"relevant"`
}

func (VulnerabilitySummary) Extract(_ hub.ObjectKey, object []byte) ([]hub.Row, error) {
	var summary struct {
		Metadata struct {
			Labels      map[string]string `json:"labels"`
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
		Spec struct {
			Severities         map[string]counters `json:"severities"`
			VulnerabilitiesRef map[string]struct {
				Namespace string `json:"namespace"`
				Name      string `json:"name"`
			} `json:"vulnerabilitiesRef"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(object, &summary); err != nil {
		return nil, fmt.Errorf("parse the summary: %w", err)
	}
	values := map[string]any{"image": summary.Metadata.Annotations[imageTagAnnotation]}
	// These four say which workload container the counts belong to.
	for column, label := range map[string]string{
		"workload_namespace": workloadNamespaceLabel, "workload_kind": workloadKindLabel,
		"workload_name": workloadNameLabel, "container": containerNameLabel,
	} {
		value := summary.Metadata.Labels[label]
		if value == "" {
			return nil, fmt.Errorf("the summary has no %s label", label)
		}
		values[column] = value
	}
	for _, severity := range []string{"critical", "high", "medium", "low", "negligible", "unknown"} {
		count := summary.Spec.Severities[severity]
		values[severity+"_all"] = count.All
		values[severity+"_relevant"] = count.Relevant
	}
	for _, list := range []string{"all", "relevant"} {
		ref := summary.Spec.VulnerabilitiesRef[list]
		values[list+"_ref_namespace"], values[list+"_ref_name"] = ref.Namespace, ref.Name
	}
	return []hub.Row{{Table: vulnSummaryTable, Values: values}}, nil
}
