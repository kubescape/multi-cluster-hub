package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/views"
)

// withSeverities adds the SeverityCounts schema of the API to a body.
func withSeverities(body map[string]any, counts views.SeverityCounts) map[string]any {
	for _, severity := range views.Severities {
		body[severity] = map[string]int64{"all": counts[severity].All, "relevant": counts[severity].Relevant}
	}
	return body
}

func listVulnerabilityTotals(vulnerabilities *views.Vulnerabilities) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		totals, err := vulnerabilities.Totals(r.Context(), r.URL.Query().Get("cluster"))
		if err != nil {
			logger.L().Error("cannot read the vulnerability totals", helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot read the vulnerabilities")
			return
		}
		items := make([]map[string]any, 0, len(totals))
		for _, total := range totals {
			items = append(items, withSeverities(map[string]any{"cluster": total.Cluster}, total.Counts))
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

func listWorkloadVulnerabilities(vulnerabilities *views.Vulnerabilities) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		workloads, err := vulnerabilities.Workloads(r.Context(), views.WorkloadFilter{
			Cluster: query.Get("cluster"), Namespace: query.Get("namespace"), Severity: query.Get("severity"),
		})
		if errors.Is(err, views.ErrUnknownSeverity) {
			writeError(w, http.StatusBadRequest, "severity: use one of "+strings.Join(views.Severities, ", "))
			return
		}
		if err != nil {
			logger.L().Error("cannot read the workload vulnerabilities", helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot read the vulnerabilities")
			return
		}
		items := make([]map[string]any, 0, len(workloads))
		for _, workload := range workloads {
			items = append(items, withSeverities(map[string]any{
				"cluster": workload.Cluster, "namespace": workload.Namespace, "kind": workload.Kind,
				"workload": workload.Workload, "container": workload.Container, "image": workload.Image,
			}, workload.Counts))
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}
