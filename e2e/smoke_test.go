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

	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/ingest"
	"github.com/kubescape/multi-cluster-hub/internal/s3store"
	"github.com/kubescape/multi-cluster-hub/internal/s3store/s3storetest"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	storageutils "github.com/kubescape/storage/pkg/utils"
)

var (
	chart          = flag.String("chart", "../../helm-charts/charts/kubescape-operator", "path of the kubescape-operator chart to install")
	hubHost        = flag.String("hub-host", "", "local address the cluster reaches this machine at (default: the address this machine uses towards other hosts)")
	connectTimeout = flag.Duration("connect-timeout", 6*time.Minute, "how long the member cluster may take to connect")
	syncDebugLog   = flag.String("sync-debug-log", "", "file the hub appends every sync message to (default: the debug mode is off)")
)

const (
	clusterName = "e2e"
	// The Helm command of the hub uses this release, namespace and chart name.
	release   = "kubescape"
	namespace = "kubescape"
	chartName = "kubescape/kubescape-operator"
)

// A member cluster that runs the Helm command of the hub connects to the hub
// over plain HTTP and shows as Connected.
func TestMemberClusterConnects(t *testing.T) {
	connectCluster(t, startHub(t, *syncDebugLog))
}

// connectCluster installs the chart with the Helm command of the hub and waits
// until the hub shows the cluster as Connected. The end of the test uninstalls it.
func connectCluster(t *testing.T, hub *hubProcess) {
	t.Helper()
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

	command := localChart(t, addCluster(t, hub.url), chartPath)
	t.Cleanup(func() {
		out, err := exec.Command("helm", "uninstall", release, "--namespace", namespace, "--wait", "--timeout", "3m").CombinedOutput()
		if err != nil {
			t.Errorf("cannot uninstall the release: %v\n%s", err, out)
		}
	})
	if out, err := exec.Command("sh", "-c", command).CombinedOutput(); err != nil {
		t.Fatalf("the Helm command of the hub failed: %v\n%s", err, out)
	}
	hub.waitConnected(t)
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

// hubProcess is the hub binary running on this machine.
type hubProcess struct {
	url              string
	binary           string
	configPath       string
	secretConfigPath string
	databasePath     string
	bucket           s3storetest.Bucket
	output           *os.File
	cmd              *exec.Cmd
}

// object returns the hub's copy of an object, read from the stores of the running hub.
func (h *hubProcess) object(t *testing.T, key hub.ObjectKey) ([]byte, error) {
	t.Helper()
	db, err := sqlstore.OpenSQLite(h.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	index, err := sqlstore.NewIndex(db, sqlstore.RowTables)
	if err != nil {
		t.Fatal(err)
	}
	blobs, err := s3store.Open(t.Context(), s3store.Options{
		Endpoint: h.bucket.Endpoint, Region: h.bucket.Region, Bucket: h.bucket.Name,
		AccessKey: h.bucket.AccessKey, SecretKey: h.bucket.SecretKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	ingester, err := ingest.New(blobs, index, storageutils.CanonicalHash, nil)
	if err != nil {
		t.Fatal(err)
	}
	return ingester.Get(t.Context(), key)
}

// writeJSON writes a config file that only this user can read.
func writeJSON(t *testing.T, path string, content any) {
	t.Helper()
	raw, err := json.Marshal(content)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// startHub builds the hub and runs it on a free port of this machine, with a
// bucket of its own in the test store. With syncLog set, the hub's debug mode
// writes every sync message to that file.
func startHub(t *testing.T, syncLog string) *hubProcess {
	t.Helper()
	host := *hubHost
	if host == "" {
		host = outboundIP(t)
	}
	dir := t.TempDir()
	hub := &hubProcess{
		binary:           filepath.Join(dir, "multi-cluster-hub"),
		configPath:       filepath.Join(dir, "config.json"),
		secretConfigPath: filepath.Join(dir, "secret-config.json"),
		databasePath:     filepath.Join(dir, "hub.db"),
	}
	if out, err := exec.Command("go", "build", "-o", hub.binary, "../cmd/multi-cluster-hub").CombinedOutput(); err != nil {
		t.Fatalf("cannot build the hub: %v\n%s", err, out)
	}

	listener, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatalf("-hub-host must be an address of this machine: %v", err)
	}
	address := listener.Addr().String()
	listener.Close()
	hub.url = "http://" + address

	bucket := s3storetest.NewBucket(t)
	hub.bucket = bucket
	settings := map[string]any{
		"listenAddress":   address,
		"externalAddress": hub.url,
		"databasePath":    hub.databasePath,
		"objectStore":     map[string]string{"endpoint": bucket.Endpoint, "region": bucket.Region, "bucket": bucket.Name},
		"logLevel":        "info",
		"loggerName":      "zap",
	}
	if syncLog != "" {
		if settings["syncDebugLogPath"], err = filepath.Abs(syncLog); err != nil {
			t.Fatal(err)
		}
	}
	writeJSON(t, hub.configPath, settings)
	writeJSON(t, hub.secretConfigPath, map[string]any{
		"objectStore": map[string]string{"accessKey": bucket.AccessKey, "secretKey": bucket.SecretKey},
	})
	outputPath := filepath.Join(dir, "hub.log")
	if hub.output, err = os.Create(outputPath); err != nil {
		t.Fatal(err)
	}

	hub.start(t)
	t.Cleanup(func() {
		hub.stop()
		hub.output.Close()
		if t.Failed() {
			output, _ := os.ReadFile(outputPath)
			t.Logf("hub log:\n%s", output)
		}
	})
	return hub
}

func (h *hubProcess) start(t *testing.T) {
	t.Helper()
	h.cmd = exec.Command(h.binary, "-config", h.configPath, "-secret-config", h.secretConfigPath)
	h.cmd.Stdout, h.cmd.Stderr = h.output, h.output
	if err := h.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		response, err := http.Get(h.url + "/healthz")
		if err == nil {
			response.Body.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the hub does not answer: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (h *hubProcess) stop() {
	_ = h.cmd.Process.Signal(syscall.SIGTERM)
	_ = h.cmd.Wait()
}

func (h *hubProcess) waitConnected(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(*connectTimeout)
	for clusterStatus(h.url) != "Connected" {
		if time.Now().After(deadline) {
			t.Log(kubectl("get", "pods", "--namespace", namespace, "--output", "wide"))
			t.Log(kubectl("logs", "--namespace", namespace, "deployment/synchronizer", "--tail", "40"))
			t.Fatalf("the cluster is not Connected after %s", *connectTimeout)
		}
		time.Sleep(2 * time.Second)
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
