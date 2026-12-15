package views

import "testing"

func TestNamespaceFilterNamesClusterScopedResources(t *testing.T) {
	tests := []struct {
		filter, namespace string
		keeps             bool
	}{
		{filter: "", namespace: "", keeps: true},
		{filter: "", namespace: "default", keeps: true},
		{filter: "default", namespace: "default", keeps: true},
		{filter: "default", namespace: "", keeps: false},
		{filter: ClusterWide, namespace: "", keeps: true},
		{filter: ClusterWide, namespace: "default", keeps: false},
	}
	for _, tt := range tests {
		filter := Filter{Namespace: tt.filter}
		if got := filter.keeps(WorkloadVulnerabilities{Namespace: tt.namespace}); got != tt.keeps {
			t.Errorf("namespace filter %q keeps %q = %v, want %v", tt.filter, tt.namespace, got, tt.keeps)
		}
		if got := filter.keepsWorkload(workloadKey{Namespace: tt.namespace}); got != tt.keeps {
			t.Errorf("namespace filter %q keeps the workload in %q = %v, want %v", tt.filter, tt.namespace, got, tt.keeps)
		}
	}
}
