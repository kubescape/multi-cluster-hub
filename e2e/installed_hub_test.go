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
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

var (
	clusterProvider = flag.String("cluster-provider", "", "creates the clusters a test needs beside the current kube context: kind (empty: such tests skip)")
	containerCLI    = flag.String("container-cli", "docker", "container tool that builds the hub image")
)

const (
	hubChart = "../deploy/charts/multi-cluster-hub"
	// The image the test builds and loads into the hub's cluster.
	hubImageRepository = "localhost/multi-cluster-hub"
	hubImageTag        = "e2e"
	// kindCluster is the cluster the test creates for the hub and its first member.
	kindCluster = "hub-e2e"
	// hubNodePort is the hub's node port in that cluster, published on a free port of this machine.
	hubNodePort = 30080
)

// Two member clusters sync to one hub that the hub's chart installs with its defaults,
// and the hub keeps their objects apart. The hub runs in a kind cluster that is also the
// first member; the cluster of the current kube context is the second. The same chart
// also comes up with the bundled Postgres and two hub replicas.
func TestInstalledHub(t *testing.T) {
	if *clusterProvider != "kind" {
		t.Skip("needs -cluster-provider kind")
	}
	for _, tool := range []string{*containerCLI, "kind", "helm", "kubectl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("%s is needed: %v", tool, err)
		}
	}
	host := *hubHost
	if host == "" {
		host = outboundIP(t)
	}
	hostPort := freePort(t)
	hubURL := "http://" + net.JoinHostPort(host, strconv.Itoa(hostPort))

	archive := buildHubImage(t)
	kindMember := createKindCluster(t, hostPort)
	if out, err := exec.Command("kind", "load", "image-archive", archive, "--name", kindCluster).CombinedOutput(); err != nil {
		t.Fatalf("cannot load the hub image into the kind cluster: %v\n%s", err, out)
	}

	// First, as it is short and the cluster then has room for both member installs.
	t.Run("bundled Postgres and two replicas", func(t *testing.T) {
		installHub(t, kindMember, "hub-postgres", "--set", "postgres.bundled.enabled=true", "--set", "replicaCount=2")
		deployment := "deployment/hub-postgres-multi-cluster-hub"
		ready := kindMember.kubectl("get", deployment, "--namespace", "hub-postgres", "--output", "jsonpath={.status.readyReplicas}")
		if ready != "2" {
			t.Fatalf("ready hub replicas = %q, want 2", ready)
		}
		logs := kindMember.kubectl("logs", "--namespace", "hub-postgres", "--selector", "app.kubernetes.io/component=hub", "--prefix", "--tail", "-1")
		if strings.Count(logs, "database: Postgres") != 2 {
			t.Fatalf("both hub replicas should log that they use Postgres:\n%s", logs)
		}
		if out, err := kindMember.command("helm", "uninstall", "hub-postgres", "--namespace", "hub-postgres", "--wait", "--timeout", "3m").CombinedOutput(); err != nil {
			t.Fatalf("cannot uninstall the hub: %v\n%s", err, out)
		}
	})

	installHub(t, kindMember, "kubescape-hub",
		"--set", "service.type=NodePort", "--set", "service.nodePort="+strconv.Itoa(hubNodePort),
		"--set", "config.externalAddress="+hubURL)
	waitHubToken(t, hubURL)
	t.Logf("the hub runs at %s", hubURL)

	members := []member{kindMember, {name: "e2e-context"}}
	for _, m := range members {
		installMember(t, hubURL, m, "")
	}
	for _, m := range members {
		waitMemberConnected(t, hubURL, m)
	}
	for _, m := range members {
		waitOwnNodes(t, hubURL, m)
	}
}

// buildHubImage builds the hub image and saves it to an archive, which it returns.
// No cache: some builders leave the bind-mounted source out of the cache key.
func buildHubImage(t *testing.T) string {
	t.Helper()
	image := hubImageRepository + ":" + hubImageTag
	danglingBefore := danglingImages(t)
	start := time.Now()
	if out, err := exec.Command(*containerCLI, "build", "--no-cache", "-f", "../build/Dockerfile", "-t", image, "..").CombinedOutput(); err != nil {
		t.Fatalf("cannot build the hub image: %v\n%s", err, out)
	}
	t.Logf("the hub image took %s to build", time.Since(start).Round(time.Second))
	t.Cleanup(func() {
		if out, err := exec.Command(*containerCLI, "rmi", image).CombinedOutput(); err != nil {
			t.Errorf("cannot remove the hub image: %v\n%s", err, out)
		}
		// The build stages of the image.
		for _, id := range danglingImages(t) {
			if !slices.Contains(danglingBefore, id) {
				_ = exec.Command(*containerCLI, "rmi", id).Run()
			}
		}
	})
	archive := filepath.Join(t.TempDir(), "hub.tar")
	if out, err := exec.Command(*containerCLI, "save", "-o", archive, image).CombinedOutput(); err != nil {
		t.Fatalf("cannot save the hub image: %v\n%s", err, out)
	}
	return archive
}

func danglingImages(t *testing.T) []string {
	t.Helper()
	out, err := exec.Command(*containerCLI, "images", "--quiet", "--filter", "dangling=true").Output()
	if err != nil {
		t.Fatalf("cannot list images: %v", err)
	}
	return strings.Fields(string(out))
}

