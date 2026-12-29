package server

import (
	"bytes"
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

func frameworkBody(catalogue *frameworks.Catalogue, framework hub.Framework) map[string]any {
	return map[string]any{
		"name": framework.Name, "description": framework.Description, "custom": framework.Custom,
		"controls": framework.ControlIDs, "unknownControls": catalogue.UnknownControls(framework),
	}
}

// writeFramework answers a framework with its controls that the catalogue in use does not have.
func writeFramework(w http.ResponseWriter, r *http.Request, service *frameworks.Service, status int, framework hub.Framework) {
	catalogue, err := service.Catalogue(r.Context())
	if err != nil {
		writeFrameworkError(w, err, "read the regolibrary catalogue")
		return
	}
	writeJSON(w, status, frameworkBody(catalogue, framework))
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
		catalogue, err := service.Catalogue(r.Context())
		if err != nil {
			writeFrameworkError(w, err, "read the regolibrary catalogue")
			return
		}
		items := make([]map[string]any, 0, len(list))
		for _, framework := range list {
			items = append(items, frameworkBody(catalogue, framework))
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
		writeFramework(w, r, service, http.StatusCreated, framework)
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
		writeFramework(w, r, service, http.StatusCreated, framework)
	}
}

func getFramework(service *frameworks.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		framework, err := service.Get(r.Context(), r.PathValue("framework"))
		if err != nil {
			writeFrameworkError(w, err, "read the framework")
			return
		}
		writeFramework(w, r, service, http.StatusOK, framework)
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
		writeFramework(w, r, service, http.StatusOK, framework)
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

// catalogueBody says which regolibrary catalogue is in use and where it came from.
func catalogueBody(service *frameworks.Service, catalogue *frameworks.Catalogue) map[string]any {
	body := map[string]any{"version": catalogue.Version, "bundled": catalogue.Bundled, "loading": service.Loading()}
	if !catalogue.Bundled {
		body["url"], body["loadedAt"], body["generation"] = catalogue.URL, catalogue.LoadedAt, catalogue.Generation
	}
	return body
}

func listControls(service *frameworks.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		catalogue, err := service.Catalogue(r.Context())
		if err != nil {
			writeFrameworkError(w, err, "read the regolibrary catalogue")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"version": catalogue.Version, "catalogue": catalogueBody(service, catalogue), "items": catalogue.Controls(),
		})
	}
}

func reloadCatalogue(service *frameworks.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Version string `json:"version"`
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxFrameworkBody))
		if err == nil && len(bytes.TrimSpace(body)) > 0 {
			decoder := json.NewDecoder(bytes.NewReader(body))
			decoder.DisallowUnknownFields()
			err = decoder.Decode(&request)
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, "the body is not a valid reload request: "+err.Error())
			return
		}
		catalogue, replaced, err := service.Reload(r.Context(), request.Version)
		var invalid *frameworks.InvalidError
		var failed *frameworks.LoadError
		switch {
		case errors.As(err, &invalid):
			writeError(w, http.StatusBadRequest, invalid.Reason)
		case errors.Is(err, frameworks.ErrLoadingOff):
			writeError(w, http.StatusConflict, err.Error())
		case errors.As(err, &failed):
			logger.L().Warning("cannot load the regolibrary catalogue", helpers.Error(err))
			writeError(w, http.StatusBadGateway, err.Error())
		case err != nil:
			writeFrameworkError(w, err, "store the regolibrary catalogue")
		default:
			writeJSON(w, http.StatusOK, map[string]any{"catalogue": catalogueBody(service, catalogue), "replaced": replaced})
		}
	}
}
