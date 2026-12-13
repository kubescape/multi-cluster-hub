package s3store

import (
	"strings"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

const cluster = hub.ClusterID("11111111-2222-3333-4444-555555555555")

var (
	summaries    = hub.Kind{Group: "spdx.softwarecomposition.kubescape.io", Version: "v1beta1", Resource: "vulnerabilitymanifestsummaries"}
	pods         = hub.Kind{Version: "v1", Resource: "pods"}
	nodes        = hub.Kind{Version: "v1", Resource: "nodes"}
	clusterRoles = hub.Kind{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterroles"}
)

func TestBlobKeyRoundTrip(t *testing.T) {
	tests := []struct {
		name string
		key  hub.ObjectKey
		want string
	}{
		{
			name: "namespaced object in a named group",
			key:  hub.ObjectKey{Cluster: cluster, Kind: summaries, Namespace: "payments", Name: "deployment-payments-api"},
			want: "11111111-2222-3333-4444-555555555555/spdx.softwarecomposition.kubescape.io/v1beta1/vulnerabilitymanifestsummaries/payments/deployment-payments-api",
		},
		{
			name: "namespaced object in the core group",
			key:  hub.ObjectKey{Cluster: cluster, Kind: pods, Namespace: "default", Name: "web-0"},
			want: "11111111-2222-3333-4444-555555555555/_core/v1/pods/default/web-0",
		},
		{
			name: "cluster-scoped object in the core group",
			key:  hub.ObjectKey{Cluster: cluster, Kind: nodes, Name: "node-1"},
			want: "11111111-2222-3333-4444-555555555555/_core/v1/nodes/_cluster/node-1",
		},
		{
			name: "cluster-scoped object with colons and dots in its name",
			key:  hub.ObjectKey{Cluster: cluster, Kind: clusterRoles, Name: "system:controller:job-controller.v1"},
			want: "11111111-2222-3333-4444-555555555555/rbac.authorization.k8s.io/v1/clusterroles/_cluster/system:controller:job-controller.v1",
		},
		{
			name: "object named like a reserved segment",
			key:  hub.ObjectKey{Cluster: cluster, Kind: clusterRoles, Name: "_cluster"},
			want: "11111111-2222-3333-4444-555555555555/rbac.authorization.k8s.io/v1/clusterroles/_cluster/_cluster",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := blobKey(tt.key, "b-1")
			if err != nil {
				t.Fatal(err)
			}
			if want := tt.want + "/b-1"; got != want {
				t.Errorf("blobKey() = %q, want %q", got, want)
			}
			back, id, err := parseBlobKey(got)
			if err != nil {
				t.Fatal(err)
			}
			if back != tt.key || id != "b-1" {
				t.Errorf("parseBlobKey() = %+v, %q, want %+v, b-1", back, id, tt.key)
			}
		})
	}
}

func TestBlobKeyRejectsBadInput(t *testing.T) {
	valid := hub.ObjectKey{Cluster: cluster, Kind: pods, Namespace: "default", Name: "web-0"}
	tests := []struct {
		name   string
		change func(*hub.ObjectKey)
	}{
		{"empty cluster", func(k *hub.ObjectKey) { k.Cluster = "" }},
		{"empty version", func(k *hub.ObjectKey) { k.Kind.Version = "" }},
		{"empty resource", func(k *hub.ObjectKey) { k.Kind.Resource = "" }},
		{"empty name", func(k *hub.ObjectKey) { k.Name = "" }},
		{"slash in name", func(k *hub.ObjectKey) { k.Name = "a/b" }},
		{"slash in namespace", func(k *hub.ObjectKey) { k.Namespace = "a/b" }},
		{"dot-dot name", func(k *hub.ObjectKey) { k.Name = ".." }},
		{"newline in name", func(k *hub.ObjectKey) { k.Name = "a\nb" }},
		{"reserved group", func(k *hub.ObjectKey) { k.Kind.Group = "_core" }},
		{"reserved namespace", func(k *hub.ObjectKey) { k.Namespace = "_cluster" }},
		{"too long", func(k *hub.ObjectKey) { k.Name = strings.Repeat("a", 1024) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key := valid
			tt.change(&key)
			if got, err := blobKey(key, "b-1"); err == nil {
				t.Errorf("blobKey() = %q, want an error", got)
			}
		})
	}
	for _, id := range []string{"", "a/b", ".."} {
		if got, err := blobKey(valid, id); err == nil {
			t.Errorf("blobKey() with the blob ID %q = %q, want an error", id, got)
		}
	}
}

func TestParseBlobKeyRejectsBadInput(t *testing.T) {
	for _, raw := range []string{
		"",
		"c/_core/v1/pods/default/web",
		"c/_core/v1/pods/default/web/b-1/extra",
		"c//v1/pods/default/web/b-1",
		"c/_core/v1/pods//web/b-1",
		"c/_core/v1/pods/default/web/",
		"c/_core/v1/pods/_other/web/b-1",
	} {
		if got, id, err := parseBlobKey(raw); err == nil {
			t.Errorf("parseBlobKey(%q) = %+v, %q, want an error", raw, got, id)
		}
	}
}

func TestClusterPrefix(t *testing.T) {
	prefix, err := clusterPrefix("a")
	if err != nil {
		t.Fatal(err)
	}
	inA, _ := blobKey(hub.ObjectKey{Cluster: "a", Kind: pods, Namespace: "default", Name: "web"}, "b-1")
	inAB, _ := blobKey(hub.ObjectKey{Cluster: "ab", Kind: pods, Namespace: "default", Name: "web"}, "b-1")
	if !strings.HasPrefix(inA, prefix) {
		t.Errorf("%q does not start with %q", inA, prefix)
	}
	if strings.HasPrefix(inAB, prefix) {
		t.Errorf("%q of another cluster starts with %q", inAB, prefix)
	}
	if _, err := clusterPrefix(""); err == nil {
		t.Error("clusterPrefix(\"\") succeeded, want an error")
	}
}
