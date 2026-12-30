package server

import (
	"net/http"

	"github.com/kubescape/backend/pkg/servicediscovery"
	v3 "github.com/kubescape/backend/pkg/servicediscovery/v3"
	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/config"
)

// synchronizerPath is where member clusters open the synchronizer websocket.
const synchronizerPath = "/synchronizer"

func synchronizerURL(externalAddress string) (string, error) {
	u, err := config.ParseExternalAddress(externalAddress)
	if err != nil {
		return "", err
	}
	if u.Scheme == "http" {
		u.Scheme = "ws"
	} else {
		u.Scheme = "wss"
	}
	u.Path += synchronizerPath
	return u.String(), nil
}

// serviceDiscovery tells member clusters where the synchronizer is. The other
// services of a Kubescape backend stay empty: the hub does not have them.
// The library's server caches its first answer, and the external address can change, so each request gets a new one.
func serviceDiscovery(settings Settings) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		externalAddress, _, err := settings.ExternalAddress(r.Context())
		if err != nil {
			logger.L().Error("cannot read the settings", helpers.Error(err))
			writeError(w, http.StatusServiceUnavailable, "cannot read the hub's external address")
			return
		}
		if externalAddress == "" {
			writeError(w, http.StatusServiceUnavailable, "the hub has no external address yet")
			return
		}
		url, err := synchronizerURL(externalAddress)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "the hub's external address is not valid")
			return
		}
		servicediscovery.WriteServiceDiscoveryResponse(w, v3.NewServiceDiscoveryServerV3(v3.ServicesV3{SynchronizerUrl: url}))
	}
}
