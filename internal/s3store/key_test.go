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

func TestObjectKeyRoundTrip(t *testing.T) {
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
			got, err := objectKey(tt.key)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("objectKey() = %q, want %q", got, tt.want)
			}
			back, err := parseObjectKey(got)
			if err != nil {
				t.Fatal(err)
			}
			if back != tt.key {
				t.Errorf("parseObjectKey() = %+v, want %+v", back, tt.key)
			}
		})
	}
}

func TestObjectKeyRejectsBadInput(t *testing.T) {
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
			if got, err := objectKey(key); err == nil {
				t.Errorf("objectKey() = %q, want an error", got)
			}
		})
	}
}

func TestParseObjectKeyRejectsBadInput(t *testing.T) {
	for _, raw := range []string{
		"",
		"c/_core/v1/pods/default",
		"c/_core/v1/pods/default/web/extra",
		"c//v1/pods/default/web",
		"c/_core/v1/pods//web",
		"c/_core/v1/pods/default/",
		"c/_core/v1/pods/_other/web",
	} {
		if got, err := parseObjectKey(raw); err == nil {
			t.Errorf("parseObjectKey(%q) = %+v, want an error", raw, got)
		}
	}
}

func TestClusterPrefix(t *testing.T) {
	prefix, err := clusterPrefix("a")
	if err != nil {
		t.Fatal(err)
	}
	inA, _ := objectKey(hub.ObjectKey{Cluster: "a", Kind: pods, Namespace: "default", Name: "web"})
	inAB, _ := objectKey(hub.ObjectKey{Cluster: "ab", Kind: pods, Namespace: "default", Name: "web"})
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
