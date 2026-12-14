package server

import (
	"net/http"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/views"
)

func listCompliance(compliance *views.Compliance) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		clusters, err := compliance.Summaries(r.Context(), filterOf(r))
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
