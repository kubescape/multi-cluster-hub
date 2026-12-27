package server

import (
	"encoding/json"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/ingest"
	"github.com/kubescape/synchronizer/domain"
)

// messageLog is the debug mode: it writes one JSON line for every sync
// message the hub receives and sends.
type messageLog struct {
	mu     sync.Mutex
	out    io.Writer
	failed sync.Once
}

type messageRecord struct {
	// Time is when the hub logged the message.
	Time       time.Time       `json:"time"`
	Account    string          `json:"account"`
	Cluster    string          `json:"cluster"`
	Connection string          `json:"connection"`
	Direction  string          `json:"direction"`
	Message    json.RawMessage `json:"message,omitempty"`
	// Raw holds a message that is not JSON.
	Raw []byte `json:"raw,omitempty"`
}

func (l *messageLog) record(id domain.ClientIdentifier, direction string, message []byte) {
	record := messageRecord{
		Time:       time.Now().UTC(),
		Account:    id.Account,
		Cluster:    id.Cluster,
		Connection: id.ConnectionId,
		Direction:  direction,
	}
	message = redactMessage(message)
	if json.Valid(message) {
		record.Message = message
	} else {
		record.Raw = message
	}
	line, err := json.Marshal(record)
	if err == nil {
		l.mu.Lock()
		_, err = l.out.Write(append(line, '\n'))
		l.mu.Unlock()
	}
	if err != nil {
		l.failed.Do(func() {
			logger.L().Warning("cannot log a sync message, later failures are not reported", helpers.Error(err))
		})
	}
}

// redactMessage removes the values of a Secret from the object or patch of a sync message,
// as the hub does before it stores one. A Secret it cannot read loses the whole object.
func redactMessage(message []byte) []byte {
	var header struct {
		Kind *struct{ Group, Version, Resource string }
	}
	if json.Unmarshal(message, &header) != nil || header.Kind == nil {
		return message
	}
	kind := hub.Kind{Group: header.Kind.Group, Version: header.Kind.Version, Resource: header.Kind.Resource}
	var fields map[string]json.RawMessage
	if !ingest.IsSecret(kind) || json.Unmarshal(message, &fields) != nil {
		return message
	}
	for name, raw := range fields {
		if !strings.EqualFold(name, "Object") && !strings.EqualFold(name, "Patch") {
			continue
		}
		var text string
		_ = json.Unmarshal(raw, &text)
		redacted, err := ingest.Redact(kind, []byte(text))
		if err != nil {
			redacted = nil
		}
		fields[name], _ = json.Marshal(string(redacted))
	}
	redacted, err := json.Marshal(fields)
	if err != nil {
		return nil
	}
	return redacted
}

// tap returns conn with every websocket message that passes through it logged.
func (l *messageLog) tap(conn net.Conn, id domain.ClientIdentifier) net.Conn {
	receivedCopy, received := io.Pipe()
	sentCopy, sent := io.Pipe()
	// Each state names the side that reads the frames.
	go readMessages(receivedCopy, ws.StateServerSide, func(message []byte) { l.record(id, "received", message) })
	go readMessages(sentCopy, ws.StateClientSide, func(message []byte) { l.record(id, "sent", message) })
	return &tappedConn{Conn: conn, received: received, sent: sent}
}

// tappedConn copies the bytes of both directions to the readers of the log.
type tappedConn struct {
	net.Conn
	received *io.PipeWriter
	// writing keeps the copy in the order of the connection: one frame takes several writes.
	writing sync.Mutex
	sent    *io.PipeWriter
}

func (c *tappedConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		_, _ = c.received.Write(p[:n])
	}
	return n, err
}

func (c *tappedConn) Write(p []byte) (int, error) {
	c.writing.Lock()
	defer c.writing.Unlock()
	n, err := c.Conn.Write(p)
	if n > 0 {
		_, _ = c.sent.Write(p[:n])
	}
	return n, err
}

func (c *tappedConn) Close() error {
	_ = c.received.Close()
	_ = c.sent.Close()
	return c.Conn.Close()
}

// readMessages hands every data message of a websocket stream to record, until
// the stream ends.
func readMessages(stream io.Reader, state ws.State, record func(message []byte)) {
	discard := func(_ ws.Header, payload io.Reader) error {
		_, err := io.Copy(io.Discard, payload)
		return err
	}
	reader := wsutil.Reader{Source: stream, State: state, OnIntermediate: discard}
	for {
		header, err := reader.NextFrame()
		if err != nil {
			break
		}
		if header.OpCode.IsControl() {
			if reader.Discard() != nil {
				break
			}
			continue
		}
		message, err := io.ReadAll(&reader)
		if err != nil {
			break
		}
		record(message)
	}
	// The connection waits for this reader, so keep reading a stream that cannot be parsed.
	_, _ = io.Copy(io.Discard, stream)
}
