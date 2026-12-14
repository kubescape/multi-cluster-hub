package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/clusters"
	"github.com/kubescape/multi-cluster-hub/internal/config"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

const maxClusterBody = 4 << 10

// clusterBody is the Cluster schema of the API.
type clusterBody struct {
	ID          hub.ClusterID `json:"id"`
	Name        string        `json:"name"`
	Status      string        `json:"status"`
	LastSeen    *time.Time    `json:"lastSeen"`
	DataAsOf    *time.Time    `json:"dataAsOf"`
	ObjectCount int           `json:"objectCount"`
	SyncedKinds []kindCount   `json:"syncedKinds"`
}

// kindCount is the KindCount schema of the API.
type kindCount struct {
	Group    string `json:"group"`
	Version  string `json:"version"`
	Resource string `json:"resource"`
	Objects  int    `json:"objects"`
}

func newClusterBody(cluster hub.Cluster) clusterBody {
	body := clusterBody{ID: cluster.ID, Name: cluster.Name, Status: "Disconnected", SyncedKinds: []kindCount{}}
	if cluster.Connected {
		body.Status = "Connected"
	}
	if !cluster.LastSeen.IsZero() {
		lastSeen := cluster.LastSeen.UTC()
		body.LastSeen = &lastSeen
	}
	return body
}

// addObjects fills in what the cluster synced.
func (body *clusterBody) addObjects(ctx context.Context, objects Objects) error {
	counts, err := objects.Counts(ctx, body.ID)
	if err != nil {
		return err
	}
	for kind, count := range counts {
		body.ObjectCount += count
		body.SyncedKinds = append(body.SyncedKinds, kindCount{kind.Group, kind.Version, kind.Resource, count})
	}
	slices.SortFunc(body.SyncedKinds, func(a, b kindCount) int {
		return cmp.Or(cmp.Compare(a.Group, b.Group), cmp.Compare(a.Version, b.Version), cmp.Compare(a.Resource, b.Resource))
	})
	newest, err := objects.NewestSync(ctx, body.ID)
	if err != nil {
		return err
	}
	if !newest.IsZero() {
		newest = newest.UTC()
		body.DataAsOf = &newest
	}
	return nil
}

func listClusters(registry hub.Registry, objects Objects) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		clusters, err := registry.List(r.Context())
		if err != nil {
			logger.L().Error("cannot list the clusters", helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot list the clusters")
			return
		}
		items := make([]clusterBody, 0, len(clusters))
		for _, cluster := range clusters {
			body := newClusterBody(cluster)
			if err := body.addObjects(r.Context(), objects); err != nil {
				logger.L().Error("cannot count the objects of a cluster", helpers.String("cluster", cluster.Name), helpers.Error(err))
				writeError(w, http.StatusInternalServerError, "cannot list the clusters")
				return
			}
			items = append(items, body)
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

// addCluster registers a member cluster and issues its access key.
func addCluster(registry hub.Registry, credentials hub.CredentialStore, settings Settings) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Name string `json:"name"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxClusterBody))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil {
			writeError(w, http.StatusBadRequest, "the body is not a valid cluster object")
			return
		}

		ctx := r.Context()
		address, _, err := settings.ExternalAddress(ctx)
		if err != nil {
			logger.L().Error("cannot read the settings", helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot read the settings")
			return
		}
		externalAddress, err := config.ParseExternalAddress(address)
		if address == "" || err != nil {
			writeError(w, http.StatusConflict, "set the hub's external address before adding a cluster")
			return
		}

		added, err := clusters.New(registry, credentials, nil).Add(ctx, request.Name, externalAddress)
		if errors.Is(err, clusters.ErrInvalidName) {
			writeError(w, http.StatusBadRequest, "name: use lower-case letters, digits and dashes, at most 63 characters")
			return
		}
		if errors.Is(err, hub.ErrAlreadyExists) {
			writeError(w, http.StatusConflict, "a cluster with this name already exists")
			return
		}
		if err != nil {
			logger.L().Error("cannot add the cluster", helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot add the cluster")
			return
		}

		writeJSON(w, http.StatusCreated, map[string]any{
			"cluster":     newClusterBody(added.Cluster),
			"credentials": map[string]string{"account": string(added.Cluster.ID), "accessKey": added.AccessKey},
			"helmCommand": added.HelmCommand,
		})
	}
}

func removeCluster(registry hub.Registry, credentials hub.CredentialStore, objects hub.Ingester) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		purge, err := strconv.ParseBool(r.URL.Query().Get("purge"))
		if r.URL.Query().Get("purge") != "" && err != nil {
			writeError(w, http.StatusBadRequest, "purge: use true or false")
			return
		}
		if !purge {
			writeError(w, http.StatusBadRequest, "purge=true is required; removal never leaves orphaned data")
			return
		}

		err = clusters.New(registry, credentials, objects).Remove(r.Context(), r.PathValue("cluster"), true)
		if errors.Is(err, hub.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cluster not found")
			return
		}
		if err != nil {
			logger.L().Error("cannot remove the cluster", helpers.String("cluster", r.PathValue("cluster")), helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot remove the cluster")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
