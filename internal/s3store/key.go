// Package s3store keeps the raw objects in an S3-compatible object store.
//
// Every stored version of an object is a blob of its own at
//
//	<cluster>/<group>/<version>/<resource>/<namespace>/<name>/<blob id>
//
// The core API group is written "_core" and a cluster-scoped object has the
// namespace "_cluster". No API group or namespace can start with "_", so the
// two cannot collide with real values, and every key has exactly seven segments.
package s3store

import (
	"fmt"
	"strings"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

const (
	coreGroup       = "_core"
	clusterScoped   = "_cluster"
	maxObjectKeyLen = 1024 // S3 limit, in bytes
)

// clusterPrefix is the prefix of every key of a cluster.
func clusterPrefix(cluster hub.ClusterID) (string, error) {
	if err := checkSegment("cluster", string(cluster)); err != nil {
		return "", err
	}
	return string(cluster) + "/", nil
}

func blobKey(key hub.ObjectKey, id string) (string, error) {
	group, namespace := key.Kind.Group, key.Namespace
	if group == "" {
		group = coreGroup
	} else if err := checkReservable("group", group); err != nil {
		return "", err
	}
	if namespace == "" {
		namespace = clusterScoped
	} else if err := checkReservable("namespace", namespace); err != nil {
		return "", err
	}
	segments := []struct{ field, value string }{
		{"cluster", string(key.Cluster)},
		{"version", key.Kind.Version},
		{"resource", key.Kind.Resource},
		{"name", key.Name},
		{"blob ID", id},
	}
	for _, s := range segments {
		if err := checkSegment(s.field, s.value); err != nil {
			return "", err
		}
	}
	formatted := strings.Join([]string{string(key.Cluster), group, key.Kind.Version, key.Kind.Resource, namespace, key.Name, id}, "/")
	if len(formatted) > maxObjectKeyLen {
		return "", fmt.Errorf("blob key is %d bytes, the limit is %d", len(formatted), maxObjectKeyLen)
	}
	return formatted, nil
}

func parseBlobKey(raw string) (hub.ObjectKey, string, error) {
	segments := strings.Split(raw, "/")
	if len(segments) != 7 {
		return hub.ObjectKey{}, "", fmt.Errorf("blob key %q has %d segments, want 7", raw, len(segments))
	}
	key := hub.ObjectKey{
		Cluster:   hub.ClusterID(segments[0]),
		Kind:      hub.Kind{Group: segments[1], Version: segments[2], Resource: segments[3]},
		Namespace: segments[4],
		Name:      segments[5],
	}
	if key.Kind.Group == coreGroup {
		key.Kind.Group = ""
	}
	if key.Namespace == clusterScoped {
		key.Namespace = ""
	}
	// Formatting again applies the same checks to a key that came from the store.
	formatted, err := blobKey(key, segments[6])
	if err != nil {
		return hub.ObjectKey{}, "", fmt.Errorf("blob key %q: %w", raw, err)
	}
	if formatted != raw {
		return hub.ObjectKey{}, "", fmt.Errorf("blob key %q is not in canonical form", raw)
	}
	return key, segments[6], nil
}

// checkReservable is checkSegment for the two segments that have a reserved "_" name.
func checkReservable(field, value string) error {
	if strings.HasPrefix(value, "_") {
		return fmt.Errorf("%s %q starts with the reserved \"_\"", field, value)
	}
	return checkSegment(field, value)
}

// checkSegment rejects values that would change the number of segments.
// Names come from member clusters.
func checkSegment(field, value string) error {
	switch {
	case value == "":
		return fmt.Errorf("%s is empty", field)
	case value == "." || value == "..":
		return fmt.Errorf("%s %q is not allowed", field, value)
	}
	for _, r := range value {
		if r == '/' || r < 0x20 || r == 0x7f {
			return fmt.Errorf("%s %q contains a slash or a control character", field, value)
		}
	}
	return nil
}
