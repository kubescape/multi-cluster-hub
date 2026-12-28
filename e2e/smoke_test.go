//go:build e2e

package e2e

import (
	"encoding/json"
	"flag"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/extract"
	"github.com/kubescape/multi-cluster-hub/internal/ingest"
	"github.com/kubescape/multi-cluster-hub/internal/s3store"
	"github.com/kubescape/multi-cluster-hub/internal/s3store/s3storetest"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/postgres"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/sqlite"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/sqlstoretest"
	storageutils "github.com/kubescape/storage/pkg/utils"
)

var (
	chart          = flag.String("chart", "../../helm-charts/charts/kubescape-operator", "path of the kubescape-operator chart to install (empty: the released chart of the Helm repository kubescape)")
	hubHost        = flag.String("hub-host", "", "local address the cluster reaches this machine at (default: the address this machine uses towards other hosts)")
	connectTimeout = flag.Duration("connect-timeout", 6*time.Minute, "how long the member cluster may take to connect")
	syncDebugLog   = flag.String("sync-debug-log", "", "file the hub appends every sync message to (default: the debug mode is off)")
	kubescapeImage = flag.String("kubescape-image", "", "patched Kubescape image reference for configuration-scan e2e tests")
)

var kubescapeImageReference = regexp.MustCompile(`^[A-Za-z0-9._:/-]+$`)

const (
	clusterName = "e2e"
	// The Helm command of the hub uses this release, namespace and chart name.
	release   = "kubescape"
	namespace = "kubescape"
	chartName = "kubescape/kubescape-operator"
	// hubToken is the token the tests give their hubs. hubCall sends it.
	hubToken = "hub-e2e-token-0123456789"
)

// hubCall sends a request with the hub token to the hub's API.
func hubCall(method, url, body string) (*http.Response, error) {
	request, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+hubToken)
	return http.DefaultClient.Do(request)
}

// A member cluster that runs the Helm command of the hub connects to the hub
// over plain HTTP and shows as Connected. It needs no hub token: the API does.
func TestMemberClusterConnects(t *testing.T) {
	hub := startHub(t, *syncDebugLog)
	connectCluster(t, hub)
	response, err := http.Get(hub.url + "/api/v1/clusters")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Errorf("GET /api/v1/clusters without the hub token = %d, want 401", response.StatusCode)
	}
}

// A member cluster connects to a hub that a gateway publishes under a path prefix.
// The gateway answers 404 outside the prefix, so service discovery at the root of
// the host fails: the member must keep the prefix for every request.
func TestMemberClusterConnectsBehindAPathPrefix(t *testing.T) {
	const prefix = "/ks-multi-hub"
	listener, err := net.Listen("tcp", net.JoinHostPort(testHost(t), "0"))
	if err != nil {
		t.Fatal(err)
	}
	hub := startHubAt(t, *syncDebugLog, "http://"+listener.Addr().String()+prefix)
	target, err := url.Parse(hub.url)
	if err != nil {
		t.Fatal(err)
	}
	proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.Out.URL.Path = strings.TrimPrefix(r.In.URL.Path, prefix)
		r.Out.URL.RawPath = ""
	}}
	var mu sync.Mutex
	var refused []string
	gateway := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, prefix+"/") {
			mu.Lock()
			if len(refused) < 20 {
				refused = append(refused, r.Method+" "+r.URL.Path)
			}
			mu.Unlock()
			http.NotFound(w, r)
			return
		}
		proxy.ServeHTTP(w, r)
	})}
	go gateway.Serve(listener)
	t.Cleanup(func() {
		gateway.Close()
		if t.Failed() {
			mu.Lock()
			defer mu.Unlock()
			t.Logf("requests the gateway answered with 404: %q", refused)
		}
	})
	t.Logf("the gateway publishes the hub at http://%s%s/", listener.Addr(), prefix)

	connectCluster(t, hub)
}

// connectCluster installs the chart with the Helm command of the hub and waits
// until the hub shows the cluster as Connected. The end of the test uninstalls it
// and removes what Helm leaves behind: the namespace it created and the chart's CRDs.
func connectCluster(t *testing.T, hub *hubProcess) {
	connectClusterWithKubescapeImage(t, hub, "")
}

func connectClusterWithKubescapeImage(t *testing.T, hub *hubProcess, image string) {
	t.Helper()
	installMember(t, hub.url, contextMember, image)
	hub.waitConnected(t)
}

// member is a member cluster: its name on the hub, and the kubeconfig file that reaches it.
type member struct {
	name string
	// kubeconfig empty: the current kube context.
	kubeconfig string
}

// contextMember is the cluster of the current kube context, as most tests use it.
var contextMember = member{name: clusterName}

