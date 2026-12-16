//go:build e2e

package e2e

import (
	"encoding/json"
	"io"
	"maps"
	"math"
	"net/http"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/extract"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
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
					labels, severities, controls := checkConfigurationSummary(t, running.url, item.Namespace, item.Name)
					var clusters struct{ Items []struct{ ID, Name string } }
					if err := getJSON(running.url+"/api/v1/clusters", &clusters); err != nil {
						t.Fatal(err)
					}
					if len(clusters.Items) != 1 {
						t.Fatalf("the hub has %d clusters, want one", len(clusters.Items))
					}
					key := hub.ObjectKey{
						Cluster: hub.ClusterID(clusters.Items[0].ID), Kind: extract.ConfigurationScanSummary{}.Kind(),
						Namespace: item.Namespace, Name: item.Name,
					}
					index := running.index(t)
					summaryRows, err := index.Rows(t.Context(), key.Cluster, "config_scan_summaries")
					if err != nil {
						t.Fatal(err)
					}
					wantSummary := map[string]any{
						"workload_api_group":   labels["kubescape.io/workload-api-group"],
						"workload_api_version": labels["kubescape.io/workload-api-version"],
						"workload_namespace":   labels["kubescape.io/workload-namespace"],
						"workload_kind":        labels["kubescape.io/workload-kind"],
						"workload_name":        labels["kubescape.io/workload-name"],
					}
					for _, severity := range []string{"critical", "high", "medium", "low", "unknown"} {
						wantSummary[severity] = severities[severity]
					}
					foundSummary := false
					for _, row := range summaryRows {
						if row.Key == key {
							foundSummary = true
							if !reflect.DeepEqual(row.Values, wantSummary) {
								t.Errorf("indexed summary row = %v, want %v", row.Values, wantSummary)
							}
						}
					}
					if !foundSummary {
						t.Fatalf("the index has no summary row for %s/%s", item.Namespace, item.Name)
					}

					controlRows, err := index.Rows(t.Context(), key.Cluster, "config_scan_controls")
					if err != nil {
						t.Fatal(err)
					}
					remainingControls := make(map[string]bool, len(controls))
					for controlID := range controls {
						remainingControls[controlID] = true
					}
					for _, row := range controlRows {
						if row.Key != key {
							continue
						}
						controlID, ok := row.Values["control_id"].(string)
						if !ok || !remainingControls[controlID] {
							t.Errorf("unexpected indexed control row: %v", row)
							continue
						}
						delete(remainingControls, controlID)
					}
					if len(remainingControls) != 0 {
						t.Errorf("the index is missing control rows for %v", remainingControls)
					}

					var compliance struct {
						Items []struct {
							Cluster    string `json:"cluster"`
							Frameworks []struct {
								Name  string  `json:"name"`
								Score float64 `json:"score"`
							} `json:"frameworks"`
						} `json:"items"`
					}
					complianceURL := running.url + "/api/v1/compliance?cluster=" + clusterName +
						"&namespace=" + configScanNamespace + "&kind=deployment&workload=scanned"
					if err := getJSON(complianceURL, &compliance); err != nil {
						t.Fatal(err)
					}
					if len(compliance.Items) != 1 || compliance.Items[0].Cluster != clusterName ||
						len(compliance.Items[0].Frameworks) == 0 {
						t.Errorf("GET %s returned no compliance scores for the cluster: %+v", complianceURL, compliance.Items)
					}

					var workload struct {
						Items []struct {
							Cluster         string            `json:"cluster"`
							Namespace       string            `json:"namespace"`
							Kind            string            `json:"kind"`
							Workload        string            `json:"workload"`
							ComplianceScore *float64          `json:"complianceScore"`
							Containers      []json.RawMessage `json:"containers"`
						} `json:"items"`
					}
					workloadURL := running.url + "/api/v1/workloads/scanned?cluster=" + clusterName +
						"&namespace=" + configScanNamespace + "&kind=deployment"
					if err := getJSON(workloadURL, &workload); err != nil {
						t.Fatal(err)
					}
					if len(workload.Items) != 1 || workload.Items[0].Cluster != clusterName ||
						workload.Items[0].Namespace != configScanNamespace || workload.Items[0].Kind != "deployment" ||
						workload.Items[0].Workload != "scanned" || workload.Items[0].ComplianceScore == nil {
						t.Errorf("GET %s returned no scored workload instance: %+v", workloadURL, workload.Items)
					}

					response, err := hubCall(http.MethodGet, running.url+"/metrics", "")
					if err != nil {
						t.Fatal(err)
					}
					metrics, readErr := io.ReadAll(response.Body)
					closeErr := response.Body.Close()
					if readErr != nil || closeErr != nil {
						t.Fatalf("read compliance metrics: %v, %v", readErr, closeErr)
					}
					if response.StatusCode != http.StatusOK ||
						!strings.Contains(string(metrics), `kubescape_hub_compliance_score{cluster="`+clusterName+`",framework="`) {
						t.Errorf("GET /metrics = %d, no compliance gauge found", response.StatusCode)
					}
					checkCustomFramework(t, running.url, controls)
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

// checkCustomFramework makes a framework after the scan and finds its score, as the Kubescape CLI scores it.
func checkCustomFramework(t *testing.T, hubURL string, controls map[string]json.RawMessage) {
	t.Helper()
	ids := slices.Sorted(maps.Keys(controls))[:2]
	// The scanned deployment is the only resource of these controls: one passes or fails it whole.
	want := 100.0
	for _, id := range ids {
		var control struct{ Status struct{ Status string } }
		if err := json.Unmarshal(controls[id], &control); err != nil {
			t.Fatal(err)
		}
		if control.Status.Status == "failed" || control.Status.Status == "skipped" {
			want -= 100.0 / 3
		}
	}
	body, err := json.Marshal(map[string]any{"name": "hub-e2e", "controls": append(slices.Clone(ids), "X-HUB-E2E")})
	if err != nil {
		t.Fatal(err)
	}
	response, err := hubCall(http.MethodPost, hubURL+"/api/v1/frameworks", string(body))
	if err != nil {
		t.Fatal(err)
	}
	created, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusCreated || !strings.Contains(string(created), `"unknownControls":["X-HUB-E2E"]`) {
		t.Fatalf("POST /api/v1/frameworks = %d %s, want 201 with the unknown control", response.StatusCode, created)
	}

	var compliance struct {
		Items []struct {
			Frameworks []struct {
				Name   string  `json:"name"`
				Custom bool    `json:"custom"`
				Score  float64 `json:"score"`
			} `json:"frameworks"`
		} `json:"items"`
	}
	complianceURL := hubURL + "/api/v1/compliance?framework=HUB-E2E&cluster=" + clusterName +
		"&namespace=" + configScanNamespace + "&kind=deployment&workload=scanned"
	if err := getJSON(complianceURL, &compliance); err != nil {
		t.Fatal(err)
	}
	if len(compliance.Items) != 1 || len(compliance.Items[0].Frameworks) != 1 || !compliance.Items[0].Frameworks[0].Custom ||
		math.Abs(compliance.Items[0].Frameworks[0].Score-want) > 1e-9 {
		t.Errorf("GET %s = %+v, want the custom hub-e2e with score %v over %v and X-HUB-E2E", complianceURL, compliance.Items, want, ids)
	}

	response, err = hubCall(http.MethodGet, hubURL+"/metrics", "")
	if err != nil {
		t.Fatal(err)
	}
	metrics, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if !strings.Contains(string(metrics), `kubescape_hub_compliance_score{cluster="`+clusterName+`",framework="hub-e2e"}`) {
		t.Errorf("GET /metrics = %d has no score of the custom framework hub-e2e", response.StatusCode)
	}
}

type summaryItem struct {
	Namespace string
	Name      string
}

func checkConfigurationSummary(t *testing.T, hubURL, objectNamespace, name string) (map[string]string, map[string]int64, map[string]json.RawMessage) {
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
			Controls   map[string]json.RawMessage
			Severities map[string]int64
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
	return object.Metadata.Labels, object.Spec.Severities, object.Spec.Controls
}
