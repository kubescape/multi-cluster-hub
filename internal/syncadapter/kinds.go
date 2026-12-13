package syncadapter

import (
	"encoding/json"
	"fmt"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

const (
	// The chart keeps the synchronizer's settings in this config map, and the synchronizer syncs it like any other.
	syncConfigName = "synchronizer"
	syncConfigKey  = "config.json"
	// A cluster that names more kinds than this is not believed.
	maxSyncedKinds = 200
	// No object can have this name, so the cluster answers that it is gone.
	placeholderName = "_hub-placeholder"
)

var configMaps = hub.Kind{Version: "v1", Resource: "configmaps"}

// syncedKinds reads the kinds a cluster syncs from the config map of its synchronizer.
// A config map without the settings gives no kinds.
func syncedKinds(configMap []byte) ([]hub.Kind, error) {
	var object struct {
		Data map[string]string `json:"data"`
	}
	if err := json.Unmarshal(configMap, &object); err != nil {
		return nil, err
	}
	settings, ok := object.Data[syncConfigKey]
	if !ok {
		return nil, nil
	}
	var parsed struct {
		InCluster struct {
			Resources []struct {
				Group    string `json:"group"`
				Version  string `json:"version"`
				Resource string `json:"resource"`
			} `json:"resources"`
		} `json:"inCluster"`
	}
	if err := json.Unmarshal([]byte(settings), &parsed); err != nil {
		return nil, fmt.Errorf("%s: %w", syncConfigKey, err)
	}
	resources := parsed.InCluster.Resources
	if len(resources) > maxSyncedKinds {
		return nil, fmt.Errorf("%s names %d kinds, more than %d", syncConfigKey, len(resources), maxSyncedKinds)
	}
	kinds := make([]hub.Kind, 0, len(resources))
	for _, resource := range resources {
		if resource.Version == "" || resource.Resource == "" {
			return nil, fmt.Errorf("%s names a kind without a version or a resource", syncConfigKey)
		}
		kinds = append(kinds, hub.Kind{Group: resource.Group, Version: resource.Version, Resource: resource.Resource})
	}
	return kinds, nil
}
