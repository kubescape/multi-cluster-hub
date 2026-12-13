package syncadapter

import (
	"slices"
	"strings"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

func TestSyncedKinds(t *testing.T) {
	configMap := func(settings string) []byte {
		return []byte(`{"metadata":{"name":"synchronizer"},"data":{"config.json":` + settings + `}}`)
	}
	kinds, err := syncedKinds(configMap(`"{\"inCluster\":{\"namespace\":\"kubescape\",\"resources\":[` +
		`{\"group\":\"\",\"version\":\"v1\",\"resource\":\"pods\",\"strategy\":\"patch\"},` +
		`{\"group\":\"apps\",\"version\":\"v1\",\"resource\":\"deployments\",\"strategy\":\"copy\"}]}}"`))
	want := []hub.Kind{{Version: "v1", Resource: "pods"}, {Group: "apps", Version: "v1", Resource: "deployments"}}
	if err != nil || !slices.Equal(kinds, want) {
		t.Errorf("syncedKinds() = %v, %v, want %v", kinds, err, want)
	}

	for name, object := range map[string][]byte{
		"no settings":  []byte(`{"metadata":{"name":"synchronizer"},"data":{"other":"x"}}`),
		"no data":      []byte(`{"metadata":{"name":"synchronizer"}}`),
		"no resources": configMap(`"{\"inCluster\":{}}"`),
	} {
		if kinds, err := syncedKinds(object); err != nil || len(kinds) != 0 {
			t.Errorf("%s: syncedKinds() = %v, %v, want no kinds", name, kinds, err)
		}
	}

	tooMany := strings.Repeat(`{\"version\":\"v1\",\"resource\":\"pods\"},`, maxSyncedKinds) + `{\"version\":\"v1\",\"resource\":\"pods\"}`
	for name, object := range map[string][]byte{
		"not JSON":              []byte(`not JSON`),
		"settings not JSON":     configMap(`"not JSON"`),
		"settings not a string": configMap(`{"inCluster":{}}`),
		"kind without version":  configMap(`"{\"inCluster\":{\"resources\":[{\"resource\":\"pods\"}]}}"`),
		"kind without resource": configMap(`"{\"inCluster\":{\"resources\":[{\"version\":\"v1\"}]}}"`),
		"too many kinds":        configMap(`"{\"inCluster\":{\"resources\":[` + tooMany + `]}}"`),
	} {
		if kinds, err := syncedKinds(object); err == nil {
			t.Errorf("%s: syncedKinds() = %v, want an error", name, kinds)
		}
	}
}
