package main

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/kubescape/synchronizer/domain"
)

const storageGroup = "spdx.softwarecomposition.kubescape.io"

type kindSpec struct {
	kind       domain.Kind
	objectKind string
	patch      bool
	size       int // from a member's sync log
}

func spec(group, version, resource, objectKind string, patch bool, size int) *kindSpec {
	return &kindSpec{kind: domain.Kind{Group: group, Version: version, Resource: resource}, objectKind: objectKind, patch: patch, size: size}
}

var (
	namespaces          = spec("", "v1", "namespaces", "Namespace", true, 500)
	nodes               = spec("", "v1", "nodes", "Node", true, 5200)
	pods                = spec("", "v1", "pods", "Pod", true, 7200)
	services            = spec("", "v1", "services", "Service", true, 1000)
	serviceAccounts     = spec("", "v1", "serviceaccounts", "ServiceAccount", true, 400)
	configMaps          = spec("", "v1", "configmaps", "ConfigMap", true, 800)
	persistentVolumes   = spec("", "v1", "persistentvolumes", "PersistentVolume", true, 1100)
	deployments         = spec("apps", "v1", "deployments", "Deployment", true, 5000)
	statefulSets        = spec("apps", "v1", "statefulsets", "StatefulSet", true, 5500)
	daemonSets          = spec("apps", "v1", "daemonsets", "DaemonSet", true, 6300)
	replicaSets         = spec("apps", "v1", "replicasets", "ReplicaSet", true, 4800)
	jobs                = spec("batch", "v1", "jobs", "Job", true, 3500)
	cronJobs            = spec("batch", "v1", "cronjobs", "CronJob", true, 2500)
	roles               = spec("rbac.authorization.k8s.io", "v1", "roles", "Role", true, 900)
	roleBindings        = spec("rbac.authorization.k8s.io", "v1", "rolebindings", "RoleBinding", true, 700)
	clusterRoles        = spec("rbac.authorization.k8s.io", "v1", "clusterroles", "ClusterRole", true, 1500)
	clusterRoleBindings = spec("rbac.authorization.k8s.io", "v1", "clusterrolebindings", "ClusterRoleBinding", true, 700)
	networkPolicies     = spec("networking.k8s.io", "v1", "networkpolicies", "NetworkPolicy", true, 900)
	storageClasses      = spec("storage.k8s.io", "v1", "storageclasses", "StorageClass", true, 500)
	vulnSummaries       = spec(storageGroup, "v1beta1", "vulnerabilitymanifestsummaries", "VulnerabilityManifestSummary", false, 0)
	vulnManifests       = spec(storageGroup, "v1beta1", "vulnerabilitymanifests", "VulnerabilityManifest", false, 0)
	vexDocuments        = spec(storageGroup, "v1beta1", "openvulnerabilityexchangecontainers", "OpenVulnerabilityExchangeContainer", false, 2000)
	scanSummaries       = spec(storageGroup, "v1beta1", "workloadconfigurationscansummaries", "WorkloadConfigurationScanSummary", false, 0)
)

type object struct {
	spec            *kindSpec
	namespace       string
	name            string
	generation      int
	resourceVersion int
	workload        *workload
	image           string
	controls        int
}

type workload struct {
	namespace, name string
	// Vulnerability summaries name the kind in lower case, configuration scans as the cluster does.
	kind, scanKind string
}

type shape struct {
	workloads       int
	manifestBytes   int
	scanControls    []control
	summaryTemplate []byte
}

type control struct {
	ID          string  `json:"-"`
	Severity    string  `json:"severity"`
	ScoreFactor float64 `json:"scoreFactor"`
}

