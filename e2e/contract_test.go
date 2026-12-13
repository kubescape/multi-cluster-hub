//go:build e2e

package e2e

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/synchronizer/domain"
)

const (
	probeNamespace = "hub-e2e-contract"
	messageTimeout = time.Minute
	// How long a reconnected client gets to announce its objects again, which it must not do.
	quietAfterReconnect = 15 * time.Second
)

// syncRecord is one line of the hub's debug log.
type syncRecord struct {
	Account    string
	Connection string
	Direction  string
	Message    struct {
		Event           *domain.Event
		Kind            *domain.Kind
		Namespace       string
		Name            string
		ResourceVersion int
		Checksum        string
		Object          string
		Patch           string
		BaseObject      string
		BatchType       string
	}
}

func (r syncRecord) event(direction string, event domain.Event) bool {
	return r.Direction == direction && r.Message.Event != nil && *r.Message.Event == event
}

func (r syncRecord) is(event domain.Event) bool {
	return r.event("received", event)
}

// configMap tells whether the message is for the config map name of the probe namespace.
func (r syncRecord) configMap(name string) bool {
	m := r.Message
	return m.Kind != nil && m.Kind.Resource == "configmaps" && m.Namespace == probeNamespace && m.Name == name
}

// about tells whether the client sent event for the config map.
func (r syncRecord) about(event domain.Event, name string) bool {
	return r.is(event) && r.configMap(name)
}

// asksFor tells whether the hub asked the client for the config map.
func (r syncRecord) asksFor(name string) bool {
	return r.event("sent", domain.EventGetObject) && r.configMap(name)
}

