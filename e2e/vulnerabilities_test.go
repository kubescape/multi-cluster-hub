//go:build e2e

package e2e

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os/exec"
	"testing"
	"time"
)

var scanTimeout = flag.Duration("scan-timeout", 15*time.Minute, "how long the member cluster may take to scan its images and send the results")

const vulnerabilityKinds = "/api/v1/raw/" + clusterName + "/spdx.softwarecomposition.kubescape.io/v1beta1/"

// getJSON reads a JSON answer of the hub's API.
func getJSON(url string, into any) error {
	response, err := http.Get(url)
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
// its vulnerability scans: the hub holds manifests and their summaries, and its
// API returns a summary with its severities.
func TestVulnerabilityResultsReachTheHub(t *testing.T) {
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
		err := getJSON(running.url+vulnerabilityKinds+"vulnerabilitymanifestsummaries", &summaries)
		if err == nil {
			err = getJSON(running.url+vulnerabilityKinds+"vulnerabilitymanifests", &manifests)
		}
		if time.Now().After(deadline) {
			t.Log(kubectl("get", "pods", "--namespace", namespace))
			t.Log(kubectl("logs", "--namespace", namespace, "deployment/kubevuln", "--tail", "30"))
			t.Log(kubectl("logs", "--namespace", namespace, "deployment/synchronizer", "--tail", "30"))
			t.Fatalf("after %s the hub holds %d summaries and %d manifests (%v), want some of each",
				*scanTimeout, len(summaries.Items), len(manifests.Items), err)
		}
		time.Sleep(5 * time.Second)
	}

	first := summaries.Items[0]
	var summary struct {
		Kind string
		Spec struct {
			Severities map[string]map[string]*int
		}
	}
	if err := getJSON(running.url+vulnerabilityKinds+"vulnerabilitymanifestsummaries/"+first.Name+"?namespace="+first.Namespace, &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Kind != "VulnerabilityManifestSummary" {
		t.Errorf("the object %s/%s has the kind %q, want VulnerabilityManifestSummary", first.Namespace, first.Name, summary.Kind)
	}
	for _, severity := range []string{"critical", "high", "medium", "low", "negligible", "unknown"} {
		counters := summary.Spec.Severities[severity]
		if counters["all"] == nil || counters["relevant"] == nil {
			t.Errorf("the summary %s/%s lacks the %s counters: %v", first.Namespace, first.Name, severity, summary.Spec.Severities)
		}
	}
	t.Logf("the hub holds %d summaries and %d manifests", len(summaries.Items), len(manifests.Items))
}
