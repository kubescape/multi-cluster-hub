//go:build e2e

package e2e

import (
	"encoding/json"
	"os/exec"
	"testing"
	"time"
)

const (
	configScanNamespace = "hub-e2e-config"
	configScanSummaries = "/api/v1/raw/" + clusterName + "/spdx.softwarecomposition.kubescape.io/v1beta1/workloadconfigurationscansummaries"
)

func TestConfigurationScanSummariesReachTheHub(t *testing.T) {
	if *kubescapeImage == "" {
		t.Skip("build and load the patched Kubescape image, then pass -kubescape-image repository:tag")
	}

	newNamespace(t, configScanNamespace)
	mustKubectl(t, "create", "deployment", "scanned", "--namespace", configScanNamespace, "--image", scannedImage, "--", "sleep", "infinity")
	mustKubectl(t, "rollout", "status", "deployment/scanned", "--namespace", configScanNamespace, "--timeout", "5m")

	running := startHub(t, *syncDebugLog)
	connectClusterWithKubescapeImage(t, running, *kubescapeImage)
	for _, deployment := range []string{"storage", "operator", "kubescape"} {
		mustKubectl(t, "rollout", "status", "deployment/"+deployment, "--namespace", namespace, "--timeout", scanTimeout.String())
	}

	mustKubectl(t, "create", "job", "hub-e2e-config-scan", "--namespace", namespace, "--from", "cronjob/kubescape-scheduler")
	t.Cleanup(func() {
		if out, err := exec.Command("kubectl", "delete", "job", "hub-e2e-config-scan", "--namespace", namespace, "--ignore-not-found").CombinedOutput(); err != nil {
			t.Errorf("cannot delete the configuration scan job: %v\n%s", err, out)
		}
	})

	var summaries struct{ Items []summaryItem }
	deadline := time.Now().Add(*scanTimeout)
	for {
		err := getJSON(running.url+configScanSummaries, &summaries)
		if err == nil {
			for _, item := range summaries.Items {
				if item.Namespace == configScanNamespace && item.Name == "deployment-scanned" {
					checkConfigurationSummary(t, running.url, item.Namespace, item.Name)
					return
				}
			}
		}
		if time.Now().After(deadline) {
			t.Log(kubectl("get", "pods", "--namespace", namespace))
			t.Log(kubectl("logs", "--namespace", namespace, "deployment/kubescape", "--tail", "40"))
			t.Log(kubectl("logs", "--namespace", namespace, "deployment/synchronizer", "--tail", "40"))
			t.Fatalf("after %s no configuration summary for %s/deployment/scanned reached the hub (%v); hub lists %d summaries",
				*scanTimeout, configScanNamespace, err, len(summaries.Items))
		}
		time.Sleep(5 * time.Second)
	}
}

type summaryItem struct {
	Namespace string
	Name      string
}

func checkConfigurationSummary(t *testing.T, hubURL, objectNamespace, name string) {
	t.Helper()
	path := configScanSummaries + "/" + name
	if objectNamespace != "" {
		path += "?namespace=" + objectNamespace
	}
	var object struct {
		Kind     string
		Metadata struct {
			Labels map[string]string
		}
		Spec struct {
			Controls map[string]json.RawMessage
		}
	}
	if err := getJSON(hubURL+path, &object); err != nil {
		t.Fatal(err)
	}
	if object.Kind != "WorkloadConfigurationScanSummary" {
		t.Errorf("GET %s returned kind %q, want WorkloadConfigurationScanSummary", path, object.Kind)
	}
	if labels := object.Metadata.Labels; labels["kubescape.io/workload-namespace"] != configScanNamespace ||
		labels["kubescape.io/workload-kind"] != "Deployment" || labels["kubescape.io/workload-name"] != "scanned" {
		t.Errorf("GET %s returned workload labels %v, want Deployment/scanned in %s", path, labels, configScanNamespace)
	}
	if len(object.Spec.Controls) == 0 {
		t.Errorf("GET %s returned no control statuses", path)
	}
	t.Logf("the hub returned configuration summary %s/%s with %d control statuses via %s",
		objectNamespace, name, len(object.Spec.Controls), path)
}
