//go:build e2e

package e2e

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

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

// The real in-cluster synchronizer sends what the hub relies on: it announces
// objects, answers the hub's requests for them, sends changes and deletions,
// and keeps quiet after a reconnect.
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

	hub := startHub(t, logPath)
	connectCluster(t, hub)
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
	// The hub lacks the object and asks for it without a base object.
	request := received("the hub's request for the announced object", func(r syncRecord) bool { return r.asksFor("existing") })
	if request.Message.BaseObject != "" {
		t.Errorf("the request carries the base object %q, want none", request.Message.BaseObject)
	}
	received("the announced object", func(r syncRecord) bool { return r.about(domain.EventPutObject, "existing") })

	mustKubectl(t, "create", "configmap", "added", "--namespace", probeNamespace, "--from-literal=key=1")
	received("the announcement of a new object", func(r syncRecord) bool { return r.about(domain.EventNewChecksum, "added") })

	// The client never sent this object, so it answers the hub's request with the whole object.
	put := received("the new object as a whole", func(r syncRecord) bool { return r.about(domain.EventPutObject, "added") })
	var object struct {
		Metadata map[string]any
		Data     map[string]string
	}
	if err := json.Unmarshal([]byte(put.Message.Object), &object); err != nil {
		t.Fatalf("the object is not JSON: %v", err)
	}
	if object.Data["key"] != "1" {
		t.Errorf("the object has key %q, want 1", object.Data["key"])
	}
	if _, ok := object.Metadata["managedFields"]; ok {
		t.Error("the object still has its managed fields")
	}

	// From now on the client sends changes as patches against the object it sent before.
	setKey("added", "2")
	patch := received("a change as a patch", func(r syncRecord) bool { return r.about(domain.EventPatchObject, "added") })
	if !strings.Contains(patch.Message.Patch, `"key":"2"`) || patch.Message.Checksum == "" {
		t.Errorf("patch = %q with checksum %q, want the new key and a checksum", patch.Message.Patch, patch.Message.Checksum)
	}

	mustKubectl(t, "delete", "configmap", "added", "--namespace", probeNamespace)
	received("the deletion", func(r syncRecord) bool { return r.about(domain.EventObjectDeleted, "added") })

	hub.stop()
	hub.start(t)
	hub.waitConnected(t)
	reconnected := received("a ping on a new connection", func(r syncRecord) bool {
		return r.is(domain.EventPing) && r.Connection != announced.Connection
	})
	setKey("existing", "2")
	received("a change after the reconnect", func(r syncRecord) bool {
		return r.Connection == reconnected.Connection && (r.about(domain.EventPutObject, "existing") || r.about(domain.EventPatchObject, "existing"))
	})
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
	t.Log(summary(records))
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