// The real in-cluster synchronizer sends what the hub relies on, and the hub's
// copy follows the cluster: the client announces objects, answers the hub's
// requests for them, sends changes and deletions, keeps quiet after a reconnect,
// answers the hub's reconciliation with what the hub missed, and sends everything
// again to a hub that lost it.
func TestRealClientFollowsTheContract(t *testing.T) {
	logPath := *syncDebugLog
	if logPath == "" {
		logPath = filepath.Join(t.TempDir(), "sync-messages.log")
	}
	mustKubectl(t, "create", "namespace", probeNamespace)
	t.Cleanup(func() {
		if out, err := exec.Command("kubectl", "delete", "namespace", probeNamespace, "--timeout", "2m").CombinedOutput(); err != nil {
			t.Errorf("cannot delete the namespace: %v\n%s", err, out)
		}
	})
	setKey := func(name, value string) {
		t.Helper()
		mustKubectl(t, "patch", "configmap", name, "--namespace", probeNamespace, "--type", "merge", "--patch", `{"data":{"key":"`+value+`"}}`)
	}
	mustKubectl(t, "create", "configmap", "existing", "--namespace", probeNamespace, "--from-literal=key=1")

	running := startHub(t, logPath)
	hubObjects := running.ingester(t)
	connectCluster(t, running)
	received := func(what string, match func(syncRecord) bool) syncRecord {
		t.Helper()
		deadline := time.Now().Add(messageTimeout)
		for {
			for _, record := range readSyncLog(t, logPath) {
				if match(record) {
					return record
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("the hub did not receive %s\n%s", what, summary(readSyncLog(t, logPath)))
			}
			time.Sleep(time.Second)
		}
	}

	announced := received("the announcement of an object that existed before the client started", func(r syncRecord) bool {
		return r.about(domain.EventNewChecksum, "existing")
	})
	if announced.Message.Checksum == "" {
		t.Error("the announcement has no checksum")
	}
	key := func(name string) hub.ObjectKey {
		return hub.ObjectKey{
			Cluster: hub.ClusterID(announced.Account), Kind: hub.Kind{Version: "v1", Resource: "configmaps"},
			Namespace: probeNamespace, Name: name,
		}
	}
	type configMap struct {
		Metadata map[string]any
		Data     map[string]string
	}
	// holds waits until the hub's copy of the config map has this data, or is gone when data is nil.
	holds := func(name string, data map[string]string) {
		t.Helper()
		deadline := time.Now().Add(messageTimeout)
		for {
			var stored configMap
			raw, err := hubObjects.Get(t.Context(), key(name))
			if err == nil {
				err = json.Unmarshal(raw, &stored)
			}
			if (data == nil && errors.Is(err, hub.ErrNotFound)) || (data != nil && err == nil && maps.Equal(stored.Data, data)) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("the hub's copy of %s is %s (%v), want the data %v\n%s", name, raw, err, data, summary(readSyncLog(t, logPath)))
			}
			time.Sleep(time.Second)
		}
	}

	// The hub lacks the object and asks for all of it: as a patch against an empty object.
	request := received("the hub's request for the announced object", func(r syncRecord) bool { return r.asksFor("existing") })
	if request.Message.BaseObject != "{}" {
		t.Errorf("the request carries the base object %q, want {}", request.Message.BaseObject)
	}
	whole := received("the announced object", func(r syncRecord) bool { return r.about(domain.EventPatchObject, "existing") })
	var object configMap
	if err := json.Unmarshal([]byte(whole.Message.Patch), &object); err != nil {
		t.Fatalf("the patch is not JSON: %v", err)
	}
	if object.Data["key"] != "1" || object.Metadata["name"] != "existing" {
		t.Errorf("the patch is %s, want the whole object", whole.Message.Patch)
	}
	if _, ok := object.Metadata["managedFields"]; ok {
		t.Error("the object still has its managed fields")
	}
	holds("existing", map[string]string{"key": "1"})

	mustKubectl(t, "create", "configmap", "added", "--namespace", probeNamespace, "--from-literal=key=1")
	received("the announcement of a new object", func(r syncRecord) bool { return r.about(domain.EventNewChecksum, "added") })
	holds("added", map[string]string{"key": "1"})

	// The client sends a change as a patch against the object it sent before.
	setKey("added", "2")
	patch := received("a change as a patch", func(r syncRecord) bool {
		return r.about(domain.EventPatchObject, "added") && strings.Contains(r.Message.Patch, `"key":"2"`)
	})
	if strings.Contains(patch.Message.Patch, `"name"`) || patch.Message.Checksum == "" {
		t.Errorf("patch = %q with checksum %q, want only the change and a checksum", patch.Message.Patch, patch.Message.Checksum)
	}
	holds("added", map[string]string{"key": "2"})

	mustKubectl(t, "delete", "configmap", "added", "--namespace", probeNamespace)
	received("the deletion", func(r syncRecord) bool { return r.about(domain.EventObjectDeleted, "added") })
	holds("added", nil)

	mustKubectl(t, "create", "configmap", "removed", "--namespace", probeNamespace, "--from-literal=key=1")
	holds("removed", map[string]string{"key": "1"})
	running.stop()
	// The hub misses a change, a deletion and a new object.
	mustKubectl(t, "patch", "configmap", "existing", "--namespace", probeNamespace, "--type", "merge", "--patch", `{"data":{"missed":"x"}}`)
	mustKubectl(t, "delete", "configmap", "removed", "--namespace", probeNamespace)
	mustKubectl(t, "create", "configmap", "created", "--namespace", probeNamespace, "--from-literal=key=1")
	running.start(t)
	running.waitConnected(t)
	reconnected := received("a ping on a new connection", func(r syncRecord) bool {
		return r.is(domain.EventPing) && r.Connection != announced.Connection
	})

	// The hub tells the cluster which config maps it holds, and the cluster catches it up.
	batch := received("the hub's reconciliation of the config maps", func(r syncRecord) bool {
		return r.Connection == reconnected.Connection && r.event("sent", domain.EventBatch) && r.Message.Kind != nil && r.Message.Kind.Resource == "configmaps"
	})
	if batch.Message.BatchType != string(domain.ReconciliationBatch) {
		t.Errorf("the batch has the type %q, want %q", batch.Message.BatchType, domain.ReconciliationBatch)
	}
	holds("existing", map[string]string{"key": "1", "missed": "x"})
	holds("removed", nil)
	holds("created", map[string]string{"key": "1"})

	setKey("existing", "2")
	received("a change after the reconnect", func(r syncRecord) bool {
		return r.Connection == reconnected.Connection && r.about(domain.EventPatchObject, "existing")
	})
	holds("existing", map[string]string{"key": "2", "missed": "x"})
	time.Sleep(quietAfterReconnect)

	records := readSyncLog(t, logPath)
	for _, record := range records {
		switch {
		case record.Connection != announced.Connection && record.about(domain.EventNewChecksum, "existing"):
			t.Error("the client announced an object again after the reconnect")
		case record.is(domain.EventBatch):
			t.Error("the client sent a batch")
		case record.Direction == "received" && record.Message.ResourceVersion != 0:
			t.Errorf("a message for %s carries resource version %d, want 0", record.Message.Name, record.Message.ResourceVersion)
		}
	}

	// The hub loses every object while it is down. The client does not announce at a
	// reconnect, so the hub asks: first for the config maps, then for the kinds that
	// the chart's config map of the synchronizer names. A deployment stands for those.
	cluster := hub.ClusterID(announced.Account)
	deployment := hub.ObjectKey{Cluster: cluster, Kind: hub.Kind{Group: "apps", Version: "v1", Resource: "deployments"}, Namespace: namespace, Name: "synchronizer"}
	if _, err := hubObjects.Stat(t.Context(), deployment); err != nil {
		t.Fatalf("before the loss the hub does not hold the synchronizer's deployment: %v", err)
	}
	running.stop()
	if err := hubObjects.Purge(t.Context(), cluster); err != nil {
		t.Fatal(err)
	}
	running.start(t)
	running.waitConnected(t)
	holds("existing", map[string]string{"key": "2", "missed": "x"})
	deadline := time.Now().Add(messageTimeout)
	for {
		_, err := hubObjects.Stat(t.Context(), deployment)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the hub did not get the synchronizer's deployment again: %v\n%s", err, summary(readSyncLog(t, logPath)))
		}
		time.Sleep(time.Second)
	}
	t.Log(summary(readSyncLog(t, logPath)))
}

func mustKubectl(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("kubectl", args...).CombinedOutput(); err != nil {
		t.Fatalf("kubectl %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func readSyncLog(t *testing.T, path string) []syncRecord {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var records []syncRecord
	lines := bufio.NewReader(file)
	for {
		line, err := lines.ReadBytes('\n')
		if err != nil {
			// The hub may be in the middle of a line.
			return records
		}
		var record syncRecord
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatalf("sync log line %q: %v", line, err)
		}
		records = append(records, record)
	}
}

// summary counts the messages per direction, event and resource.
func summary(records []syncRecord) string {
	counts := map[string]int{}
	for _, record := range records {
		event, resource := "?", "-"
		if record.Message.Event != nil {
			event = fmt.Sprint(record.Message.Event.Value())
		}
		if record.Message.Kind != nil {
			resource = record.Message.Kind.Resource
		}
		counts[fmt.Sprintf("%-8s %-13s %s", record.Direction, event, resource)]++
	}
	lines := make([]string, 0, len(counts))
	for key, count := range counts {
		lines = append(lines, fmt.Sprintf("%5d %s", count, key))
	}
	sort.Strings(lines)
	return fmt.Sprintf("%d sync messages:\n%s", len(records), strings.Join(lines, "\n"))
}
