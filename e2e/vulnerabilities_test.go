//go:build e2e

package e2e

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

var scanTimeout = flag.Duration("scan-timeout", 15*time.Minute, "how long the member cluster may take to scan its images and send the results")

const (
	vulnerabilityKinds = "/api/v1/raw/" + clusterName + "/spdx.softwarecomposition.kubescape.io/v1beta1/"
	// The chart's default excludeNamespaces keeps its own namespace and kube-system
	// out of the scans, so the test brings a workload to scan.
	scannedNamespace = "hub-e2e-vuln"
	scannedImage     = "docker.io/library/alpine:3.20"
)

// getJSON reads a JSON answer of the hub's API.
func getJSON(url string, into any) error {
	response, err := hubCall(http.MethodGet, url, "")
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: status %d", url, response.StatusCode)
	}
	return json.NewDecoder(response.Body).Decode(into)
}

// A member cluster that runs the Helm command of the hub sends the results of
// its vulnerability scans: the hub holds the manifests and the summary of a
// workload, its API returns the summary with its severities, and its index has
// the row derived from the summary.
func TestVulnerabilityResultsReachTheHub(t *testing.T) {
	newNamespace(t, scannedNamespace)
	mustKubectl(t, "create", "deployment", "scanned", "--namespace", scannedNamespace, "--image", scannedImage, "--", "sleep", "infinity")
	mustKubectl(t, "rollout", "status", "deployment/scanned", "--namespace", scannedNamespace, "--timeout", "5m")

	running := startHub(t, *syncDebugLog)
	connectCluster(t, running)

	// kubevuln is ready once it has its vulnerability database. The scheduler's job
	// then asks the operator for a scan of every workload.
	for _, deployment := range []string{"storage", "operator", "kubevuln"} {
		mustKubectl(t, "rollout", "status", "deployment/"+deployment, "--namespace", namespace, "--timeout", scanTimeout.String())
	}
	mustKubectl(t, "create", "job", "hub-e2e-scan", "--namespace", namespace, "--from", "cronjob/kubevuln-scheduler")
	t.Cleanup(func() {
		if out, err := exec.Command("kubectl", "delete", "job", "hub-e2e-scan", "--namespace", namespace, "--ignore-not-found").CombinedOutput(); err != nil {
			t.Errorf("cannot delete the scan job: %v\n%s", err, out)
		}
	})

	type objects struct {
		Items []struct{ Namespace, Name string }
	}
	var summaries, manifests objects
	deadline := time.Now().Add(*scanTimeout)
	for len(summaries.Items) == 0 || len(manifests.Items) == 0 {
		err := getJSON(running.url+vulnerabilityKinds+"vulnerabilitymanifestsummaries?namespace="+scannedNamespace, &summaries)
		if err == nil {
			err = getJSON(running.url+vulnerabilityKinds+"vulnerabilitymanifests", &manifests)
		}
		if time.Now().After(deadline) {
			t.Log(kubectl("get", "pods", "--namespace", namespace))
			t.Log(kubectl("logs", "--namespace", namespace, "deployment/kubevuln", "--tail", "30"))
			t.Log(kubectl("logs", "--namespace", namespace, "deployment/synchronizer", "--tail", "30"))
			t.Fatalf("after %s the hub holds %d summaries of %s and %d manifests (%v), want some of each",
				*scanTimeout, len(summaries.Items), scannedNamespace, len(manifests.Items), err)
		}
		time.Sleep(5 * time.Second)
	}

	first := summaries.Items[0]
	type objectRef struct{ Group, Version, Resource, Namespace, Name string }
	var summary struct {
		Kind string
		Spec struct {
			Severities         map[string]map[string]int
			VulnerabilitiesRef struct{ All, Relevant objectRef }
		}
	}
	if err := getJSON(running.url+vulnerabilityKinds+"vulnerabilitymanifestsummaries/"+first.Name+"?namespace="+first.Namespace, &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Kind != "VulnerabilityManifestSummary" {
		t.Errorf("the object %s/%s has the kind %q, want VulnerabilityManifestSummary", first.Namespace, first.Name, summary.Kind)
	}
	// The cluster leaves out a `relevant` counter that is zero, so only `all` is sure to be there.
	for _, severity := range []string{"critical", "high", "medium", "low", "negligible", "unknown"} {
		if _, ok := summary.Spec.Severities[severity]["all"]; !ok {
			t.Errorf("the summary %s/%s lacks the %s counter: %v", first.Namespace, first.Name, severity, summary.Spec.Severities)
		}
	}
	t.Logf("the hub holds the summary %s/%s with %v, and %d manifests", first.Namespace, first.Name, summary.Spec.Severities, len(manifests.Items))

	// The row derived from the summary names the workload container and repeats its counts.
	var clusters struct{ Items []struct{ ID, Name string } }
	if err := getJSON(running.url+"/api/v1/clusters", &clusters); err != nil || len(clusters.Items) != 1 {
		t.Fatalf("clusters of the hub = %+v (%v), want only %s", clusters.Items, err, clusterName)
	}
	rows, err := running.index(t).Rows(t.Context(), hub.ClusterID(clusters.Items[0].ID), "vuln_summaries")
	if err != nil {
		t.Fatal(err)
	}
	// The cluster may run other workloads, and the hub rightly holds their rows too.
	rows = slices.DeleteFunc(rows, func(row hub.Row) bool { return row.Values["workload_namespace"] != scannedNamespace })
	want := map[string]any{
		"workload_namespace": scannedNamespace, "workload_kind": "deployment", "workload_name": "scanned",
		"container": "alpine", "image": scannedImage,
		"all_ref_namespace": summary.Spec.VulnerabilitiesRef.All.Namespace, "all_ref_name": summary.Spec.VulnerabilitiesRef.All.Name,
		"relevant_ref_namespace": summary.Spec.VulnerabilitiesRef.Relevant.Namespace, "relevant_ref_name": summary.Spec.VulnerabilitiesRef.Relevant.Name,
	}
	for _, severity := range []string{"critical", "high", "medium", "low", "negligible", "unknown"} {
		want[severity+"_all"] = int64(summary.Spec.Severities[severity]["all"])
		want[severity+"_relevant"] = int64(summary.Spec.Severities[severity]["relevant"])
	}
	if len(rows) != len(summaries.Items) || !slices.ContainsFunc(rows, func(row hub.Row) bool { return reflect.DeepEqual(row.Values, want) }) {
		t.Errorf("derived rows = %v, want one per summary (%d), one of them %v", rows, len(summaries.Items), want)
	}

	// The API shows the workload container, and the cluster's totals include its counts.
	type counts map[string]int
	var workloads struct {
		Items []struct {
			Cluster, Namespace, Kind, Workload, Container, Image string
			High, Medium                                         counts
		}
	}
	path := "/api/v1/vulnerabilities/workloads?cluster=" + clusterName + "&namespace=" + scannedNamespace
	if err := getJSON(running.url+path, &workloads); err != nil {
		t.Fatal(err)
	}
	all := summary.Spec.Severities
	if len(workloads.Items) != 1 {
		t.Fatalf("GET %s returns %+v, want the one container of the workload", path, workloads.Items)
	}
	if w := workloads.Items[0]; w.Cluster != clusterName || w.Namespace != scannedNamespace || w.Kind != "deployment" || w.Workload != "scanned" ||
		w.Container != "alpine" || w.Image != scannedImage || w.High["all"] != all["high"]["all"] || w.Medium["all"] != all["medium"]["all"] {
		t.Errorf("GET %s returns %+v, want the scanned workload with the counts %v", path, w, all)
	}
	var totals struct {
		Items []struct {
			Cluster      string
			High, Medium counts
		}
	}
	if err := getJSON(running.url+"/api/v1/vulnerabilities", &totals); err != nil {
		t.Fatal(err)
	}
	if len(totals.Items) != 1 || totals.Items[0].Cluster != clusterName ||
		totals.Items[0].High["all"] < all["high"]["all"] || totals.Items[0].Medium["all"] < all["medium"]["all"] {
		t.Errorf("GET /api/v1/vulnerabilities returns %+v, want the cluster with at least the counts %v", totals.Items, all)
	}

	var instances struct {
		Items []struct {
			Cluster, Namespace, Kind, Workload string
			Containers                         []struct {
				Container, Image   string
				High, Medium       counts
				SummaryRef         objectRef
				VulnerabilitiesRef struct{ All, Relevant *objectRef }
			}
		}
	}
	if err := getJSON(running.url+"/api/v1/workloads/scanned", &instances); err != nil {
		t.Fatal(err)
	}
	if len(instances.Items) != 1 || len(instances.Items[0].Containers) != 1 {
		t.Fatalf("GET /api/v1/workloads/scanned returns %+v, want the workload with its one container", instances.Items)
	}
	i := instances.Items[0]
	if c := i.Containers[0]; i.Cluster != clusterName || i.Namespace != scannedNamespace || i.Kind != "deployment" || i.Workload != "scanned" ||
		c.Container != "alpine" || c.Image != scannedImage || c.High["all"] != all["high"]["all"] || c.Medium["all"] != all["medium"]["all"] {
		t.Errorf("GET /api/v1/workloads/scanned returns %+v, want the scanned workload with the counts %v", i, all)
	}

	// The container names the summary and the full list behind its counts, and the raw API returns both.
	container := i.Containers[0]
	for kind, ref := range map[string]*objectRef{"VulnerabilityManifestSummary": &container.SummaryRef, "VulnerabilityManifest": container.VulnerabilitiesRef.All} {
		if ref == nil {
			t.Errorf("the container has no reference to its %s", kind)
			continue
		}
		var object struct{ Kind string }
		path := "/api/v1/raw/" + clusterName + "/" + ref.Group + "/" + ref.Version + "/" + ref.Resource + "/" + ref.Name + "?namespace=" + ref.Namespace
		if err := getJSON(running.url+path, &object); err != nil || object.Kind != kind {
			t.Errorf("GET %s returns the kind %q (%v), want %s", path, object.Kind, err, kind)
		}
	}
	if container.SummaryRef.Namespace != first.Namespace || container.SummaryRef.Name != first.Name {
		t.Errorf("the container's summary is %+v, want %s/%s", container.SummaryRef, first.Namespace, first.Name)
	}

	var options struct{ Clusters, Namespaces, Kinds, Workloads, Containers []string }
	path = "/api/v1/filters?cluster=" + clusterName + "&namespace=" + scannedNamespace
	if err := getJSON(running.url+path, &options); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(options.Clusters, clusterName) || !slices.Contains(options.Namespaces, scannedNamespace) ||
		!slices.Equal(options.Kinds, []string{"deployment"}) || !slices.Equal(options.Workloads, []string{"scanned"}) ||
		!slices.Equal(options.Containers, []string{"alpine"}) {
		t.Errorf("GET %s returns %+v, want the cluster, the namespace and the scanned workload's kind, name and container", path, options)
	}

	// The metrics repeat the cluster's state and its totals.
	response, err := hubCall(http.MethodGet, running.url+"/metrics", "")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	scrape, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("GET /metrics: status %d, %v", response.StatusCode, err)
	}
	for _, series := range []string{
		fmt.Sprintf(`kubescape_hub_cluster_connected{cluster=%q} 1`, clusterName),
		fmt.Sprintf(`kubescape_hub_vulnerabilities{cluster=%q,severity="high"} %d`, clusterName, totals.Items[0].High["all"]),
		fmt.Sprintf(`kubescape_hub_relevant_vulnerabilities{cluster=%q,severity="medium"} %d`, clusterName, totals.Items[0].Medium["relevant"]),
		fmt.Sprintf(`kubescape_hub_cluster_last_seen_timestamp_seconds{cluster=%q} `, clusterName),
		fmt.Sprintf(`kubescape_hub_cluster_data_timestamp_seconds{cluster=%q} `, clusterName),
	} {
		if !strings.Contains(string(scrape), series) {
			t.Errorf("GET /metrics lacks %s:\n%s", series, scrape)
		}
	}
}
