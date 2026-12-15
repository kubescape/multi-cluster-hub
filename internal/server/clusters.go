package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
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
	// ReconcileInterval is the cluster's own; the effective one falls back to the hub's default.
	ReconcileInterval          *string `json:"reconcileInterval"`
	EffectiveReconcileInterval string  `json:"effectiveReconcileInterval"`
}

// kindCount is the KindCount schema of the API.
type kindCount struct {
	Group    string `json:"group"`
	Version  string `json:"version"`
	Resource string `json:"resource"`
	Objects  int    `json:"objects"`
}

func newClusterBody(cluster hub.Cluster, defaultInterval time.Duration) clusterBody {
	body := clusterBody{ID: cluster.ID, Name: cluster.Name, Status: "Disconnected", SyncedKinds: []kindCount{},
		EffectiveReconcileInterval: clusters.FormatInterval(clusters.Interval(cluster, defaultInterval))}
	if cluster.PassInterval != nil {
		own := clusters.FormatInterval(*cluster.PassInterval)
		body.ReconcileInterval = &own
	}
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

func listClusters(registry hub.Registry, objects Objects, defaultInterval time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		registered, err := registry.List(r.Context())
		if err != nil {
			logger.L().Error("cannot list the clusters", helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot list the clusters")
			return
		}
		items := make([]clusterBody, 0, len(registered))
		for _, cluster := range registered {
			body := newClusterBody(cluster, defaultInterval)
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
func addCluster(registry hub.Registry, credentials hub.CredentialStore, settings Settings, defaultInterval time.Duration) http.HandlerFunc {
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
			"cluster":     newClusterBody(added.Cluster, defaultInterval),
			"credentials": map[string]string{"account": string(added.Cluster.ID), "accessKey": added.AccessKey},
			"helmCommand": added.HelmCommand,
		})
	}
}

// updateCluster applies a JSON merge patch to the settings of a cluster. An absent field stays as it is.
func updateCluster(registry hub.Registry, objects Objects, defaultInterval time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var patch map[string]json.RawMessage
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxClusterBody)).Decode(&patch); err != nil || patch == nil {
			writeError(w, http.StatusBadRequest, "the body is not a JSON object")
			return
		}
		interval, present := patch["reconcileInterval"]
		delete(patch, "reconcileInterval")
		if len(patch) > 0 {
			writeError(w, http.StatusBadRequest, slices.Min(slices.Collect(maps.Keys(patch)))+": not a setting of a cluster")
			return
		}
		var text *string
		if err := json.Unmarshal(interval, &text); present && err != nil {
			writeError(w, http.StatusBadRequest, `reconcileInterval: a string such as "30m", or null`)
			return
		}

		ctx, name := r.Context(), r.PathValue("cluster")
		service := clusters.New(registry, nil, nil)
		var (
			cluster hub.Cluster
			err     error
		)
		if present {
			cluster, err = service.SetInterval(ctx, name, text)
		} else {
			cluster, err = service.Get(ctx, name)
		}
		if errors.Is(err, clusters.ErrInvalidInterval) {
			writeError(w, http.StatusBadRequest, `reconcileInterval: whole seconds from "1s" to "24h", or "0" for only at connect`)
			return
		}
		if errors.Is(err, hub.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cluster not found")
			return
		}
		if err != nil {
			logger.L().Error("cannot change the cluster", helpers.String("cluster", name), helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot change the cluster")
			return
		}

		body := newClusterBody(cluster, defaultInterval)
		if err := body.addObjects(ctx, objects); err != nil {
			logger.L().Error("cannot count the objects of a cluster", helpers.String("cluster", name), helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot change the cluster")
			return
		}
		writeJSON(w, http.StatusOK, body)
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