func loadShape(workloads, manifestKB int) (shape, error) {
	scan, err := os.ReadFile("internal/extract/testdata/workloadconfigurationscansummary.json")
	if err != nil {
		return shape{}, fmt.Errorf("run the load run from the root of the repository: %w", err)
	}
	var parsed struct {
		Spec struct {
			Controls map[string]struct {
				Severity control `json:"severity"`
			} `json:"controls"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(scan, &parsed); err != nil {
		return shape{}, err
	}
	s := shape{workloads: workloads, manifestBytes: manifestKB << 10}
	for id, c := range parsed.Spec.Controls {
		c.Severity.ID = id
		s.scanControls = append(s.scanControls, c.Severity)
	}
	slices.SortFunc(s.scanControls, func(a, b control) int { return strings.Compare(a.ID, b.ID) })
	if s.summaryTemplate, err = os.ReadFile("internal/extract/testdata/vulnerabilitymanifestsummary.json"); err != nil {
		return shape{}, err
	}
	return s, nil
}

func (s shape) objects() []*object {
	var list []*object
	add := func(spec *kindSpec, namespace, name string) *object {
		o := &object{spec: spec, namespace: namespace, name: name}
		list = append(list, o)
		return o
	}
	teams := max(2, s.workloads/10)
	nodeCount := max(3, s.workloads/25)
	for _, name := range []string{"default", "kube-system", "kube-public", "kubescape"} {
		add(namespaces, "", name)
	}
	for i := range nodeCount {
		add(nodes, "", fmt.Sprintf("node-%02d", i))
	}
	add(storageClasses, "", "standard")
	for i := range 80 {
		add(clusterRoles, "", fmt.Sprintf("system-role-%02d", i))
	}
	for i := range 70 {
		add(clusterRoleBindings, "", fmt.Sprintf("system-binding-%02d", i))
	}
	for i := range 7 {
		add(roles, "kubescape", fmt.Sprintf("kubescape-%d", i))
		add(roleBindings, "kubescape", fmt.Sprintf("kubescape-%d", i))
	}
	for i := range 9 {
		add(serviceAccounts, "kubescape", fmt.Sprintf("kubescape-%d", i))
	}
	for i := range 8 {
		add(services, "kubescape", fmt.Sprintf("kubescape-%d", i))
	}
	for i := range 5 {
		add(networkPolicies, "kubescape", fmt.Sprintf("kubescape-%d", i))
	}
	add(configMaps, "kubescape", "synchronizer")
	for i := range 16 {
		add(configMaps, "kubescape", fmt.Sprintf("kubescape-%02d", i))
	}
	for t := range teams {
		team := fmt.Sprintf("team-%02d", t)
		add(namespaces, "", team)
		add(networkPolicies, team, "default-deny")
		add(roles, team, "developer")
		add(roleBindings, team, "developers")
	}
	for i := range s.workloads / 10 {
		add(persistentVolumes, "", fmt.Sprintf("pv-%03d", i))
	}

	images := map[string]bool{}
	for i := range s.workloads {
		namespace, name := fmt.Sprintf("team-%02d", i%teams), fmt.Sprintf("app-%03d", i)
		owner, podCount := deployments, 2
		switch i % 10 {
		case 7:
			owner = statefulSets
		case 8:
			owner, podCount = daemonSets, nodeCount
		case 9:
			owner, podCount = cronJobs, 1
			add(jobs, namespace, name+"-1")
		default:
			add(replicaSets, namespace, name+"-old")
			add(replicaSets, namespace, name+"-new")
		}
		add(owner, namespace, name)
		if owner == deployments || owner == statefulSets {
			add(services, namespace, name)
		}
		w := &workload{namespace: namespace, kind: strings.ToLower(owner.objectKind), scanKind: owner.objectKind, name: name}
		for p := range podCount {
			add(pods, namespace, fmt.Sprintf("%s-%d", name, p))
		}
		add(serviceAccounts, w.namespace, w.name)
		add(configMaps, w.namespace, w.name)
		containers := []string{"app"}
		if i%2 == 1 {
			containers = append(containers, "proxy")
		}
		for _, container := range containers {
			image := fmt.Sprintf("registry.example.com/%s/%s:1.%d", w.namespace, w.name, i%7)
			if container == "proxy" {
				image = "docker.io/envoyproxy/envoy:v1.31.0"
			}
			name := w.kind + "-" + w.name + "-" + container
			summary := add(vulnSummaries, w.namespace, name)
			summary.workload, summary.image = w, image
			relevant := add(vulnManifests, w.namespace, name)
			relevant.image = image
			add(vexDocuments, w.namespace, name)
			if !images[image] {
				images[image] = true
				all := add(vulnManifests, "kubescape", manifestName(image))
				all.image = image
			}
		}
		scan := add(scanSummaries, w.namespace, w.kind+"-"+w.name)
		scan.workload, scan.controls = w, len(s.scanControls)
	}
	// Kubescape also scans the accounts and roles that workloads run as.
	for _, o := range slices.Clone(list) {
		switch o.spec {
		case serviceAccounts, roles, roleBindings, clusterRoles, clusterRoleBindings:
			kind := strings.ToLower(o.spec.objectKind)
			scan := add(scanSummaries, o.namespace, kind+"-"+o.name)
			scan.workload, scan.controls = &workload{namespace: o.namespace, kind: kind, scanKind: o.spec.objectKind, name: o.name}, 10
		}
	}
	for i, o := range list {
		o.resourceVersion = i + 1
	}
	return list
}

func manifestName(image string) string {
	return strings.NewReplacer("/", "-", ":", "-").Replace(image)
}

// syncedKinds tells the hub which kinds to expect, as the synchronizer's config map does.
func syncedKinds() string {
	var resources []map[string]string
	for _, spec := range []*kindSpec{namespaces, nodes, pods, services, serviceAccounts, configMaps, persistentVolumes,
		deployments, statefulSets, daemonSets, replicaSets, jobs, cronJobs, roles, roleBindings, clusterRoles,
		clusterRoleBindings, networkPolicies, storageClasses, vulnSummaries, vulnManifests, vexDocuments, scanSummaries} {
		resources = append(resources, map[string]string{"group": spec.kind.Group, "version": spec.kind.Version, "resource": spec.kind.Resource})
	}
	config, _ := json.Marshal(map[string]any{"inCluster": map[string]any{"resources": resources}})
	return string(config)
}

func number(seed ...string) uint32 {
	h := fnv.New32a()
	for _, s := range seed {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	return h.Sum32()
}

func padding(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("x", n)
}

func (s shape) render(cluster string, o *object) []byte {
	gen := strconv.Itoa(o.generation)
	meta := map[string]any{
		"name": o.name, "resourceVersion": strconv.Itoa(o.resourceVersion),
		"uid": fmt.Sprintf("%08x-0000-4000-8000-%012x", number(cluster, o.spec.kind.Resource, o.namespace, o.name), o.generation),
	}
	if o.namespace != "" {
		meta["namespace"] = o.namespace
	}
	result := map[string]any{"apiVersion": apiVersion(o.spec.kind), "kind": o.spec.objectKind, "metadata": meta}
	switch o.spec {
	case vulnSummaries:
		var summary map[string]any
		_ = json.Unmarshal(s.summaryTemplate, &summary)
		template := summary["metadata"].(map[string]any)
		labels := template["labels"].(map[string]any)
		labels["kubescape.io/workload-namespace"] = o.workload.namespace
		labels["kubescape.io/workload-kind"] = o.workload.kind
		labels["kubescape.io/workload-name"] = o.workload.name
		labels["kubescape.io/workload-container-name"] = o.name[strings.LastIndex(o.name, "-")+1:]
		annotations := template["annotations"].(map[string]any)
		annotations["kubescape.io/image-tag"] = o.image
		meta["labels"], meta["annotations"] = labels, annotations
		severities := map[string]any{}
		for i, severity := range []string{"critical", "high", "medium", "low", "negligible", "unknown"} {
			all := number(cluster, o.name, gen, severity) % uint32(4+4*i)
			severities[severity] = map[string]any{"all": all, "relevant": all / 3}
		}
		result["spec"] = map[string]any{"severities": severities, "vulnerabilitiesRef": map[string]any{
			"all":      map[string]string{"kind": "vulnerabilitymanifests", "namespace": "kubescape", "name": manifestName(o.image)},
			"relevant": map[string]string{"kind": "vulnerabilitymanifests", "namespace": o.namespace, "name": o.name},
		}}
	case scanSummaries:
		meta["labels"] = map[string]string{
			"kubescape.io/workload-api-group": "apps", "kubescape.io/workload-api-version": "v1",
			"kubescape.io/workload-kind": o.workload.scanKind, "kubescape.io/workload-name": o.workload.name,
			"kubescape.io/workload-namespace": o.workload.namespace,
		}
		controls := map[string]any{}
		severities := map[string]int{}
		for _, c := range s.scanControls[:o.controls] {
			status := "passed"
			switch roll := number(cluster, o.name, c.ID, gen) % 20; {
			case roll < 5:
				status = "failed"
				severities[strings.ToLower(c.Severity)]++
			case roll == 5:
				status = "skipped"
			}
			controls[c.ID] = map[string]any{
				"controlID": c.ID, "severity": c, "status": map[string]string{"status": status, "subStatus": "", "info": ""},
			}
		}
		result["spec"] = map[string]any{"controls": controls, "severities": severities}
	case vulnManifests:
		meta["annotations"] = map[string]string{"kubescape.io/image-tag": o.image}
		result["spec"] = map[string]any{"payload": map[string]string{"matches": padding(s.manifestBytes)}}
	default:
		meta["labels"] = map[string]string{"app.kubernetes.io/name": o.name}
		meta["annotations"] = map[string]string{"load-run/filler": padding(o.spec.size - 300)}
		result["status"] = map[string]any{"observedGeneration": o.generation}
		if o.spec == configMaps && o.name == "synchronizer" {
			result["data"] = map[string]string{"config.json": syncedKinds()}
		}
	}
	data, err := json.Marshal(result)
	if err != nil {
		panic(err)
	}
	return data
}

func apiVersion(kind domain.Kind) string {
	if kind.Group == "" {
		return kind.Version
	}
	return kind.Group + "/" + kind.Version
}
