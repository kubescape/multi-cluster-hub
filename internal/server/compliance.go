package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/frameworks"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/views"
)

const (
	maxFrameworkBody = 1 << 16
	// A framework object of the CLI or the backend carries its controls with their rules.
	maxImportBody = 16 << 20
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
					"name": framework.Name, "custom": framework.Custom, "score": framework.Score,
				})
			}
			items = append(items, map[string]any{
				"cluster": cluster.Cluster, "frameworks": frameworks,
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

func frameworkBody(service *frameworks.Service, framework hub.Framework) map[string]any {
	return map[string]any{
		"name": framework.Name, "description": framework.Description, "custom": framework.Custom,
		"controls": framework.ControlIDs, "unknownControls": service.UnknownControls(framework),
	}
}

// writeFrameworkError answers an error of the framework service.
func writeFrameworkError(w http.ResponseWriter, err error, action string) {
	var invalid *frameworks.InvalidError
	switch {
	case errors.As(err, &invalid):
		writeError(w, http.StatusBadRequest, invalid.Reason)
	case errors.Is(err, hub.ErrAlreadyExists):
		writeError(w, http.StatusConflict, "a framework of this name exists, bundled or custom, in any case")
	case errors.Is(err, frameworks.ErrBundled):
		writeError(w, http.StatusConflict, frameworks.ErrBundled.Error())
	case errors.Is(err, hub.ErrNotFound):
		writeError(w, http.StatusNotFound, "framework not found")
	default:
		logger.L().Error("cannot "+action, helpers.Error(err))
		writeError(w, http.StatusInternalServerError, "cannot "+action)
	}
}

func listFrameworks(service *frameworks.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		list, err := service.Frameworks(r.Context())
		if err != nil {
			writeFrameworkError(w, err, "read the frameworks")
			return
		}
		items := make([]map[string]any, 0, len(list))
		for _, framework := range list {
			items = append(items, frameworkBody(service, framework))
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

// frameworkRequest is the body of a create, or of a replace without the name.
type frameworkRequest struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Controls    []string `json:"controls"`
}

func decodeFrameworkRequest(w http.ResponseWriter, r *http.Request) (frameworkRequest, bool) {
	var request frameworkRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxFrameworkBody))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "the body is not a valid framework object: "+err.Error())
		return request, false
	}
	return request, true
}

func createFramework(service *frameworks.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		request, ok := decodeFrameworkRequest(w, r)
		if !ok {
			return
		}
		framework, err := service.Create(r.Context(), request.Name, request.Description, request.Controls)
		if err != nil {
			writeFrameworkError(w, err, "create the framework")
			return
		}
		writeJSON(w, http.StatusCreated, frameworkBody(service, framework))
	}
}

func importFramework(service *frameworks.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		object, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxImportBody))
		if err != nil {
			writeError(w, http.StatusBadRequest, "cannot read the body, which may have at most 16 MiB: "+err.Error())
			return
		}
		framework, err := service.Import(r.Context(), object)
		if err != nil {
			writeFrameworkError(w, err, "import the framework")
			return
		}
		writeJSON(w, http.StatusCreated, frameworkBody(service, framework))
	}
}

func getFramework(service *frameworks.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		framework, err := service.Get(r.Context(), r.PathValue("framework"))
		if err != nil {
			writeFrameworkError(w, err, "read the framework")
			return
		}
		writeJSON(w, http.StatusOK, frameworkBody(service, framework))
	}
}

func replaceFramework(service *frameworks.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		request, ok := decodeFrameworkRequest(w, r)
		if !ok {
			return
		}
		if request.Name != "" {
			writeError(w, http.StatusBadRequest, "name: a framework keeps its name; give it in the path only")
			return
		}
		framework, err := service.Replace(r.Context(), r.PathValue("framework"), request.Description, request.Controls)
		if err != nil {
			writeFrameworkError(w, err, "change the framework")
			return
		}
		writeJSON(w, http.StatusOK, frameworkBody(service, framework))
	}
}

func deleteFramework(service *frameworks.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := service.Delete(r.Context(), r.PathValue("framework")); err != nil {
			writeFrameworkError(w, err, "delete the framework")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func listControls(service *frameworks.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"version": service.Version(), "items": service.Controls()})
	}
}
