package server

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/config"
)

// Settings are the hub settings that can change at run time.
type Settings interface {
	// ExternalAddress returns "" when there is none. fromConfig tells whether
	// the value comes from the hub's config file.
	ExternalAddress(ctx context.Context) (address string, fromConfig bool, err error)
	SetExternalAddress(ctx context.Context, address string) error
	// ClearExternalAddress makes the config file's value apply again.
	ClearExternalAddress(ctx context.Context) error
}

const maxSettingsBody = 4 << 10

// settingsBody is the Settings schema of the API.
type settingsBody struct {
	ExternalAddress       *string `json:"externalAddress"`
	ExternalAddressSource string  `json:"externalAddressSource"`
}

func writeSettings(w http.ResponseWriter, r *http.Request, settings Settings) {
	address, fromConfig, err := settings.ExternalAddress(r.Context())
	if err != nil {
		logger.L().Error("cannot read the settings", helpers.Error(err))
		writeError(w, http.StatusInternalServerError, "cannot read the settings")
		return
	}
	body := settingsBody{ExternalAddressSource: "settings"}
	if fromConfig {
		body.ExternalAddressSource = "config"
	}
	if address != "" {
		// A config value may lack the scheme. The API always shows it.
		if u, err := config.ParseExternalAddress(address); err == nil {
			address = u.String()
		}
		body.ExternalAddress = &address
	}
	writeJSON(w, http.StatusOK, body)
}

func getSettings(settings Settings) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeSettings(w, r, settings)
	}
}

func updateSettings(settings Settings) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			// A pointer, so that a missing field stays an error and only "" clears.
			ExternalAddress *string `json:"externalAddress"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSettingsBody))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil {
			writeError(w, http.StatusBadRequest, "the body is not a valid settings object")
			return
		}
		if request.ExternalAddress == nil {
			writeError(w, http.StatusBadRequest, "externalAddress is missing")
			return
		}
		if *request.ExternalAddress == "" {
			if err := settings.ClearExternalAddress(r.Context()); err != nil {
				logger.L().Error("cannot store the settings", helpers.Error(err))
				writeError(w, http.StatusInternalServerError, "cannot store the settings")
				return
			}
			writeSettings(w, r, settings)
			return
		}
		address, err := config.ParseExternalAddress(*request.ExternalAddress)
		if err != nil {
			writeError(w, http.StatusBadRequest, "externalAddress: "+err.Error())
			return
		}
		if err := settings.SetExternalAddress(r.Context(), address.String()); err != nil {
			logger.L().Error("cannot store the settings", helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot store the settings")
			return
		}
		writeSettings(w, r, settings)
	}
}
