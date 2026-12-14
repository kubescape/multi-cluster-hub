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

// objectRef is the ObjectRef schema of the API.
func objectRef(ref *views.ObjectRef) any {
	if ref == nil {
		return nil
	}
	return map[string]string{
		"group": ref.Group, "version": ref.Version, "resource": ref.Resource, "namespace": ref.Namespace, "name": ref.Name,
	}
}

// withSources adds the references to the objects behind a container's counts to a body.
func withSources(body map[string]any, sources views.Sources) map[string]any {
	body["summaryRef"] = objectRef(&sources.Summary)
	body["vulnerabilitiesRef"] = map[string]any{"all": objectRef(sources.All), "relevant": objectRef(sources.Relevant)}
	return body
}

// filterOf reads the five filters that every list of workload data takes.
func filterOf(r *http.Request) views.Filter {
	query := r.URL.Query()
	return views.Filter{
		Cluster: query.Get("cluster"), Namespace: query.Get("namespace"), Kind: query.Get("kind"),
		Workload: query.Get("workload"), Container: query.Get("container"),
	}
}

func listVulnerabilityTotals(vulnerabilities *views.Vulnerabilities) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		totals, err := vulnerabilities.Totals(r.Context(), filterOf(r))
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
		workloads, err := vulnerabilities.Workloads(r.Context(), filterOf(r), r.URL.Query().Get("severity"))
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
			items = append(items, withSources(withSeverities(map[string]any{
				"cluster": workload.Cluster, "namespace": workload.Namespace, "kind": workload.Kind,
				"workload": workload.Workload, "container": workload.Container, "image": workload.Image,
			}, workload.Counts), workload.Sources))
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}