// command runs a tool, such as kubectl or helm, against the member cluster.
func (m member) command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	if m.kubeconfig != "" {
		cmd.Env = append(os.Environ(), "KUBECONFIG="+m.kubeconfig)
	}
	return cmd
}

func (m member) kubectl(args ...string) string {
	out, err := m.command("kubectl", args...).CombinedOutput()
	if err != nil {
		return "kubectl " + strings.Join(args, " ") + ": " + err.Error() + "\n" + string(out)
	}
	return string(out)
}

// installMember adds the member to the hub and runs the Helm command of the hub on it.
// The end of the test uninstalls it and removes what Helm leaves behind.
func installMember(t *testing.T, hubURL string, m member, image string) {
	t.Helper()
	for _, tool := range []string{"helm", "kubectl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("%s is needed: %v", tool, err)
		}
	}
	if m.command("helm", "status", release, "--namespace", namespace).Run() == nil {
		t.Fatalf("cluster %s already has a %q release in namespace %q, and the test would replace it", m.name, release, namespace)
	}

	command := addCluster(t, hubURL, m.name)
	if *chart != "" {
		chartPath, err := filepath.Abs(*chart)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(chartPath, "Chart.yaml")); err != nil {
			t.Fatalf("-chart is not a chart: %v", err)
		}
		command = localChart(t, command, chartPath)
	}
	if image != "" {
		colon := strings.LastIndex(image, ":")
		if colon <= 0 || colon == len(image)-1 || !kubescapeImageReference.MatchString(image) {
			t.Fatalf("invalid -kubescape-image %q: use a repository:tag reference without spaces or commas", image)
		}
		repository, tag := image[:colon], image[colon+1:]
		command += " --set-string kubescape.image.repository=" + repository + " --set-string kubescape.image.tag=" + tag
	}
	hadNamespace := m.command("kubectl", "get", "namespace", namespace).Run() == nil
	crdsBefore := m.chartCRDs(t)
	t.Cleanup(func() {
		out, err := m.command("helm", "uninstall", release, "--namespace", namespace, "--wait", "--timeout", "3m").CombinedOutput()
		if err != nil {
			t.Errorf("cannot uninstall the release of cluster %s: %v\n%s", m.name, err, out)
		}
		var leftovers []string
		if !hadNamespace {
			leftovers = append(leftovers, "namespace/"+namespace)
		}
		for _, crd := range m.chartCRDs(t) {
			if !slices.Contains(crdsBefore, crd) {
				leftovers = append(leftovers, crd)
			}
		}
		if len(leftovers) == 0 {
			return
		}
		args := append([]string{"delete", "--ignore-not-found", "--timeout", "3m"}, leftovers...)
		if out, err := m.command("kubectl", args...).CombinedOutput(); err != nil {
			t.Errorf("cannot delete what the release of cluster %s left behind: %v\n%s", m.name, err, out)
		}
	})
	if out, err := m.command("sh", "-c", command).CombinedOutput(); err != nil {
		t.Fatalf("the Helm command of the hub failed on cluster %s: %v\n%s", m.name, err, out)
	}
}

// chartCRDs lists the CRDs of the chart's API groups that the cluster has.
func (m member) chartCRDs(t *testing.T) []string {
	t.Helper()
	out, err := m.command("kubectl", "get", "customresourcedefinitions", "--output", "name").Output()
	if err != nil {
		t.Fatalf("cannot list the CRDs of cluster %s: %v", m.name, err)
	}
	var crds []string
	for _, name := range strings.Fields(string(out)) {
		if strings.HasSuffix(name, ".kubescape.io") || strings.HasSuffix(name, ".kubescape.cloud") {
			crds = append(crds, name)
		}
	}
	return crds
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
	bucket           s3storetest.Bucket
	output           *os.File
	cmd              *exec.Cmd
	// openDatabase opens the hub's database, also while the hub runs.
	openDatabase func(t *testing.T) (*sqlstore.DB, error)
}

