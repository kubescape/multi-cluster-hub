package server

import (
	"net/http"
	"sync"

	"github.com/gobwas/ws"
	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/synchronizer/adapters"
	"github.com/kubescape/synchronizer/core"
	"github.com/kubescape/synchronizer/utils"
)

// syncHandler serves the websocket of one member cluster until the connection ends,
// with an adapter of its own. It is a port of synchronizationHandler in the
// synchronizer's cmd/server, which is not exported. It must run behind syncAuth,
// which provides the client identity. With messages set, the debug mode is on.
// Whatever arrives on the connection, pings included, counts as hearing from the cluster.
func syncHandler(newAdapter func() adapters.Adapter, registry hub.Registry, messages *messageLog) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, _, err := ws.UpgradeHTTP(r, w)
		if err != nil {
			logger.L().Warning("cannot upgrade the sync connection", helpers.Error(err))
			return
		}
		id := utils.ClientIdentifierFromContext(r.Context())
		if messages != nil {
			conn = messages.tap(conn, id)
		}
		conn = newHeardConn(r.Context(), conn, registry, hub.ClusterID(id.Account))
		defer conn.Close()

		// The adapter ends this connection through the closer, for example when a newer one replaces it.
		var closeOnce sync.Once
		ctx := utils.ContextWithConnectionCloser(r.Context(), func() { closeOnce.Do(func() { _ = conn.Close() }) })
		details := []helpers.IDetails{
			helpers.String("account", id.Account),
			helpers.String("cluster", id.Cluster),
			helpers.String("connection", id.ConnectionId),
		}

		synchronizer, err := core.NewSynchronizerServer(ctx, []adapters.Adapter{newAdapter()}, conn)
		if err != nil {
			logger.L().Error("cannot start the sync connection", append(details, helpers.Error(err))...)
			return
		}
		// Start returns when the connection ends, always with an error.
		err = synchronizer.Start(ctx)
		logger.L().Info("sync connection ended", append(details, helpers.Error(err))...)
		if err := synchronizer.Stop(ctx); err != nil {
			logger.L().Error("cannot stop the sync connection", append(details, helpers.Error(err))...)
		}
	})
}
