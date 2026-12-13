package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"sigs.k8s.io/yaml"
)

// Objects is the read side of hub.Ingester.
type Objects interface {
	Get(ctx context.Context, key hub.ObjectKey) ([]byte, error)
	List(ctx context.Context, cluster hub.ClusterID, kind hub.Kind) ([]hub.ObjectMeta, error)
	Counts(ctx context.Context, cluster hub.ClusterID) (map[hub.Kind]int, error)
	NewestSync(ctx context.Context, cluster hub.ClusterID) (time.Time, error)
}

// coreGroup stands for the core API group in a path, where a segment cannot be empty.
const coreGroup = "core"

// objectInfo is the ObjectInfo schema of the API.
type objectInfo struct {
	Namespace       string    `json:"namespace"`
	Name            string    `json:"name"`
	ResourceVersion string    `json:"resourceVersion"`
	SyncedAt        time.Time `json:"syncedAt"`
}

// rawKind reads the cluster and the kind of a raw path. It answers the
// request itself and returns false when there is no such cluster.
func rawKind(w http.ResponseWriter, r *http.Request, registry hub.Registry) (hub.ClusterID, hub.Kind, bool) {
	kind := hub.Kind{Group: r.PathValue("group"), Version: r.PathValue("version"), Resource: r.PathValue("resource")}
	if kind.Group == coreGroup {
		kind.Group = ""
	}
	clusters, err := registry.List(r.Context())
	if err != nil {
		logger.L().Error("cannot list the clusters", helpers.Error(err))
		writeError(w, http.StatusInternalServerError, "cannot look up the cluster")
		return "", kind, false
	}
	for _, cluster := range clusters {
		if cluster.Name == r.PathValue("cluster") {
			return cluster.ID, kind, true
		}
	}
	writeError(w, http.StatusNotFound, "no such cluster")
	return "", kind, false
}

func listObjects(registry hub.Registry, objects Objects) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cluster, kind, ok := rawKind(w, r, registry)
		if !ok {
			return
		}
		metas, err := objects.List(r.Context(), cluster, kind)
		if err != nil {
			logger.L().Error("cannot list the objects", helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot list the objects")
			return
		}
		namespace := r.URL.Query().Get("namespace")
		items := make([]objectInfo, 0, len(metas))
		for _, meta := range metas {
			if namespace != "" && meta.Key.Namespace != namespace {
				continue
			}
			items = append(items, objectInfo{meta.Key.Namespace, meta.Key.Name, meta.ResourceVersion, meta.SyncedAt.UTC()})
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

func getObject(registry hub.Registry, objects Objects) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		format := r.URL.Query().Get("format")
		if format != "" && format != "json" && format != "yaml" {
			writeError(w, http.StatusBadRequest, "format: use json or yaml")
			return
		}
		cluster, kind, ok := rawKind(w, r, registry)
		if !ok {
			return
		}
		key := hub.ObjectKey{Cluster: cluster, Kind: kind, Namespace: r.URL.Query().Get("namespace"), Name: r.PathValue("name")}
		object, err := objects.Get(r.Context(), key)
		if errors.Is(err, hub.ErrNotFound) {
			writeError(w, http.StatusNotFound, "no such object")
			return
		}
		if err != nil {
			logger.L().Error("cannot read the object", helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot read the object")
			return
		}
		contentType := "application/json"
		if format == "yaml" {
			if object, err = yaml.JSONToYAML(object); err != nil {
				logger.L().Error("cannot convert the object to YAML", helpers.Error(err))
				writeError(w, http.StatusInternalServerError, "cannot convert the object to YAML")
				return
			}
			contentType = "application/yaml"
		}
		w.Header().Set("Content-Type", contentType)
		// The object comes from a member cluster: a browser must not guess another type for it.
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(object)
	}
}
