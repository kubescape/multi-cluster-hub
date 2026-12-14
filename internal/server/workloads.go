package server

import (
	"errors"
	"net/http"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/views"
)

func listFilterOptions(workloads *views.Workloads) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		options, err := workloads.Options(r.Context(), filterOf(r))
		if err != nil {
			logger.L().Error("cannot read the filter options", helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot read the filter options")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"clusters": options.Clusters, "namespaces": options.Namespaces, "kinds": options.Kinds,
			"workloads": options.Workloads, "containers": options.Containers,
		})
	}
}

func getWorkload(workloads *views.Workloads) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		instances, err := workloads.Workload(r.Context(), r.PathValue("name"), filterOf(r))
		if errors.Is(err, hub.ErrNotFound) {
			writeError(w, http.StatusNotFound, "no such workload")
			return
		}
		if err != nil {
			logger.L().Error("cannot read the workload", helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot read the workload")
			return
		}
		items := make([]map[string]any, 0, len(instances))
		for _, instance := range instances {
			containers := make([]map[string]any, 0, len(instance.Containers))
			for _, container := range instance.Containers {
				containers = append(containers, withSources(withSeverities(map[string]any{
					"container": container.Container, "image": container.Image,
				}, container.Counts), container.Sources))
			}
			items = append(items, map[string]any{
				"cluster": instance.Cluster, "namespace": instance.Namespace, "kind": instance.Kind,
				"workload": instance.Workload, "containers": containers,
				"complianceScore": instance.ComplianceScore,
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}
