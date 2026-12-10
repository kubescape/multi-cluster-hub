package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/synchronizer/core"
	"github.com/kubescape/synchronizer/domain"
)

// syncAuth admits a member cluster to the sync endpoint and puts its identity,
// with a new connection ID, in the request context for the synchronizer.
// It answers 401 only for wrong credentials: a 401 makes the client give up.
func syncAuth(credentials hub.CredentialStore, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		account := r.Header.Get(core.AccountHeader)
		accessKey := r.Header.Get(core.AccessKeyHeader)
		cluster := r.Header.Get(core.ClusterNameHeader)
		if account == "" || accessKey == "" || cluster == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		err := credentials.Verify(r.Context(), hub.ClusterID(account), accessKey)
		if errors.Is(err, hub.ErrUnauthorized) {
			logger.L().Warning("sync connection rejected",
				helpers.String("account", account), helpers.String("cluster", cluster))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if err != nil {
			logger.L().Error("cannot verify sync credentials", helpers.Error(err))
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}

		ctx := context.WithValue(r.Context(), domain.ContextKeyClientIdentifier, domain.ClientIdentifier{
			Account:        account,
			Cluster:        cluster,
			ConnectionId:   uuid.NewString(),
			ConnectionTime: time.Now(),
			HelmVersion:    r.Header.Get(core.HelmVersionHeader),
			SyncVersion:    r.Header.Get(core.VersionHeader),
			GitVersion:     r.Header.Get(core.GitVersionHeader),
			CloudProvider:  r.Header.Get(core.CloudProviderHeader),
			ClusterUID:     r.Header.Get(core.ClusterUIDHeader),
			ResourceGroup:  r.Header.Get(core.ResourceGroupHeader),
		})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
