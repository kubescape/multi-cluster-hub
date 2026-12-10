//go:build e2e

package e2e

import (
	"encoding/json"
	"flag"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

var (
	chart          = flag.String("chart", "../../helm-charts/charts/kubescape-operator", "path of the kubescape-operator chart to install")
	hubHost        = flag.String("hub-host", "", "local address the cluster reaches this machine at (default: the address this machine uses towards other hosts)")
	connectTimeout = flag.Duration("connect-timeout", 6*time.Minute, "how long the member cluster may take to connect")
	syncDebugLog   = flag.String("sync-debug-log", "", "file the hub appends every sync message to (default: the debug mode is off)")
)

const (
	clusterName = "e2e-smoke"
	// The Helm command of the hub uses this release, namespace and chart name.
	release   = "kubescape"
	namespace = "kubescape"
	chartName = "kubescape/kubescape-operator"
)

// A member cluster that runs the Helm command of the hub connects to the hub
// over plain HTTP and shows as Connected.
func TestMemberClusterConnects(t *testing.T) {
	for _, tool := range []string{"helm", "kubectl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("%s is needed: %v", tool, err)
		}
	}
	chartPath, err := filepath.Abs(*chart)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(chartPath, "Chart.yaml")); err != nil {
		t.Fatalf("-chart is not a chart: %v", err)
	}
	if exec.Command("helm", "status", release, "--namespace", namespace).Run() == nil {
		t.Fatalf("the cluster already has a %q release in namespace %q, and the test would replace it", release, namespace)
	}

	host := *hubHost
	if host == "" {
		host = outboundIP(t)
	}
	hubURL := startHub(t, host)

	command := localChart(t, addCluster(t, hubURL), chartPath)
	t.Cleanup(func() {
		out, err := exec.Command("helm", "uninstall", release, "--namespace", namespace, "--wait", "--timeout", "3m").CombinedOutput()
		if err != nil {
			t.Errorf("cannot uninstall the release: %v\n%s", err, out)
		}
	})
	if out, err := exec.Command("sh", "-c", command).CombinedOutput(); err != nil {
		t.Fatalf("the Helm command of the hub failed: %v\n%s", err, out)
	}

	deadline := time.Now().Add(*connectTimeout)
	for clusterStatus(hubURL) != "Connected" {
		if time.Now().After(deadline) {
			t.Log(kubectl("get", "pods", "--namespace", namespace, "--output", "wide"))
			t.Log(kubectl("logs", "--namespace", namespace, "deployment/synchronizer", "--tail", "40"))
			t.Fatalf("the cluster is not Connected after %s", *connectTimeout)
		}
		time.Sleep(2 * time.Second)
	}
}

// outboundIP returns the address this machine uses towards other hosts.
func outboundIP(t *testing.T) string {
	conn, err := net.Dial("udp", "192.0.2.1:9") // UDP: nothing is sent
	if err != nil {
		t.Fatalf("cannot find this machine's address, set -hub-host: %v", err)
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).IP.String()
}

// startHub builds the hub, runs it on a free port of host, and returns its URL.
func startHub(t *testing.T, host string) string {
	dir := t.TempDir()
	binary := filepath.Join(dir, "multi-cluster-hub")
	if out, err := exec.Command("go", "build", "-o", binary, "../cmd/multi-cluster-hub").CombinedOutput(); err != nil {
		t.Fatalf("cannot build the hub: %v\n%s", err, out)
	}

	listener, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatalf("-hub-host must be an address of this machine: %v", err)
	}
	address := listener.Addr().String()
	listener.Close()
	hubURL := "http://" + address

	settings := map[string]string{
		"listenAddress":   address,
		"externalAddress": hubURL,
		"databasePath":    filepath.Join(dir, "hub.db"),
		"logLevel":        "info",
		"loggerName":      "zap",
	}
	if *syncDebugLog != "" {
		if settings["syncDebugLogPath"], err = filepath.Abs(*syncDebugLog); err != nil {
			t.Fatal(err)
		}
	}
	config, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(configPath, config, 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "hub.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}

	hub := exec.Command(binary, "-config", configPath)
	hub.Stdout, hub.Stderr = logFile, logFile
	if err := hub.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = hub.Process.Signal(syscall.SIGTERM)
		_ = hub.Wait()
		logFile.Close()
		if t.Failed() {
			log, _ := os.ReadFile(logPath)
			t.Logf("hub log:\n%s", log)
		}
	})

	deadline := time.Now().Add(30 * time.Second)
	for {
		response, err := http.Get(hubURL + "/healthz")
		if err == nil {
			response.Body.Close()
			return hubURL
		}
		if time.Now().After(deadline) {
			t.Fatalf("the hub does not answer: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// addCluster registers the member cluster and returns the Helm command of the hub.
func addCluster(t *testing.T, hubURL string) string {
	response, err := http.Post(hubURL+"/api/v1/clusters", "application/json", strings.NewReader(`{"name": "`+clusterName+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("add cluster: status %d", response.StatusCode)
	}
	var added struct {
		HelmCommand string `json:"helmCommand"`
	}
	if err := json.NewDecoder(response.Body).Decode(&added); err != nil {
		t.Fatal(err)
	}
	return added.HelmCommand
}

// localChart makes the Helm command install the chart at chartPath instead of
// the released one.
func localChart(t *testing.T, command, chartPath string) string {
	if strings.Count(command, " "+chartName+" ") != 1 {
		t.Fatalf("the Helm command does not name the chart %s once", chartName)
	}
	quoted := `'` + strings.ReplaceAll(chartPath, `'`, `'\''`) + `'`
	return strings.Replace(command, " "+chartName+" ", " "+quoted+" ", 1)
}

// clusterStatus returns the status the hub shows for the member cluster, or "".
func clusterStatus(hubURL string) string {
	response, err := http.Get(hubURL + "/api/v1/clusters")
	if err != nil {
		return ""
	}
	defer response.Body.Close()
	var list struct {
		Items []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"items"`
	}
	if err := json.NewDecoder(response.Body).Decode(&list); err != nil {
		return ""
	}
	for _, cluster := range list.Items {
		if cluster.Name == clusterName {
			return cluster.Status
		}
	}
	return ""
}

func kubectl(args ...string) string {
	out, err := exec.Command("kubectl", args...).CombinedOutput()
	if err != nil {
		return "kubectl " + strings.Join(args, " ") + ": " + err.Error() + "\n" + string(out)
	}
	return string(out)
}
