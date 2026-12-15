package server

import (
	"net/http"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/views"
)

func listCompliance(compliance *views.Compliance) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		clusters, err := compliance.Summaries(r.Context(), filterOf(r), r.URL.Query()["framework"])
		if err != nil {
			logger.L().Error("cannot read compliance scores", helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot read compliance scores")
			return
		}
		items := make([]map[string]any, 0, len(clusters))
		for _, cluster := range clusters {
			frameworks := make([]map[string]any, 0, len(cluster.Frameworks))
			for _, framework := range cluster.Frameworks {
				frameworks = append(frameworks, map[string]any{
					"name": framework.Name, "score": framework.Score,
				})
			}
			items = append(items, map[string]any{
				"cluster": cluster.Cluster, "frameworks": frameworks,
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

// listFrameworks serves the bundled frameworks. Custom frameworks come with T5.9.
func listFrameworks(compliance *views.Compliance) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		frameworks := compliance.Frameworks()
		items := make([]map[string]any, 0, len(frameworks))
		for _, framework := range frameworks {
			items = append(items, map[string]any{
				"name": framework.Name, "description": "", "custom": false,
				"controls": framework.ControlIDs, "unknownControls": []string{},
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}
