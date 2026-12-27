package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/kubescape/synchronizer/domain"
)

// lockedBuffer is a log the test reads while the hub writes it.
type lockedBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

type loggedMessage struct {
	Time       time.Time
	Account    string
	Cluster    string
	Connection string
	Direction  string
	Message    struct {
		Event    domain.Event
		Name     string
		Checksum string
	}
	Raw []byte
}

func (b *lockedBuffer) messages(t *testing.T) []loggedMessage {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	var messages []loggedMessage
	lines := bufio.NewScanner(bytes.NewReader(b.buffer.Bytes()))
	for lines.Scan() {
		var message loggedMessage
		if err := json.Unmarshal(lines.Bytes(), &message); err != nil {
			t.Fatalf("log line %q: %v", lines.Text(), err)
		}
		messages = append(messages, message)
	}
	return messages
}

// A member cluster announces an object and the hub asks for it. The log holds
// both messages.
func TestSyncMessageLog(t *testing.T) {
	var log lockedBuffer
	s := newStores(t)
	adapter, _ := hubAdapter(t, s)
	conn, err := dialSync(t.Context(), startHubWithMessageLog(t, s, adapter, &log), s.account, s.accessKey)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	event := domain.EventNewChecksum
	send(t, conn, domain.NewChecksum{Event: &event, Kind: &demoKind, Namespace: "default", Name: "demo", Checksum: "abc", MsgId: "1"})

	want := []struct {
		direction string
		event     domain.Event
	}{
		{"received", domain.EventNewChecksum},
		{"sent", domain.EventGetObject},
	}
	deadline := time.Now().Add(waitTimeout)
	for {
		var got []loggedMessage
		for _, message := range log.messages(t) {
			if message.Message.Name == "demo" {
				got = append(got, message)
			}
		}
		if len(got) == len(want) {
			for i, message := range got {
				if message.Direction != want[i].direction || message.Message.Event != want[i].event {
					t.Errorf("message %d = %s event %d, want %s event %d", i, message.Direction, message.Message.Event, want[i].direction, want[i].event)
				}
				if message.Account != s.account || message.Cluster != "prod" || message.Connection == "" || message.Time.IsZero() {
					t.Errorf("message %d lacks its origin: %+v", i, message)
				}
			}
			if got[0].Message.Checksum != "abc" {
				t.Errorf("logged checksum = %q, want abc", got[0].Message.Checksum)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the log has %d messages about the object, want %d", len(got), len(want))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// tapPipe returns a tapped connection, its peer, and the log.
func tapPipe(t *testing.T) (tapped, peer net.Conn, log *lockedBuffer) {
	t.Helper()
	near, far := net.Pipe()
	log = &lockedBuffer{}
	tapped = (&messageLog{out: log}).tap(near, domain.ClientIdentifier{Account: "a", Cluster: "c", ConnectionId: "1"})
	t.Cleanup(func() { tapped.Close(); far.Close() })
	return tapped, far, log
}

func waitForMessages(t *testing.T, log *lockedBuffer, count int) []loggedMessage {
	t.Helper()
	deadline := time.Now().Add(waitTimeout)
	for {
		messages := log.messages(t)
		if len(messages) >= count {
			return messages
		}
		if time.Now().After(deadline) {
			t.Fatalf("the log has %d messages, want %d", len(messages), count)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTapJoinsFragmentsAndSkipsControlFrames(t *testing.T) {
	tapped, peer, log := tapPipe(t)
	frames := []ws.Frame{
		ws.NewFrame(ws.OpBinary, false, []byte(`{"Name":`)),
		ws.NewPingFrame([]byte("are you there")),
		ws.NewFrame(ws.OpContinuation, true, []byte(`"demo"}`)),
		ws.NewBinaryFrame([]byte("not JSON")),
	}
	go func() {
		for _, frame := range frames {
			_ = ws.WriteFrame(peer, ws.MaskFrame(frame))
		}
		peer.Close()
	}()
	if _, err := io.Copy(io.Discard, tapped); err != nil {
		t.Fatal(err)
	}

	messages := waitForMessages(t, log, 2)
	if messages[0].Direction != "received" || messages[0].Message.Name != "demo" {
		t.Errorf("first message = %+v, want the joined JSON message", messages[0])
	}
	if string(messages[1].Raw) != "not JSON" {
		t.Errorf("second message = %+v, want the raw bytes", messages[1])
	}
}

func TestTapLogsSentMessages(t *testing.T) {
	tapped, peer, log := tapPipe(t)
	go func() { _, _ = io.Copy(io.Discard, peer) }()
	if err := ws.WriteFrame(tapped, ws.NewBinaryFrame([]byte(`{"Name":"demo"}`))); err != nil {
		t.Fatal(err)
	}
	if message := waitForMessages(t, log, 1)[0]; message.Direction != "sent" || message.Message.Name != "demo" {
		t.Errorf("message = %+v, want the sent message", message)
	}
}

// The log holds Secrets without their values, as the hub stores them.
func TestTapRedactsSecrets(t *testing.T) {
	tapped, peer, log := tapPipe(t)
	go func() { _, _ = io.Copy(io.Discard, peer) }()
	secrets := domain.Kind{Version: "v1", Resource: "secrets"}
	put, patch := domain.EventPutObject, domain.EventPatchObject
	const secret = `{"metadata":{"name":"db","annotations":{"kubectl.kubernetes.io/last-applied-configuration":"{\"data\":{\"password\":\"c2VjcmV0LTE=\"}}"}},"data":{"password":"c2VjcmV0LTI="}}`
	for _, message := range []any{
		domain.PutObject{Event: &put, Kind: &secrets, Name: "db", Object: secret},
		domain.PatchObject{Event: &patch, Kind: &secrets, Name: "db", Patch: `{"stringData":{"token":"secret-3"}}`},
		domain.PutObject{Event: &put, Kind: &secrets, Name: "db", Object: `not json, secret-4`},
		domain.PutObject{Event: &put, Kind: &demoKind, Name: "demo", Object: demoObject},
	} {
		data, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		if err := ws.WriteFrame(tapped, ws.NewBinaryFrame(data)); err != nil {
			t.Fatal(err)
		}
	}
	messages := waitForMessages(t, log, 4)
	for i, name := range []string{"db", "db", "db", "demo"} {
		if messages[i].Message.Name != name {
			t.Errorf("message %d names %q, want %q", i, messages[i].Message.Name, name)
		}
	}
	text := log.buffer.String()
	for _, value := range []string{"c2VjcmV0LTE=", "c2VjcmV0LTI=", "secret-3", "secret-4"} {
		if strings.Contains(text, value) {
			t.Errorf("the log holds the secret value %s:\n%s", value, text)
		}
	}
	if !strings.Contains(text, `\"k\":\"v1\"`) {
		t.Errorf("the log lost the data of a config map:\n%s", text)
	}
}

// Bytes that are not websocket frames still pass, and nothing waits for the log.
func TestTapPassesWhatItCannotParse(t *testing.T) {
	tapped, peer, log := tapPipe(t)
	// A reserved bit without an extension is a protocol error.
	garbage := "\xf2\x00" + strings.Repeat("x", 4096)
	received := make(chan string, 1)
	go func() {
		data := make([]byte, len(garbage))
		_, _ = io.ReadFull(peer, data)
		received <- string(data)
	}()

	for _, part := range []string{garbage[:10], garbage[10:]} {
		if _, err := tapped.Write([]byte(part)); err != nil {
			t.Fatal(err)
		}
	}
	if got := receive(t, received, "the peer to read the bytes"); got != garbage {
		t.Errorf("the peer read %d bytes that differ from the %d written", len(got), len(garbage))
	}
	if messages := log.messages(t); len(messages) != 0 {
		t.Errorf("the log has %d messages, want none", len(messages))
	}
}
