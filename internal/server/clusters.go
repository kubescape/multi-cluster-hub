package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/config"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

const maxClusterBody = 4 << 10

// clusterName is the ClusterName schema of the API.
var clusterName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

const maxClusterNameLength = 63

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

// addCluster registers a member cluster and issues its access key. The key
// appears only in this response.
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
		if len(request.Name) > maxClusterNameLength || !clusterName.MatchString(request.Name) {
			writeError(w, http.StatusBadRequest, "name: use lower-case letters, digits and dashes, at most 63 characters")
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

		cluster, err := registry.Add(ctx, request.Name)
		if errors.Is(err, hub.ErrAlreadyExists) {
			writeError(w, http.StatusConflict, "a cluster with this name already exists")
			return
		}
		if err != nil {
			logger.L().Error("cannot add the cluster", helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot add the cluster")
			return
		}
		accessKey, err := credentials.Issue(ctx, cluster.ID)
		if err != nil {
			logger.L().Error("cannot issue credentials", helpers.Error(err))
			// Without a key the cluster could never connect, so do not keep it.
			if err := registry.Remove(ctx, cluster.ID); err != nil {
				logger.L().Error("cannot remove the cluster again", helpers.Error(err))
			}
			writeError(w, http.StatusInternalServerError, "cannot issue credentials")
			return
		}

		writeJSON(w, http.StatusCreated, map[string]any{
			"cluster":     newClusterBody(cluster),
			"credentials": map[string]string{"account": string(cluster.ID), "accessKey": accessKey},
			"helmCommand": helmCommand(externalAddress, cluster, accessKey),
		})
	}
}

// helmCommand connects a member cluster to the hub.
func helmCommand(externalAddress *url.URL, cluster hub.Cluster, accessKey string) string {
	// Member clusters cannot use a path in the address yet (kubescape/backend#70),
	// so they get the host only and fetch service discovery from its root.
	// A bare host means HTTPS, also to chart versions that cannot take a full URL.
	server := externalAddress.Host
	if externalAddress.Scheme == "http" {
		server = "http://" + externalAddress.Host
	}
	return strings.Join([]string{
		`helm upgrade --install kubescape kubescape/kubescape-operator \`,
		`  --namespace kubescape --create-namespace \`,
		`  --set clusterName=` + shellWord(cluster.Name) + ` \`,
		`  --set server=` + shellWord(server) + ` \`,
		`  --set account=` + shellWord(string(cluster.ID)) + ` \`,
		`  --set accessKey=` + shellWord(accessKey) + ` \`,
		`  --set capabilities.syncVulnerabilities=enable --set capabilities.syncConfigurationScanSummaries=enable --set synchronizer.readOnlyRBAC=true`,
	}, "\n")
}

var plainShellWord = regexp.MustCompile(`^[A-Za-z0-9._:/-]+$`)

// shellWord quotes a value for a POSIX shell when it needs it, such as an IPv6 address.
func shellWord(value string) string {
	if plainShellWord.MatchString(value) {
		return value
	}
	return `'` + strings.ReplaceAll(value, `'`, `'\''`) + `'`
}
