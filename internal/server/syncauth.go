package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/synchronizer/core"
	"github.com/kubescape/synchronizer/domain"
	"github.com/kubescape/synchronizer/utils"
)

// MinClientVersion is the oldest synchronizer client the hub is tested with.
const MinClientVersion = "v0.0.175"

// syncAuth admits a member cluster to the sync endpoint and puts its identity,
// with a new connection ID, in the request context for the synchronizer.
// It answers 401 only for wrong credentials and 424 only for a client that is
// too old: both make the client give up. While a store fails it answers 503,
// and the client tries again with backoff.
func syncAuth(credentials hub.CredentialStore, registry hub.Registry, storeCheck func(context.Context) error, next http.Handler) http.Handler {
	outage := &storeOutage{}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		account := r.Header.Get(core.AccountHeader)
		accessKey := r.Header.Get(core.AccessKeyHeader)
		cluster := r.Header.Get(core.ClusterNameHeader)
		if account == "" || accessKey == "" || cluster == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		err := admit(r.Context(), credentials, registry, hub.ClusterID(account), accessKey, cluster)
		if errors.Is(err, hub.ErrUnauthorized) {
			logger.L().Warning("sync connection rejected",
				helpers.String("account", account), helpers.String("cluster", cluster))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if err != nil {
			outage.refuse(account, fmt.Errorf("verify sync credentials: %w", err))
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		// A missing or malformed version compares as older than any version.
		version := r.Header.Get(core.VersionHeader)
		if !utils.GreaterOrEqualVersion(version, MinClientVersion) {
			logger.L().Warning("sync connection rejected: the synchronizer is too old",
				helpers.String("account", account), helpers.String("cluster", cluster),
				helpers.String("version", version), helpers.String("oldest supported", MinClientVersion))
			w.WriteHeader(http.StatusFailedDependency)
			return
		}
		if storeCheck != nil {
			if err := storeCheck(r.Context()); err != nil {
				outage.refuse(account, err)
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		outage.end()

		ctx := context.WithValue(r.Context(), domain.ContextKeyClientIdentifier, domain.ClientIdentifier{
			Account:        account,
			Cluster:        cluster,
			ConnectionId:   uuid.NewString(),
			ConnectionTime: time.Now(),
			HelmVersion:    r.Header.Get(core.HelmVersionHeader),
			SyncVersion:    version,
			GitVersion:     r.Header.Get(core.GitVersionHeader),
			CloudProvider:  r.Header.Get(core.CloudProviderHeader),
			ClusterUID:     r.Header.Get(core.ClusterUIDHeader),
			ResourceGroup:  r.Header.Get(core.ResourceGroupHeader),
		})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// storeOutage logs when this process starts and stops refusing clusters for a failing store,
// not each refusal: a cluster tries again every few seconds.
type storeOutage struct {
	mu      sync.Mutex
	since   time.Time
	refused int
}

func (o *storeOutage) refuse(account string, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.refused++
	if !o.since.IsZero() {
		logger.L().Debug("sync connection refused: a store fails", helpers.String("account", account), helpers.Error(err))
		return
	}
	o.since = time.Now()
	logger.L().Warning("a store fails: sync connections are refused until it works again",
		helpers.String("account", account), helpers.Error(err))
}

func (o *storeOutage) end() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.since.IsZero() {
		return
	}
	logger.L().Info("the stores work again: sync connections are accepted",
		helpers.String("refused for", time.Since(o.since).Round(time.Second).String()), helpers.Int("refused connections", o.refused))
	o.since, o.refused = time.Time{}, 0
}

// admit returns ErrUnauthorized unless the access key is the cluster's and the
// cluster is registered under the name it reports.
func admit(ctx context.Context, credentials hub.CredentialStore, registry hub.Registry, id hub.ClusterID, accessKey, name string) error {
	if err := credentials.Verify(ctx, id, accessKey); err != nil {
		return err
	}
	registered, err := registry.Get(ctx, id)
	if errors.Is(err, hub.ErrNotFound) || (err == nil && registered.Name != name) {
		return hub.ErrUnauthorized
	}
	return err
}
