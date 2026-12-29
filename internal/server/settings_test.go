package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kubescape/backend/pkg/servicediscovery"
	v3 "github.com/kubescape/backend/pkg/servicediscovery/v3"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/sqlstoretest"
)

// newSettings returns real settings on a fresh SQLite file.
func newSettings(t *testing.T, configExternalAddress string) *sqlstore.Settings {
	t.Helper()
	return sqlstore.NewSettings(sqlstoretest.Migrated(t, sqlstoretest.SQLite), configExternalAddress)
}

// settingsCall sends a request to the settings endpoint and decodes a 200 answer.
func settingsCall(t *testing.T, handler http.Handler, method, body string) (int, settingsBody) {
	t.Helper()
	rec := call(handler, method, "/api/v1/settings", body)
	var got settingsBody
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("body %q: %v", rec.Body, err)
		}
	}
	return rec.Code, got
}

func TestSettings(t *testing.T) {
	t.Run("no address anywhere", func(t *testing.T) {
		handler := NewHandler(Options{Settings: newSettings(t, ""), HubToken: newHubToken(t, true)})
		status, got := settingsCall(t, handler, http.MethodGet, "")
		if status != http.StatusOK || got.ExternalAddress != nil || got.ExternalAddressSource != "config" {
			t.Errorf("GET = %d %+v, want 200, no address, source config", status, got)
		}
	})

	t.Run("address from the config file", func(t *testing.T) {
		handler := NewHandler(Options{Settings: newSettings(t, "hub.example.com"), HubToken: newHubToken(t, true)})
		status, got := settingsCall(t, handler, http.MethodGet, "")
		if status != http.StatusOK || got.ExternalAddress == nil || *got.ExternalAddress != "https://hub.example.com" || got.ExternalAddressSource != "config" {
			t.Errorf("GET = %d %+v, want 200, https://hub.example.com, source config", status, got)
		}
	})

	t.Run("put replaces the config value", func(t *testing.T) {
		handler := NewHandler(Options{Settings: newSettings(t, "hub.example.com"), HubToken: newHubToken(t, true)})
		for _, method := range []string{http.MethodPut, http.MethodGet} {
			status, got := settingsCall(t, handler, method, `{"externalAddress": "http://172.31.75.164:8765/"}`)
			if status != http.StatusOK || got.ExternalAddress == nil || *got.ExternalAddress != "http://172.31.75.164:8765" || got.ExternalAddressSource != "settings" {
				t.Errorf("%s = %d %+v, want 200, http://172.31.75.164:8765, source settings", method, status, got)
			}
		}
	})

	t.Run("put of an empty address goes back to the config value", func(t *testing.T) {
		handler := NewHandler(Options{Settings: newSettings(t, "hub.example.com"), HubToken: newHubToken(t, true)})
		if status, _ := settingsCall(t, handler, http.MethodPut, `{"externalAddress": "https://set.example.com"}`); status != http.StatusOK {
			t.Fatalf("PUT = %d, want 200", status)
		}
		for _, method := range []string{http.MethodPut, http.MethodGet} {
			status, got := settingsCall(t, handler, method, `{"externalAddress": ""}`)
			if status != http.StatusOK || got.ExternalAddress == nil || *got.ExternalAddress != "https://hub.example.com" || got.ExternalAddressSource != "config" {
				t.Errorf("%s = %d %+v, want 200, https://hub.example.com, source config", method, status, got)
			}
		}
	})

	t.Run("put of an empty address without a config value leaves none", func(t *testing.T) {
		handler := NewHandler(Options{Settings: newSettings(t, ""), HubToken: newHubToken(t, true)})
		settingsCall(t, handler, http.MethodPut, `{"externalAddress": "https://set.example.com"}`)
		status, got := settingsCall(t, handler, http.MethodPut, `{"externalAddress": ""}`)
		if status != http.StatusOK || got.ExternalAddress != nil || got.ExternalAddressSource != "config" {
			t.Errorf("PUT = %d %+v, want 200, no address, source config", status, got)
		}
	})

	t.Run("put rejects bad input", func(t *testing.T) {
		settings := newSettings(t, "hub.example.com")
		handler := NewHandler(Options{Settings: settings, HubToken: newHubToken(t, true)})
		for _, body := range []string{
			``,
			`not json`,
			`{}`,
			`{"externalAddress": null}`,
			`{"externalAddress": "ftp://hub.example.com"}`,
			`{"externalAddress": "https://hub.example.com/pa;th"}`,
			`{"externalAddress": "hub.example.com", "other": 1}`,
			`{"externalAddress": "` + strings.Repeat("a", maxSettingsBody) + `"}`,
		} {
			if status, _ := settingsCall(t, handler, http.MethodPut, body); status != http.StatusBadRequest {
				t.Errorf("PUT %.40q = %d, want %d", body, status, http.StatusBadRequest)
			}
		}
		if address, fromConfig, _ := settings.ExternalAddress(t.Context()); address != "hub.example.com" || !fromConfig {
			t.Errorf("a rejected PUT changed the address to %q", address)
		}
	})
}

// Member clusters must be told the new address as soon as it is set.
func TestServiceDiscoveryFollowsTheSetting(t *testing.T) {
	hub := httptest.NewServer(NewHandler(Options{Settings: newSettings(t, "https://old.example.com"), HubToken: newHubToken(t, true)}))
	defer hub.Close()

	request, err := http.NewRequest(http.MethodPut, hub.URL+"/api/v1/settings", strings.NewReader(`{"externalAddress": "https://new.example.com"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+testHubToken)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("PUT = %d", response.StatusCode)
	}

	client, err := v3.NewServiceDiscoveryClientV3(hub.URL)
	if err != nil {
		t.Fatal(err)
	}
	services, err := servicediscovery.GetServices(client)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := services.GetSynchronizerUrl(), "wss://new.example.com/synchronizer"; got != want {
		t.Errorf("synchronizer URL = %q, want %q", got, want)
	}
}
