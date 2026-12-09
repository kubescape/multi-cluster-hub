// Package hubtest holds the contract tests that every implementation of the
// hub interfaces must pass.
package hubtest

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

var (
	pods  = hub.Kind{Version: "v1", Resource: "pods"}
	nodes = hub.Kind{Version: "v1", Resource: "nodes"}
)

// Checksum stands in for the clusters' hash in tests: SHA-256 of the object with sorted keys.
func Checksum(object []byte) (string, error) {
	var parsed any
	if err := json.Unmarshal(object, &parsed); err != nil {
		return "", err
	}
	canonical, err := json.Marshal(parsed)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

func key(cluster hub.ClusterID, kind hub.Kind, namespace, name string) hub.ObjectKey {
	return hub.ObjectKey{Cluster: cluster, Kind: kind, Namespace: namespace, Name: name}
}

func object(name, resourceVersion, value string) []byte {
	return fmt.Appendf(nil, `{"metadata":{"name":%q,"resourceVersion":%q},"data":{"k":%q}}`, name, resourceVersion, value)
}

func sortKeys(keys []hub.ObjectKey) []hub.ObjectKey {
	slices.SortFunc(keys, func(a, b hub.ObjectKey) int { return cmp.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
	return keys
}

func mustChecksum(t *testing.T, object []byte) string {
	t.Helper()
	checksum, err := Checksum(object)
	if err != nil {
		t.Fatal(err)
	}
	return checksum
}

func noError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