// createKindCluster creates the kind cluster with the hub's node port published on hostPort,
// and returns it as a member. The end of the test deletes it, and also the kind network and
// the node image when the test brought them.
func createKindCluster(t *testing.T, hostPort int) member {
	t.Helper()
	out, err := exec.Command("kind", "get", "clusters").Output()
	if err != nil {
		t.Fatalf("cannot list the kind clusters: %v", err)
	}
	if slices.Contains(strings.Fields(string(out)), kindCluster) {
		t.Fatalf("a kind cluster %s exists, and the test would replace it", kindCluster)
	}
	hadNetwork := exec.Command(*containerCLI, "network", "inspect", "kind").Run() == nil
	nodeImagesBefore := nodeImages(t)

	dir := t.TempDir()
	config := filepath.Join(dir, "kind.yaml")
	writeFile(t, config, `kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
nodes:
  - role: control-plane
    extraPortMappings:
      - containerPort: `+strconv.Itoa(hubNodePort)+`
        hostPort: `+strconv.Itoa(hostPort)+`
`)
	kubeconfig := filepath.Join(dir, "kubeconfig")
	t.Cleanup(func() {
		if out, err := exec.Command("kind", "delete", "cluster", "--name", kindCluster, "--kubeconfig", kubeconfig).CombinedOutput(); err != nil {
			t.Errorf("cannot delete the kind cluster: %v\n%s", err, out)
		}
		if !hadNetwork {
			if out, err := exec.Command(*containerCLI, "network", "rm", "kind").CombinedOutput(); err != nil {
				t.Errorf("cannot remove the kind network: %v\n%s", err, out)
			}
		}
		for _, id := range nodeImages(t) {
			if !slices.Contains(nodeImagesBefore, id) {
				if out, err := exec.Command(*containerCLI, "rmi", id).CombinedOutput(); err != nil {
					t.Errorf("cannot remove the kind node image: %v\n%s", err, out)
				}
			}
		}
	})
	start := time.Now()
	if out, err := exec.Command("kind", "create", "cluster", "--name", kindCluster, "--config", config, "--kubeconfig", kubeconfig, "--wait", "3m").CombinedOutput(); err != nil {
		t.Fatalf("cannot create the kind cluster: %v\n%s", err, out)
	}
	t.Logf("the kind cluster took %s to create", time.Since(start).Round(time.Second))
	return member{name: "e2e-kind", kubeconfig: kubeconfig}
}

func nodeImages(t *testing.T) []string {
	t.Helper()
	out, err := exec.Command(*containerCLI, "images", "--quiet", "kindest/node").Output()
	if err != nil {
		t.Fatalf("cannot list images: %v", err)
	}
	return strings.Fields(string(out))
}

// installHub installs the hub's chart with the test's image and token as the release
// name in the namespace of the same name, and waits for it and its Jobs. The kind
// cluster goes away at the end of the test, and the release with it.
func installHub(t *testing.T, m member, name string, settings ...string) {
	t.Helper()
	args := append([]string{"install", name, hubChart, "--namespace", name, "--create-namespace",
		"--set", "image.repository=" + hubImageRepository, "--set", "image.tag=" + hubImageTag,
		"--set", "image.pullPolicy=Never",
		"--set", "hubToken.initial=value", "--set", "hubToken.value=" + hubToken,
		"--wait", "--wait-for-jobs", "--timeout", "5m"}, settings...)
	start := time.Now()
	if out, err := m.command("helm", args...).CombinedOutput(); err != nil {
		t.Log(m.kubectl("get", "pods,jobs", "--namespace", name, "--output", "wide"))
		t.Log(m.kubectl("logs", "--namespace", name, "--selector", "app.kubernetes.io/component=hub", "--tail", "40"))
		t.Fatalf("cannot install the hub chart: %v\n%s", err, out)
	}
	t.Logf("the hub release %s took %s to install", name, time.Since(start).Round(time.Second))
}

// waitHubToken waits until the hub answers with the token that the chart's Job set.
func waitHubToken(t *testing.T, hubURL string) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for {
		response, err := hubCall(http.MethodGet, hubURL+"/api/v1/clusters", "")
		if err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the hub at %s does not take the token: %v %v", hubURL, err, response)
		}
		time.Sleep(time.Second)
	}
}

// waitOwnNodes waits until the hub holds the nodes of the member, and only those.
func waitOwnNodes(t *testing.T, hubURL string, m member) {
	t.Helper()
	out, err := m.command("kubectl", "get", "nodes", "--output", "jsonpath={.items[*].metadata.name}").Output()
	if err != nil {
		t.Fatalf("cannot list the nodes of cluster %s: %v", m.name, err)
	}
	want := strings.Fields(string(out))
	slices.Sort(want)
	var got []string
	deadline := time.Now().Add(*connectTimeout)
	for {
		got = hubNodes(t, hubURL, m.name)
		if slices.Equal(got, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("nodes of cluster %s on the hub = %v, want %v", m.name, got, want)
		}
		time.Sleep(2 * time.Second)
	}
}

func hubNodes(t *testing.T, hubURL, cluster string) []string {
	t.Helper()
	response, err := hubCall(http.MethodGet, hubURL+"/api/v1/raw/"+cluster+"/core/v1/nodes", "")
	if err != nil {
		return nil
	}
	defer response.Body.Close()
	var list struct {
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&list) != nil {
		return nil
	}
	var names []string
	for _, item := range list.Items {
		names = append(names, item.Name)
	}
	slices.Sort(names)
	return names
}

// freePort returns a TCP port of this machine that is free now.
func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