// index reads and writes the database of the hub, also while the hub runs.
func (h *hubProcess) index(t *testing.T) *sqlstore.Index {
	t.Helper()
	db, err := h.openDatabase(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	index, err := sqlstore.NewIndex(db, sqlstore.RowTables)
	if err != nil {
		t.Fatal(err)
	}
	return index
}

// ingester reads and writes the stores of the hub, also while the hub runs.
func (h *hubProcess) ingester(t *testing.T) *ingest.Ingester {
	t.Helper()
	blobs, err := s3store.Open(t.Context(), s3store.Options{
		Endpoint: h.bucket.Endpoint, Region: h.bucket.Region, Bucket: h.bucket.Name,
		AccessKey: h.bucket.AccessKey, SecretKey: h.bucket.SecretKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	ingester, err := ingest.New(blobs, h.index(t), storageutils.CanonicalHash, extract.All())
	if err != nil {
		t.Fatal(err)
	}
	return ingester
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

// testHost returns the local address the cluster reaches this machine at.
func testHost(t *testing.T) string {
	if *hubHost != "" {
		return *hubHost
	}
	return outboundIP(t)
}

// startHub builds the hub and runs it on a free port of this machine, with a
// bucket of its own in the test store. With syncLog set, the hub's debug mode
// writes every sync message to that file.
func startHub(t *testing.T, syncLog string) *hubProcess {
	t.Helper()
	return startHubAt(t, syncLog, "")
}

// startHubAt is startHub with externalAddress, when not empty, as the address
// member clusters reach the hub at, such as a gateway in front of it.
func startHubAt(t *testing.T, syncLog, externalAddress string) *hubProcess {
	t.Helper()
	host := testHost(t)
	dir := t.TempDir()
	hub := &hubProcess{
		binary:           filepath.Join(dir, "multi-cluster-hub"),
		configPath:       filepath.Join(dir, "config.json"),
		secretConfigPath: filepath.Join(dir, "secret-config.json"),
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
	if externalAddress == "" {
		externalAddress = hub.url
	}

	bucket := s3storetest.NewBucket(t)
	hub.bucket = bucket
	settings := map[string]any{
		"listenAddress":   address,
		"externalAddress": externalAddress,
		"objectStore":     map[string]string{"endpoint": bucket.Endpoint, "region": bucket.Region, "bucket": bucket.Name},
		"logLevel":        "info",
		"loggerName":      "zap",
	}
	secrets := map[string]any{
		"objectStore": map[string]string{"accessKey": bucket.AccessKey, "secretKey": bucket.SecretKey},
	}
	if localHubDatabase(t).Name == sqlstoretest.Postgres.Name {
		pg := sqlstoretest.NewPostgresDatabase(t)
		settings["postgres"] = map[string]any{"host": pg.Host, "port": pg.Port, "database": pg.Database, "user": pg.User, "sslMode": pg.SSLMode}
		secrets["postgres"] = map[string]string{"password": pg.Password}
		hub.openDatabase = func(t *testing.T) (*sqlstore.DB, error) { return postgres.Open(t.Context(), pg) }
	} else {
		databasePath := filepath.Join(dir, "hub.db")
		settings["databasePath"] = databasePath
		hub.openDatabase = func(*testing.T) (*sqlstore.DB, error) { return sqlite.Open(databasePath) }
	}
	if syncLog != "" {
		if settings["syncDebugLogPath"], err = filepath.Abs(syncLog); err != nil {
			t.Fatal(err)
		}
	}
	writeJSON(t, hub.configPath, settings)
	writeJSON(t, hub.secretConfigPath, secrets)
	outputPath := filepath.Join(dir, "hub.log")
	if hub.output, err = os.Create(outputPath); err != nil {
		t.Fatal(err)
	}

	hub.start(t)
	t.Logf("the hub runs at %s on %s", hub.url, localHubDatabase(t).Name)
	t.Cleanup(func() {
		hub.stop()
		hub.output.Close()
		if t.Failed() {
			output, _ := os.ReadFile(outputPath)
			t.Logf("hub log:\n%s", output)
		}
	})
	// The test is the first visitor of the hub, so it sets the token.
	request, err := http.NewRequest(http.MethodPut, hub.url+"/api/v1/token", strings.NewReader(`{"token": "`+hubToken+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("set the hub token: status %d", response.StatusCode)
	}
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
	waitMemberConnected(t, h.url, contextMember)
}

// waitMemberConnected waits until the hub at hubURL shows the member as Connected.
func waitMemberConnected(t *testing.T, hubURL string, m member) {
	t.Helper()
	deadline := time.Now().Add(*connectTimeout)
	for clusterStatus(hubURL, m.name) != "Connected" {
		if time.Now().After(deadline) {
			t.Log(m.kubectl("get", "pods", "--namespace", namespace, "--output", "wide"))
			t.Log(m.kubectl("logs", "--namespace", namespace, "deployment/synchronizer", "--tail", "40"))
			t.Fatalf("cluster %s is not Connected after %s", m.name, *connectTimeout)
		}
		time.Sleep(2 * time.Second)
	}
}

// addCluster registers a member cluster and returns the Helm command of the hub.
func addCluster(t *testing.T, hubURL, name string) string {
	response, err := hubCall(http.MethodPost, hubURL+"/api/v1/clusters", `{"name": "`+name+`"}`)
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

// clusterStatus returns the status the hub shows for the member cluster name, or "".
func clusterStatus(hubURL, name string) string {
	response, err := hubCall(http.MethodGet, hubURL+"/api/v1/clusters", "")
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
		if cluster.Name == name {
			return cluster.Status
		}
	}
	return ""
}

// kubectl runs kubectl on the cluster of the current kube context.
func kubectl(args ...string) string {
	return contextMember.kubectl(args...)
}
