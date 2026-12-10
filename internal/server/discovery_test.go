package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kubescape/backend/pkg/servicediscovery"
	v3 "github.com/kubescape/backend/pkg/servicediscovery/v3"
)

// The tests read the answer with the client that member clusters use.
func TestServiceDiscovery(t *testing.T) {
	tests := []struct {
		externalAddress string
		want            string
	}{
		{externalAddress: "https://hub.example.com", want: "wss://hub.example.com/synchronizer"},
		{externalAddress: "hub.example.com:8443", want: "wss://hub.example.com:8443/synchronizer"},
		{externalAddress: "http://172.31.75.164:8765", want: "ws://172.31.75.164:8765/synchronizer"},
		{externalAddress: "https://x.y.z/ks-multi-hub/", want: "wss://x.y.z/ks-multi-hub/synchronizer"},
	}
	for _, tt := range tests {
		t.Run(tt.externalAddress, func(t *testing.T) {
			hub := httptest.NewServer(NewHandler(Options{Settings: newSettings(t, tt.externalAddress)}))
			defer hub.Close()
			client, err := v3.NewServiceDiscoveryClientV3(hub.URL)
			if err != nil {
				t.Fatal(err)
			}
			services, err := servicediscovery.GetServices(client)
			if err != nil {
				t.Fatal(err)
			}
			if got := services.GetSynchronizerUrl(); got != tt.want {
				t.Errorf("synchronizer URL = %q, want %q", got, tt.want)
			}
			others := []string{
				services.GetApiServerUrl(), services.GetReportReceiverHttpUrl(),
				services.GetMetricsUrl(), services.GetStorageUrl(),
			}
			for _, other := range others {
				if other != "" {
					t.Errorf("another service has the URL %q, want all empty", other)
				}
			}
		})
	}
}

func TestServiceDiscoveryWithoutExternalAddress(t *testing.T) {
	rec := httptest.NewRecorder()
	NewHandler(Options{Settings: newSettings(t, "")}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, v3.ServiceDiscoveryPathV3, nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] == "" {
		t.Errorf("body = %q, want a JSON error", rec.Body)
	}
}
